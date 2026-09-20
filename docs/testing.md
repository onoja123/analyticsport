# Testing AnalyticsPort

Three levels, in the order you'd normally reach for them:

1. **Automated suite** — 174 test functions, ~60 subtests. Seconds.
2. **End-to-end walkthrough** — `./scripts/demo.sh` drives the real product through the whole migration flow. ~90 seconds.
3. **By hand** — curl against a running API when you want to poke at something specific.

---

## 1. Prerequisites

You need Go 1.25, PostgreSQL 16 and Redis 7.

```bash
brew services start postgresql@16
brew services start redis

pg_isready -h localhost          # expect: accepting connections
redis-cli ping                   # expect: PONG
```

Create the two databases:

```bash
createdb analyticsport           # development
createdb analyticsport_test      # tests
```

The repo already has a `.env`. If you need a fresh one:

```bash
make env                         # writes .env with newly generated secrets
```

Then point it at your local instances and pick a free worker health port:

```
DATABASE_URL=postgres://postgres@localhost:5432/analyticsport?sslmode=disable
REDIS_URL=redis://localhost:6379/0
WORKER_HEALTH_PORT=8091
```

> Port 8081 is taken on this machine by an unrelated Expo dev server, which is
> why the worker uses 8091.

---

## 2. The automated suite

```bash
make check              # gofmt + go vet + go test — run this before anything else
```

That is the gate. It must be silent.

### The individual targets

```bash
make test               # go test ./...
make test-integration   # the same, but fails instead of skipping if there is no database
make test-race          # under the race detector
make cover              # writes coverage.out and prints the total
```

**The difference between `test` and `test-integration` matters.** Integration
tests skip when PostgreSQL or Redis is unavailable, so `make test` passes on a
laptop with nothing running — and would quietly pass in CI too. `make
test-integration` sets `ANALYTICSPORT_TEST_REQUIRE_DB=1`, which turns the skip
into a failure. That is what CI runs. An integration suite that silently skips
is worse than none.

### Running a subset

```bash
go test ./internal/imports/                       # one package
go test -run TestMigrationFlowEndToEnd ./internal/httpapi/   # one test
go test -v -run TestParseCSV ./internal/imports/  # with output
```

### How the tests isolate themselves

Each test **process** creates its own PostgreSQL schema (`ap_test_<pid>_<n>`)
and drops it in `TestMain`. That is why `go test ./...` can run packages in
parallel against one database without them truncating each other's data. Tables
are truncated between tests within a package.

Redis is not flushed, deliberately — a flush would wipe another process's keys
mid-test. Every key is namespaced by a random project or rate-limit id, so
leftovers cannot collide.

### What is actually covered

| Area | What it proves |
|---|---|
| **Provider contract** (`internal/providers/contract_test.go`) | Every adapter satisfies one shared contract. An adapter cannot claim a capability it does not implement, and one it declares unsupported must fail loudly rather than return nothing. |
| **Vercel adapter** | Normalisation, day-and-dimension pagination, `Others` truncation marking, rate limits, retries, every documented error status — replayed against Vercel's published response shapes. |
| **Aggregation** | Idempotency, stale-row removal, timezone attribution, honest combination of origins with different data quality. |
| **Import pipeline** | Full CSV path against a real database, plus idempotent re-import, corrected figures, cancellation, redelivery, partial failure. |
| **API** | The complete migration flow, tenant isolation, the role matrix, collection-endpoint defences, request validation. |
| **OpenAPI** | The checked-in document is asserted against the live route table in both directions, so it cannot drift. |

---

## 3. End to end, for real

Start both processes. Redirect output to files — piping to `head` kills them
with `SIGPIPE` when the pipe closes.

```bash
set -a && . ./.env && set +a

go run ./cmd/api    > /tmp/api.log    2>&1 &
go run ./cmd/worker > /tmp/worker.log 2>&1 &

sleep 15
curl -s localhost:8080/ready | python3 -m json.tool
curl -s localhost:8091/ready
```

Both should report ready. `object_storage: disabled` is expected — it is
optional, and exports fall back to PostgreSQL.

