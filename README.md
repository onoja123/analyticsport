# AnalyticsPort

**Your hosting provider can change. Your analytics history shouldn't have to.**

AnalyticsPort is an analytics portability layer. Hosting providers are treated as
*data sources*; AnalyticsPort is the system of record. It imports whatever
history a provider will actually give up, normalises it into one
provider-independent model, and then keeps collecting traffic itself through a
lightweight tracker that works on any host.

```
Provider APIs ──▶ Provider adapters ──▶ Canonical analytics model ──▶ PostgreSQL
                                                    ▲
                                        AnalyticsPort tracker
                                                    ▲
                                          Any hosting provider
```

---

## Contents

- [What it does](#what-it-does)
- [What it deliberately does not do](#what-it-deliberately-does-not-do)
- [Quick start](#quick-start)
- [The migration flow](#the-migration-flow)
- [Provider support](#provider-support)
- [Architecture](#architecture)
- [Configuration](#configuration)
- [Development](#development)
- [Testing](#testing)
- [Operating it](#operating-it)
- [Documentation](#documentation)

---

## What it does

- **Imports historical analytics** from providers that expose them, and from CSV
  for those that do not.
- **Normalises everything** into one canonical model, so a dashboard query
  returns the same shape regardless of where the numbers came from.
- **Keeps collecting** through a 2.6 KB (gzipped) tracker that reports directly
  to AnalyticsPort, so a change of host does not interrupt the timeline.
- **Records the migration boundary** explicitly, so "before" and "after" are a
  fact the user confirmed rather than something inferred.
- **Reconciles every import** and reports discrepancies instead of hiding them.
- **Labels every number** with how it was obtained: `exact`, `estimated`,
  `partial` or `unsupported`. An estimate is never presented as exact.

## What it deliberately does not do

- It does not claim to move data between providers. It reads what a provider
  will give, stores it, and continues independently. That is the honest model.
- It does not invent metrics. A provider that cannot report sessions is reported
  as not supporting sessions, not as reporting zero.
- It does not ship stub adapters. A provider with no real integration is
  registered with status `planned`, because an adapter returning empty results is
  indistinguishable from a working one seeing no traffic.
- It does not delete or disable your old provider's analytics, and it warns you
  when leaving them running means the same traffic is counted twice.

---

## Quick start

### With Docker

```bash
git clone <this repository> analyticsport
cd analyticsport

make env          # writes .env from .env.example with fresh secrets
make up           # postgres, redis, minio, api, worker
```

- API: <http://localhost:8080>
- Reference: <http://localhost:8080/docs>
- OpenAPI: <http://localhost:8080/openapi.json>
- MinIO console: <http://localhost:9001> (`minioadmin` / `minioadmin`)

### Without Docker

You need Go 1.25, PostgreSQL 16 and Redis 7 running locally.

```bash
createdb analyticsport
make env
# point .env at your local instances:
#   DATABASE_URL=postgres://postgres@localhost:5432/analyticsport?sslmode=disable
#   REDIS_URL=redis://localhost:6379/0

set -a && . ./.env && set +a
make run-api      # applies migrations at startup, then serves on :8080
make run-worker   # in a second terminal
```

Object storage is optional. Without it, raw import payloads and generated
exports fall back to PostgreSQL; everything still works.

### See the whole thing work

```bash
./scripts/demo.sh
```

The script registers an account, creates a project, imports 18 months of
history, sends live page views, prints the unified timeline, completes a
migration and downloads an export. It is the end-to-end flow in about 90
seconds.

---

## The migration flow

This is the product. Everything else exists to serve it.

```
1. Register                      POST /v1/auth/register
2. Create a project              POST /v1/projects
3. Add your domain               POST /v1/projects/{id}/domains
4. Connect the old provider      POST /v1/projects/{id}/providers/{provider}/connect
5. Pick the remote project       GET  /v1/projects/{id}/providers/{provider}/projects
6. Import the history            POST /v1/projects/{id}/imports
7. Watch it run                  GET  /v1/projects/{id}/imports/{import_id}/events   (SSE)
8. Choose the destination        POST /v1/projects/{id}/migrations
9. Install the tracker           the snippet is on the project
10. Verify tracking              POST /v1/projects/{id}/migrations/{id}/verify-tracking
11. Confirm the boundary         PATCH /v1/projects/{id}/migrations/{id}
12. Read the report              GET  /v1/projects/{id}/migrations/{id}/report
13. Export                       POST /v1/projects/{id}/exports
```

When the old provider has no analytics API — Netlify, Brimble, Pxxl, Cloudflare
today — step 6 becomes a CSV upload instead:

```bash
curl -X POST "$API/v1/projects/$PROJECT/imports/csv" \
  -H "Authorization: Bearer $TOKEN" \
  -F "file=@history.csv"
```

The file is validated synchronously, so a broken export is rejected immediately
with the exact lines at fault. See [docs/csv-import.md](docs/csv-import.md).

### Installing the tracker

Every project carries a ready-to-paste snippet:

```html
<script defer
        src="https://cdn.analyticsport.dev/analyticsport.js"
        data-project="prj_..."
        data-api="https://api.analyticsport.dev/v1/collect"></script>
```

It works on Vercel, Netlify, Brimble, Pxxl, Cloudflare Pages, AWS, Render,
Railway, Fly.io, Kubernetes and bare metal, because the collection endpoint does
not care where the page was served from. See [docs/tracking.md](docs/tracking.md).

---

## Provider support

The capability matrix is served live at `GET /v1/providers/capabilities`, and it
is the contract the UI is expected to render from. Nothing here is aspirational.

| Provider | Status | Source | Destination | Historical import | Metrics |
|---|---|---|---|---|---|
| **Vercel** | available | yes | yes | yes | page views, unique visitors |
| **CSV / manual** | available | yes | — | yes | page views, unique visitors, sessions |
| **Netlify** | available | no | yes | no | — |
| **Pxxl** | available | no | yes | no | — |
| **Brimble** | available | no | yes | no | — |
| **Cloudflare** | planned | no | yes | no | — |

The important caveats, all of which the API reports in `limitations`:

- **Vercel** exposes a real Web Analytics API, and the adapter is built against
  it. That API reports **page views and visitors only** — there is no session
  metric — and breakdowns return at most 100 values per day with the remainder
  collapsed into an `Others` row. Days where that happens are marked `partial`.
- **Netlify Analytics** is a paid dashboard add-on with no public query API.
  Connecting Netlify enables site discovery, nothing more.
- **Pxxl** publishes a real platform API covering deployments, projects, domains,
  CDN and usage, but no analytics endpoint.
- **Brimble** ships its own Web Analytics product, but its published API
  reference covers sandboxes, volumes and snapshots only.
- **Cloudflare** has no integration yet. It is registered so the wizard can name
  it, and every operation returns a clear unsupported error.

Full detail, including the exact endpoints each adapter calls, is in
[docs/providers.md](docs/providers.md).

---

## Architecture

```
analyticsport/
├── cmd/
│   ├── api/           HTTP server: dashboard API, /v1/collect, tracker script
│   └── worker/        background jobs: imports, aggregation, exports, retention
├── internal/
│   ├── app/           composition root; both binaries build their graph here
│   ├── config/        environment loading and validation
│   ├── httpapi/       transport only: parse, authorize, delegate, render
│   ├── auth/          JWT sessions and hashed API keys
│   ├── users/         accounts and Argon2id credentials
│   ├── organizations/ tenancy, membership and the permission matrix
│   ├── projects/      projects, domains, tracking configuration
│   ├── analytics/     the canonical model: events, facts, aggregates, queries
│   ├── providers/     the Provider contract, the registry and the adapters
│   │   ├── vercel/    real Web Analytics API integration
│   │   ├── netlify/   site discovery; no analytics API exists
│   │   ├── pxxl/      project discovery; no analytics API exists
│   │   ├── brimble/   destination only; no public API
│   │   └── cloudflare/ planned
│   ├── imports/       the import pipeline, CSV parsing, reconciliation
│   ├── exports/       asynchronous CSV and JSON generation
│   ├── migrationflow/ the migration object, its boundary and its report
│   ├── tracking/      event validation, identity, bot filtering, ingest
│   ├── jobs/          asynq tasks, the worker and its handlers
│   ├── audit/         who did what to which resource
│   ├── usage/         per-organization accounting
│   ├── ratelimit/     Redis fixed-window limiting
│   ├── storage/       S3-compatible object storage
│   └── database/      pool, transactions and the migration runner
├── pkg/
│   ├── logger/        structured logging with contextual fields and redaction
│   ├── crypto/        AES-256-GCM secrets, Argon2id passwords, hashing
│   ├── pagination/    opaque keyset cursors
│   └── httpclient/    retry, backoff and rate-limit handling for adapters
├── migrations/        SQL schema migrations, embedded in both binaries
├── tracker/           the browser tracking script, embedded in the API
├── docs/              OpenAPI document, reference page and guides
└── scripts/           the demo walkthrough and the OpenAPI generator
```

Three decisions shape everything else:

**Provider knowledge stops at the adapter.** Adapters return records already
normalised into the canonical model. Nothing downstream contains a
`if provider == "vercel"` branch, and adding a provider means implementing one
interface and registering it.

**Aggregates are derived, never incremented.** Imports write to an append-only
fact ledger keyed by a deterministic hash; tracked events are stored raw. The
daily rollups are recomputed from those sources. Re-running an import, replaying
a job or backfilling a gap all converge on the same numbers instead of
double counting.

**Long work never happens in a request.** The HTTP layer validates, records and
queues. Imports, aggregation, exports, credential checks and retention all run
in the worker, with progress observable over SSE.

More in [docs/architecture.md](docs/architecture.md) and
[docs/data-model.md](docs/data-model.md).

---

## Configuration

Every setting comes from the environment and is validated at startup; the
process refuses to boot on a bad value rather than failing on the first request.
`.env.example` documents all of them. The ones that matter:

| Variable | Required | Purpose |
|---|---|---|
| `DATABASE_URL` | yes | PostgreSQL connection string |
| `REDIS_URL` | yes | Redis for the queue, rate limits and sessions |
| `JWT_SECRET` | yes | Signs session tokens; at least 32 characters |
| `ENCRYPTION_KEY` | yes | Base64 32-byte key; encrypts provider credentials |
| `S3_*` | production | Object storage for raw payloads and exports |
| `TRACKING_BASE_URL` | | Where the tracker posts events |
| `CDN_BASE_URL` | | Where the tracker script is served from |
| `TRUSTED_PROXY_CIDRS` | | Networks whose forwarded headers may be believed |
| `CORS_ALLOWED_ORIGINS` | | Origins allowed to call the dashboard API |

Generate the two secrets with `make secrets`. Rotating `ENCRYPTION_KEY` makes
existing provider connections undecryptable; reconnect them afterwards.

---

## Development

```bash
make check              # gofmt, go vet, go test
make test-integration   # requires PostgreSQL and Redis
make test-race          # the same, under the race detector
make openapi            # regenerate docs/openapi.json after changing routes
make build              # ./bin/api and ./bin/worker
```

The API applies pending migrations at startup (`DATABASE_AUTO_MIGRATE`, on by
default). Migrations run under a PostgreSQL advisory lock, so several replicas
starting at once is safe, and each file's checksum is recorded — editing an
applied migration is a startup error rather than silent drift.

---

## Testing

```bash
make db-test-create      # once
make test-integration
```

Unit tests run anywhere. Integration tests need PostgreSQL and Redis; without
them they skip, unless `ANALYTICSPORT_TEST_REQUIRE_DB=1` is set, which is how CI
makes sure they really ran. Each test process isolates itself in its own
PostgreSQL schema, so packages can run in parallel.

The suite covers:

- **Provider contract** — one shared test every adapter must pass. It makes
  dishonesty structurally impossible: an adapter cannot claim a capability it
  does not implement, and a capability it declares unsupported must fail loudly
  rather than return nothing.
- **Vercel adapter** — normalisation, day-and-dimension pagination, truncation
  marking, rate limits, retries and every documented error status, replayed
  against the shapes in Vercel's published reference.
- **Aggregation** — idempotency, stale-row removal, timezone attribution and
  the honest combination of origins with different data quality.
- **Import pipeline** — the full CSV path against a real database, plus
  idempotent re-import, corrected figures, cancellation, redelivery and partial
  failure.
- **API** — the complete migration flow end to end, tenant isolation, the role
  matrix, collection-endpoint defences and request validation.
- **OpenAPI** — the checked-in document is asserted against the live route
  table in both directions, so it cannot drift.

---

## Operating it

- `GET /health` — liveness; no dependency checks, safe for restart decisions.
- `GET /ready` — readiness; checks PostgreSQL, Redis and object storage, and
  returns 503 when a required one is down.
- `GET /metrics` — Prometheus: `api_requests_total`,
  `api_request_duration_seconds`, `events_received_total`,
  `events_rejected_total`, plus the Go runtime collectors. The worker exposes
  its own on `WORKER_HEALTH_PORT`.

Every request carries an `X-Request-ID`, echoed back and attached to every log
line and audit row it produces. Access tokens, refresh tokens, passwords and
authorization headers are redacted at the log handler, so they cannot be logged
even by mistake.

Both binaries shut down gracefully: the API drains in-flight requests, and the
worker finishes the slice it is writing before stopping, so a deploy never
leaves an import half applied.

See [docs/operations.md](docs/operations.md) for deployment, backup and
retention guidance.

---

## Documentation

| Document | What it covers |
|---|---|
| [docs/architecture.md](docs/architecture.md) | How the pieces fit and why |
| [docs/data-model.md](docs/data-model.md) | The canonical model and the schema |
| [docs/providers.md](docs/providers.md) | Every adapter, endpoint and limitation |
| [docs/csv-import.md](docs/csv-import.md) | The CSV format and its validation |
| [docs/tracking.md](docs/tracking.md) | The tracker, privacy and abuse handling |
| [docs/testing.md](docs/testing.md) | How to test it, automated and by hand |
| [docs/operations.md](docs/operations.md) | Running it in production |
| `/docs` on a running server | Interactive API reference |
| `docs/openapi.json` | The machine-readable contract |
