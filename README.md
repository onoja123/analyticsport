# AnalyticsPort

[![CI](https://github.com/onoja123/analyticsport/actions/workflows/ci.yml/badge.svg)](https://github.com/onoja123/analyticsport/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/onoja123/analyticsport)](https://goreportcard.com/report/github.com/onoja123/analyticsport)
![Go 1.25](https://img.shields.io/badge/go-1.25-00ADD8)

Keep your analytics history when you change hosting provider.

AnalyticsPort pulls whatever history your old provider is willing to hand over,
normalizes it into a single model, and then takes over collection itself with a
small tracker script that runs anywhere. The provider becomes a data source;
AnalyticsPort becomes the system of record.

Go 1.25, PostgreSQL for storage, Redis for the queue. Runs as two binaries — an
API and a worker.

## Features

- Imports history from provider APIs, or from CSV where no API exists.
- One canonical model, so a dashboard query returns the same shape no matter
  where the numbers came from.
- A 2.2 KB (gzipped) tracker that posts to your own endpoint, so switching hosts
  doesn't leave a gap in the timeline.
- The migration boundary is recorded explicitly — "before" and "after" are
  something you confirmed, not something inferred from the data.
- Every import is reconciled against its source, and discrepancies are reported
  rather than smoothed over.
- Every number carries how it was obtained: `exact`, `estimated`, `partial` or
  `unsupported`.

One thing worth being upfront about: this does not move data between providers,
because no provider lets you. It reads what is readable, stores it, and carries
on independently. Providers with no real integration are registered as `planned`
instead of shipping as stubs — an adapter that returns nothing looks exactly like
a working one on a quiet site.

## Install

### Docker

```bash
git clone https://github.com/onoja123/analyticsport
cd analyticsport
make env
make up
```

- API — <http://localhost:8080>
- API reference — <http://localhost:8080/docs>
- OpenAPI document — <http://localhost:8080/openapi.json>
- MinIO console — <http://localhost:9001> (`minioadmin` / `minioadmin`)

### From source

You'll need Go 1.25, PostgreSQL 16 and Redis 7 running locally.

```bash
createdb analyticsport
make env
```

Point `.env` at your own instances:

```bash
DATABASE_URL=postgres://postgres@localhost:5432/analyticsport?sslmode=disable
REDIS_URL=redis://localhost:6379/0
```

Then start both processes:

```bash
set -a && . ./.env && set +a
make run-api
make run-worker    # in another shell
```

Object storage is optional. Without it, raw import payloads and generated
exports fall back to PostgreSQL and everything still works.

## Quick start

```bash
./scripts/demo.sh
```

Registers an account, creates a project, imports 18 months of history, sends
live page views, prints the combined timeline, completes a migration and
downloads an export. Takes about 90 seconds and is the fastest way to see
whether any of this is useful to you.

## The migration flow

```
1.  Register                    POST   /v1/auth/register
2.  Create a project            POST   /v1/projects
3.  Add your domain             POST   /v1/projects/{id}/domains
4.  Connect the old provider    POST   /v1/projects/{id}/providers/{provider}/connect
5.  Pick the remote project     GET    /v1/projects/{id}/providers/{provider}/projects
6.  Import the history          POST   /v1/projects/{id}/imports
7.  Watch it run (SSE)          GET    /v1/projects/{id}/imports/{import_id}/events
8.  Choose the destination      POST   /v1/projects/{id}/migrations
9.  Install the tracker         snippet is on the project
10. Verify tracking             POST   /v1/projects/{id}/migrations/{id}/verify-tracking
11. Confirm the boundary        PATCH  /v1/projects/{id}/migrations/{id}
12. Read the report             GET    /v1/projects/{id}/migrations/{id}/report
13. Export                      POST   /v1/projects/{id}/exports
```

Where the old provider has no analytics API — Netlify, Brimble, Pxxl and
Cloudflare today — step 6 is a CSV upload instead:

```bash
curl -X POST "$API/v1/projects/$PROJECT/imports/csv" \
  -H "Authorization: Bearer $TOKEN" \
  -F "file=@history.csv"
```

Validation is synchronous, so a malformed export comes back rejected with the
offending lines. Format details are in [docs/csv-import.md](docs/csv-import.md).

### The tracker

Every project gets a snippet:

```html
<script defer
        src="https://cdn.analyticsport.dev/analyticsport.js"
        data-project="prj_..."
        data-api="https://api.analyticsport.dev/v1/collect"></script>
```

The collection endpoint doesn't care where the page was served from, so this
works on Vercel, Netlify, Brimble, Pxxl, Cloudflare Pages, Render, Railway,
Fly.io, Kubernetes or a box in a cupboard. See [docs/tracking.md](docs/tracking.md).

## Provider support

`GET /v1/providers/capabilities` serves this matrix live, and it's what the UI
should render from.

| Provider | Status | Source | Destination | Import | Metrics |
|---|---|---|---|---|---|
| Vercel | available | yes | yes | yes | page views, visitors |
| CSV / manual | available | yes | — | yes | page views, visitors, sessions |
| Netlify | available | no | yes | no | — |
| Pxxl | available | no | yes | no | — |
| Brimble | available | no | yes | no | — |
| Cloudflare | planned | no | yes | no | — |

The caveats, all of which the API also reports under `limitations`:

- **Vercel** has a real Web Analytics API and the adapter is built against it.
  It reports page views and visitors only — no session metric — and breakdowns
  cap at 100 values per day with the rest collapsed into `Others`. Days where
  that happens get marked `partial`.
- **Netlify Analytics** is a paid dashboard add-on with no public query API.
  Connecting Netlify gets you site discovery and nothing else.
- **Pxxl** publishes a real platform API for deployments, projects, domains, CDN
  and usage, but there's no analytics endpoint in it.
- **Brimble** sells a Web Analytics product, but the published API reference only
  covers sandboxes, volumes and snapshots.
- **Cloudflare** isn't integrated yet. It's registered so the wizard can list it,
  and every operation returns an explicit unsupported error.

Per-adapter detail, down to the endpoints each one calls, is in
[docs/providers.md](docs/providers.md).

## Architecture

| Path | What lives there |
|---|---|
| `cmd/api`, `cmd/worker` | The two binaries |
| `internal/app` | Composition root; both binaries build their graph here |
| `internal/httpapi` | Transport only — parse, authorize, delegate, render |
| `internal/analytics` | The canonical model: events, facts, aggregates, queries |
| `internal/providers` | The `Provider` contract, the registry, and the adapters |
| `internal/imports` | Import pipeline, CSV parsing, reconciliation |
| `internal/tracking` | Event validation, identity, bot filtering, ingest |
| `internal/jobs` | asynq tasks, the worker and its handlers |
| `pkg/` | Logging, crypto, keyset pagination, a retrying HTTP client |
| `migrations/`, `tracker/` | SQL schema and the browser script, both embedded |

Three things are worth knowing before you read the code.

Provider-specific knowledge stops at the adapter. Adapters return records
already normalized, so there is no `if provider == "vercel"` anywhere
downstream, and adding a provider means implementing one interface and
registering it.

Aggregates are derived, never incremented. Imports write to an append-only fact
ledger keyed by a deterministic hash, tracked events are stored raw, and the
daily rollups get recomputed from those. Re-running an import, replaying a job
or backfilling a gap all land on the same numbers instead of double counting.

Long work never happens inside a request. The HTTP layer validates, records and
queues; imports, aggregation, exports, credential checks and retention all run
in the worker, with progress available over SSE.

[docs/architecture.md](docs/architecture.md) and
[docs/data-model.md](docs/data-model.md) go further.

## Configuration

Everything comes from the environment and is validated at startup — the process
refuses to boot on a bad value rather than falling over on the first request.
`.env.example` lists all of them; these are the ones that matter:

| Variable | Required | Purpose |
|---|---|---|
| `DATABASE_URL` | yes | PostgreSQL connection string |
| `REDIS_URL` | yes | Queue, rate limits and sessions |
| `JWT_SECRET` | yes | Signs session tokens; 32 characters minimum |
| `ENCRYPTION_KEY` | yes | Base64 32-byte key for provider credentials |
| `S3_*` | in production | Object storage for raw payloads and exports |
| `TRACKING_BASE_URL` | | Where the tracker posts events |
| `CDN_BASE_URL` | | Where the tracker script is served from |
| `TRUSTED_PROXY_CIDRS` | | Networks whose forwarded headers can be believed |
| `CORS_ALLOWED_ORIGINS` | | Origins allowed to call the dashboard API |

`make secrets` generates the two secrets. Be aware that rotating
`ENCRYPTION_KEY` makes existing provider connections undecryptable — you'll need
to reconnect them.

## Development

```bash
make check             # fmt, vet, test
make test-integration
make test-race
make openapi
make build
```

The API applies pending migrations at startup unless you turn off
`DATABASE_AUTO_MIGRATE`. They run under a PostgreSQL advisory lock so several
replicas booting at once is fine, and each file's checksum is recorded — editing
a migration that has already been applied is a startup error rather than silent
drift.

## Testing

```bash
make db-test-create
make test-integration
```

Unit tests run anywhere. Integration tests need PostgreSQL and Redis and skip
themselves when those aren't there, unless `ANALYTICSPORT_TEST_REQUIRE_DB=1` is
set — which is how CI makes sure they actually ran. Each test process gets its
own PostgreSQL schema, so packages can run in parallel.

Worth singling out: every adapter has to pass one shared contract test, which
makes it structurally hard for an adapter to claim a capability it hasn't
implemented, or to quietly return nothing for one it declares unsupported. The
checked-in OpenAPI document is also asserted against the live route table in
both directions, so it can't drift. [docs/testing.md](docs/testing.md) covers
the rest.

## Running it

- `GET /health` — liveness, no dependency checks, safe for restart decisions.
- `GET /ready` — readiness; checks PostgreSQL, Redis and object storage, 503s
  when a required one is down.
- `GET /metrics` — Prometheus: `api_requests_total`,
  `api_request_duration_seconds`, `events_received_total`,
  `events_rejected_total`, plus the Go runtime collectors. The worker exposes
  its own on `WORKER_HEALTH_PORT`.

Every request carries an `X-Request-ID` that's echoed back and attached to each
log line and audit row it produces. Tokens, passwords and authorization headers
are redacted at the log handler, so they can't be logged by accident.

Both binaries shut down gracefully — the API drains in-flight requests, the
worker finishes the slice it's writing — so a deploy won't leave an import half
applied. Deployment, backup and retention notes are in
[docs/operations.md](docs/operations.md).

## Documentation

- [docs/architecture.md](docs/architecture.md) — how the pieces fit, and why
- [docs/data-model.md](docs/data-model.md) — the canonical model and the schema
- [docs/providers.md](docs/providers.md) — every adapter, endpoint and limitation
- [docs/csv-import.md](docs/csv-import.md) — the CSV format and its validation
- [docs/tracking.md](docs/tracking.md) — the tracker, privacy, abuse handling
- [docs/testing.md](docs/testing.md) — testing, automated and by hand
- [docs/operations.md](docs/operations.md) — running it in production
- `docs/openapi.json`, or `/docs` on a running server — the API contract

## Contributing

Bug reports and patches are welcome. Run `make check` before opening a PR; CI
runs the same thing plus the integration suite and a Docker build. New provider
adapters need to pass the contract test in `internal/providers/contract_test.go`
and declare their real capabilities — an adapter that overstates what its
provider can do won't get merged.