Then:

```bash
./scripts/demo.sh
```

This is the product's definition of done, executed. It registers an account,
creates a project, generates and imports 18 months of history, sends live page
views, shows the unified timeline, completes a migration and downloads an
export.

### What to look for in the output

**The import reconciles exactly.**

```
reconciliation: Import completed. 2730 records discovered and 2730 accounted
for, with no discrepancy.
```

**Both sources appear in one total, each labelled.**

```
Total page views       1,408,881  (estimated)
  imported history     1,408,869
  AnalyticsPort               12
```

`estimated` is correct, not a bug: unique visitors summed from a provider's
daily figures over a multi-day range over-counts returning visitors, so the
total is only as good as its weakest input.

**The report admits what the migration cost.**

```
gap : {'from': '2026-08-20', 'to': '2026-08-20', 'days': 1}
warning: brimble has its own analytics product. If it is enabled alongside the
AnalyticsPort tracker the same traffic is counted twice...
```

That one-day gap between the end of imported history and the first tracked
event is real and reported rather than smoothed over.

**The export distinguishes the two origins.**

```
date,data_origin,page_views,unique_visitors,sessions,quality
2026-08-19,imported,2174,911,1324,estimated
2026-08-21,tracked,12,1,1,exact
```

---

## 4. Poking at it by hand

The demo prints a project id, tracking id and login at the end. Reuse them, or
start fresh:

```bash
API=http://localhost:8080

TOKEN=$(curl -s -X POST $API/v1/auth/register -H 'Content-Type: application/json' \
  -d '{"email":"me@example.com","password":"correct-horse-battery","organization_name":"Test"}' \
  | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['token'])")

ORG=$(curl -s $API/v1/auth/me -H "Authorization: Bearer $TOKEN" \
  | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['organizations'][0]['id'])")

PROJECT=$(curl -s -X POST $API/v1/projects -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"organization_id\":\"$ORG\",\"name\":\"Test\",\"timezone\":\"Africa/Lagos\"}")

PID=$(echo $PROJECT | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['id'])")
TID=$(echo $PROJECT | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['tracking_id'])")
```

### The provider capability matrix

The most important thing to check, because it is the product's honesty contract:

```bash
curl -s $API/v1/providers/capabilities | python3 -m json.tool
```

Vercel must **not** list `sessions` in `supported_metrics` — its Web Analytics
API has no session metric. Netlify, Brimble and Pxxl must report
`historical_import: false`, because none of them publishes an analytics query
API. Cloudflare must be `planned`.

### Import idempotency

The property everything else rests on:

```bash
printf 'date,page_views\n2026-01-01,100\n' > /tmp/t.csv

curl -s -X POST $API/v1/projects/$PID/imports/csv -H "Authorization: Bearer $TOKEN" -F "file=@/tmp/t.csv"
sleep 3
curl -s -X POST $API/v1/projects/$PID/imports/csv -H "Authorization: Bearer $TOKEN" -F "file=@/tmp/t.csv" \
  | python3 -m json.tool
sleep 3

curl -s "$API/v1/projects/$PID/analytics/overview?from=2026-01-01&to=2026-01-01" \
  -H "Authorization: Bearer $TOKEN" | python3 -m json.tool
```

The second import must report `records_imported: 0`, `records_skipped: 1`, and
the overview must still read 100 — not 200.

Now upload a corrected figure and confirm it **updates** rather than adding:

```bash
printf 'date,page_views\n2026-01-01,150\n' > /tmp/t2.csv
curl -s -X POST $API/v1/projects/$PID/imports/csv -H "Authorization: Bearer $TOKEN" -F "file=@/tmp/t2.csv"
sleep 3
psql -d analyticsport -c "SELECT count(*), sum(page_views) FROM imported_facts WHERE dimension='total';"
```

One row, 150.

### CSV validation

Every one of these must be rejected with `422` and `invalid_csv`:

