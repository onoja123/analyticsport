# Operations

## Deployment shape

Two stateless binaries from one image:

- **`api`** — the HTTP server. Scale horizontally behind a load balancer.
- **`worker`** — background jobs. Scale horizontally; the queue distributes work
  and every task is idempotent.

Plus PostgreSQL, Redis, and optionally an S3-compatible store.

Run **one** of them with `DATABASE_AUTO_MIGRATE=true` — the compose file gives
that to the API and starts the worker only once the API is healthy. Migrations
take an advisory lock, so a concurrent start is safe rather than corrupting, but
having one owner keeps deploys easy to reason about.

## Probes

| Endpoint | Use |
|---|---|
| `GET /health` | Liveness. No dependency checks, so a database blip does not trigger restarts. |
| `GET /ready` | Readiness. Checks PostgreSQL, Redis and object storage; 503 when a required one is down. |
| `GET /metrics` | Prometheus. |

The worker exposes the same three on `WORKER_HEALTH_PORT` (default 8081).

Object storage reports `disabled` rather than failing when it is not configured,
because it is optional.

## Metrics

| Metric | Type | Labels |
|---|---|---|
| `api_requests_total` | counter | route, method, status |
| `api_request_duration_seconds` | histogram | route, method |
| `events_received_total` | counter | |
| `events_rejected_total` | counter | reason |

The `route` label is the matched pattern, never the raw path, so identifiers
cannot explode the label cardinality.

Worth alerting on:

- `rate(events_rejected_total{reason="bot_filtered"}[5m])` rising sharply —
  either a crawl or a misconfigured filter.
- `api_request_duration_seconds` on `/v1/collect` — the ingest hot path.
- Readiness flapping — usually the database connection pool.

## Logging

Structured JSON by default (`LOG_FORMAT=text` for local work). Every line
carries the fields relevant to its operation: `request_id`, `user_id`,
`organization_id`, `project_id`, `import_id`, `task_id`, `provider`.

`X-Request-ID` is accepted from an upstream proxy or generated, echoed back, and
attached to every log line and audit row the request produces.

Access tokens, refresh tokens, passwords, API keys, cookies and authorization
headers are redacted **at the log handler**, so they cannot be logged even by a
mistaken call site.

## Backups

PostgreSQL holds everything that matters. Object storage holds only raw import
payloads and generated export files, both reproducible.

```bash
pg_dump --format=custom --file=analyticsport-$(date +%F).dump "$DATABASE_URL"
```

Redis holds queue state, rate-limit counters and session mappings. Losing it
means in-flight jobs are lost and sessions reset; imports are recoverable
because the import row survives and a new task can be queued for it. Persistence
is enabled in the compose file anyway.

Test restores. A backup that has never been restored is a hypothesis.

## Retention

Retention is **per project** and always explicit. A project with no
`retention_days` keeps its analytics indefinitely, so the sweeper can never
delete history nobody asked it to delete.

```bash
curl -X PATCH "$API/v1/projects/$ID" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"retention_days": 730}'

# Remove the limit entirely:
curl -X PATCH "$API/v1/projects/$ID" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"clear_retention": true}'
```

The sweep runs hourly, deletes raw events in bounded batches so a long-overdue
run does not hold one enormous transaction, and removes expired export files
along with their object-storage objects.

## Scaling notes

**Ingest** is the hot path. It does one cached project lookup, one Redis
round trip for the session, and one insert. The project cache is per replica
with a 30-second TTL — deliberately not shared, because a shared cache would add
a network round trip to the exact path it is meant to speed up.

**Aggregation** is the expensive part, since it recomputes rather than
increments. It is bounded by scheduling per day and by collapsing repeated
requests for the same day into one task within a 90-second window.

**Imports** are bounded by the provider's API, not by AnalyticsPort. A Vercel
import costs one request per day per dimension; eighteen months across five
dimensions is roughly 2,700 requests. Rate-limit handling and checkpoints matter
more here than concurrency.

**PostgreSQL** is the first thing to grow. `analytics_events` is the large
table; the daily aggregates stay small because they are one row per project per
day per origin. If raw events become the constraint, partitioning
`analytics_events` by month is the natural next step — the aggregates would not
need to change, because they are derived.

## Security checklist

- TLS terminates in front of the API. `Strict-Transport-Security` is set
  automatically when the request arrived over TLS.
- `ENCRYPTION_KEY` is a base64 32-byte key. Rotating it makes existing provider
  connections undecryptable; they are reported as `provider_credentials_expired`
  and must be reconnected.
- `JWT_SECRET` must be at least 32 characters. Rotating it invalidates every
  session.
- Set `TRUSTED_PROXY_CIDRS` to your load balancer's networks. Leave it empty if
  the API is directly exposed: an empty list means no forwarded header is
  trusted, which is the safe default.
- Set `CORS_ALLOWED_ORIGINS` to your dashboard origins only. The collection
  endpoint has its own permissive policy but never allows credentials.
- Passwords are Argon2id with the parameters recorded inside each hash, so the
  defaults can be raised without invalidating existing credentials.
- API keys are stored as a SHA-256 digest of a 256-bit random secret; only the
  prefix is kept in clear, so a key can be identified and revoked.
- Audit logging is on for every mutating action and cannot be disabled.

## Shutdown

Both binaries handle `SIGINT` and `SIGTERM`.

The API stops accepting connections and drains in-flight requests within
`HTTP_SHUTDOWN_TIMEOUT`. The worker finishes the slice it is writing within
`WORKER_SHUTDOWN_TIMEOUT` before stopping, so a deploy never leaves an import
half applied. An import interrupted anyway resumes from its checkpoint when the
task is redelivered.

Set your orchestrator's termination grace period above both.

## Common problems

**Imports stay `pending`.** The worker is not running, or points at a different
Redis. Check `GET /ready` on the worker's health port.

**`provider_credentials_expired`.** The token was revoked, expired, or
`ENCRYPTION_KEY` was rotated. Reconnect the provider.

**Tracking status stays `waiting`.** The snippet is missing, the page is on
localhost (never tracked), the user agent looks automated, or
`enforce_domains` is on and the hostname is not registered. The collect response
names the reason.

**The dashboard shows zero after an import.** Aggregation runs after the import
completes; check the import's status and reconciliation. A CSV broken down by a
dimension derives its daily totals, so the overview should not be empty.

**Numbers disagree with the old provider.** Expected, and worth understanding
rather than reconciling away. Different products define visitors and sessions
differently, and if the old provider is still collecting, both are counting the
same traffic independently. The migration report warns about exactly this.