```bash
for body in \
  'path,page_views\n/,100\n' \
  'date,path\n2026-01-01,/\n' \
  'date,page_views,bounce\n2026-01-01,100,0.5\n' \
  'date,path,country,page_views\n2026-01-01,/,NG,100\n'
do
  printf "$body" > /tmp/bad.csv
  curl -s -X POST $API/v1/projects/$PID/imports/csv -H "Authorization: Bearer $TOKEN" \
    -F "file=@/tmp/bad.csv" | python3 -c "import sys,json;print(json.load(sys.stdin)['error']['message'])"
done
```

A file with *some* bad rows should still import the good ones and report the
failures with line numbers.

### Collection-endpoint defences

```bash
UA='Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36'

# A real page view: 202, empty body.
curl -si -X POST $API/v1/collect -H 'Content-Type: application/json' -H "User-Agent: $UA" \
  -d "{\"project_id\":\"$TID\",\"type\":\"page_view\",\"url\":\"https://myapp.com/\",\"event_id\":\"e1\"}" | head -1

# The same event again: counted as a duplicate, not stored twice.
curl -s -X POST $API/v1/collect -H 'Content-Type: application/json' -H "User-Agent: $UA" \
  -d "{\"project_id\":\"$TID\",\"type\":\"page_view\",\"url\":\"https://myapp.com/\",\"event_id\":\"e1\"}"

# A bot: filtered.
curl -s -X POST $API/v1/collect -H 'Content-Type: application/json' -H 'User-Agent: Googlebot/2.1' \
  -d "{\"project_id\":\"$TID\",\"type\":\"page_view\",\"url\":\"https://myapp.com/\"}"

# An unknown project: 404, no information leaked.
curl -s -X POST $API/v1/collect -H 'Content-Type: application/json' -H "User-Agent: $UA" \
  -d '{"project_id":"prj_nope","type":"page_view","url":"https://x.test/"}'

# A batch where one event is bad: the good one still lands.
curl -s -X POST $API/v1/collect -H 'Content-Type: application/json' -H "User-Agent: $UA" \
  -d "{\"project_id\":\"$TID\",\"events\":[
        {\"type\":\"page_view\",\"url\":\"https://myapp.com/ok\",\"event_id\":\"b1\"},
        {\"type\":\"page_view\"}]}" | python3 -m json.tool
```

### Tenant isolation

Register a second account and confirm it cannot see the first one's project.
Every one of these must be **404, not 403** — a 403 would confirm the project
exists:

```bash
OTHER=$(curl -s -X POST $API/v1/auth/register -H 'Content-Type: application/json' \
  -d '{"email":"other@example.com","password":"correct-horse-battery"}' \
  | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['token'])")

for path in "" "/analytics/overview" "/imports" "/exports" "/domains"; do
  printf "%-22s %s\n" "$path" \
    "$(curl -s -o /dev/null -w '%{http_code}' $API/v1/projects/$PID$path -H "Authorization: Bearer $OTHER")"
done
```

### Unsupported provider operations

Each must be `422` with `provider_capability_unsupported` **and** a
`limitations` array explaining why:

```bash
for p in netlify brimble pxxl cloudflare; do
  echo "--- $p"
  curl -s -X POST $API/v1/projects/$PID/imports -H "Authorization: Bearer $TOKEN" \
    -H 'Content-Type: application/json' \
    -d "{\"provider\":\"$p\",\"source_project_id\":\"x\",\"date_from\":\"2026-01-01\",\"date_to\":\"2026-01-31\"}" \
    | python3 -m json.tool
done
```

### Import progress over SSE

```bash
curl -N $API/v1/projects/$PID/imports/$IMPORT_ID/events -H "Authorization: Bearer $TOKEN"
```

Emits `progress` frames as things change, then `done`. Comment lines keep the
connection alive through proxies.

### Rate limiting

```bash
for i in $(seq 1 15); do
  curl -s -o /dev/null -w '%{http_code} ' -X POST $API/v1/auth/login \
    -H 'Content-Type: application/json' -d '{"email":"x@y.com","password":"wrong"}'
done; echo
```

The default is 10 per minute, so you should see `401`s turn into `429`s.

### The tracker in a browser

```bash
cat > /tmp/site/index.html <<'HTML'
<!doctype html><meta charset="utf-8"><title>Tracker test</title>
<h1>Tracker test</h1>
<button onclick="analyticsport.track('clicked',{where:'button'})">Custom event</button>
<script defer src="http://localhost:8080/analyticsport.js"
        data-project="REPLACE_ME"
        data-api="http://localhost:8080/v1/collect"></script>
HTML
python3 -m http.server 3000 --directory /tmp/site
```

Open <http://127.0.0.1:3000>. Note that `localhost` and `127.0.0.1` are **never
tracked** — that is deliberate, so development traffic cannot pollute
production analytics. To exercise the tracker for real, point a hostname at it
(`/etc/hosts`, or a tunnel) and load the page over that.

Then:

```bash
curl -s $API/v1/projects/$PID/tracking -H "Authorization: Bearer $TOKEN" | python3 -m json.tool
```

`waiting` → `active` once the first event lands.

### The API reference

<http://localhost:8080/docs> renders the checked-in OpenAPI document.
<http://localhost:8080/openapi.json> is the machine-readable version.

---

## 5. Testing against a real Vercel account

The Vercel adapter is the only one with a live analytics integration. To
exercise it you need a Vercel account with Web Analytics enabled and an access
token.

```bash
curl -s -X POST $API/v1/projects/$PID/providers/vercel/connect \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"token":"YOUR_VERCEL_TOKEN","metadata":{"team_id":"team_..."}}'

curl -s $API/v1/projects/$PID/providers/vercel/projects -H "Authorization: Bearer $TOKEN" \
  | python3 -m json.tool

curl -s -X POST $API/v1/projects/$PID/imports -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"provider":"vercel","source_project_id":"prj_...","date_from":"2026-07-01","date_to":"2026-07-31","dimensions":["total","path","country"]}'
```

Start with a **short range**. A Vercel import costs one request per day per
dimension, so a month across three dimensions is ~90 requests; eighteen months
across five is ~2,700.

Things worth checking on a real account:

- Sessions come back `unsupported`, not `0`.
- A busy day with more than 100 paths is marked `partial`, with a warning
  naming the day.
- Days outside your plan's reporting window return empty rather than erroring.
- A revoked token marks the connection `expired` and imports refuse with
  `provider_credentials_expired`.

Without a token, the adapter is still fully covered by
`internal/providers/vercel/vercel_test.go`, which replays Vercel's documented
response shapes.

---

## 6. Docker

Not currently exercisable on this machine — the Docker daemon is not running.
When it is:

```bash
make up          # postgres, redis, minio, api, worker
make logs
make down        # keeps volumes
make clean       # deletes them
```

With MinIO up, `S3_ENDPOINT`/`S3_BUCKET` are set, so exports are served through
a presigned URL redirect instead of streaming from PostgreSQL. That path is the
one thing the current test runs do **not** cover.

---

## 7. When something is wrong

**Imports stay `pending`.** The worker is not running, or points at a different
Redis. `curl localhost:8091/ready`, and check `/tmp/worker.log`.

**`checksum mismatch` at startup.** A migration file changed after being
applied. In development, recreate the database:

```bash
psql -U postgres -c "DROP DATABASE analyticsport;" -c "CREATE DATABASE analyticsport;"
```

**Tests fail with `database is being accessed by other users`.** Stop the API
and worker first, or terminate the sessions:

```sql
SELECT pg_terminate_backend(pid) FROM pg_stat_activity
 WHERE datname = 'analyticsport_test' AND pid <> pg_backend_pid();
```

**A process dies as soon as you look at its output.** Do not pipe it to `head`.
The closed pipe sends `SIGPIPE`. Redirect to a file.

**Tracking status stays `waiting`.** The page is on localhost (never tracked),
the user agent looks automated, the snippet is missing, or `enforce_domains` is
on and the hostname is not registered. The collect response names the reason.

**Numbers disagree with the old provider.** Expected. Different products define
visitors and sessions differently, and if the old provider is still collecting,
both are counting the same traffic independently. The migration report warns
about exactly this.
