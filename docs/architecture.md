# Architecture

AnalyticsPort is two binaries over PostgreSQL and Redis, plus an optional
S3-compatible store.

```
                     ┌──────────────────────┐
                     │   Dashboard (yours)  │
                     └───────────┬──────────┘
                                 │ HTTPS
                                 ▼
   customer sites ──────▶ ┌─────────────┐        ┌─────────────┐
   (tracker)              │  cmd/api    │        │ cmd/worker  │
                          │             │        │             │
                          │ auth        │        │ imports     │
                          │ projects    │        │ aggregation │
                          │ providers   │        │ reconcile   │
                          │ analytics   │        │ exports     │
                          │ /v1/collect │        │ sync        │
                          └──────┬──────┘        │ retention   │
                                 │               └──────┬──────┘
              ┌──────────────────┼──────────────────────┤
              ▼                  ▼                      ▼
        PostgreSQL            Redis              Object storage
        canonical data      queue, limits,       raw payloads,
                            sessions             export files
                                 │
                                 ▼
                        ┌──────────────────┐
                        │ Provider adapters│
                        │ vercel netlify   │
                        │ pxxl brimble ... │
                        └──────────────────┘
```

Both binaries build their dependency graph in `internal/app`, so there is one
wiring path and no service constructs another.

---

## The three decisions that shape everything

### 1. Provider knowledge stops at the adapter

Adapters return records already normalised into the canonical model. The import
pipeline, the dashboard, the exports and the migration wizard all work in terms
of `analytics.Fact`, `analytics.Event` and `analytics.Dimension`. There is no
provider branch anywhere downstream.

The consequence worth stating: a provider's limitations have to be expressed as
*data*, not as special cases. That is what `Capabilities` is for. Vercel cannot
report sessions, so it declares `sessions: unsupported`; the pipeline stores
`sessions_supported = false`; the query layer reports the metric as
`unsupported`. No code anywhere knows that this particular gap belongs to
Vercel.

### 2. Aggregates are derived, never incremented

```
imported_facts ──┐
                 ├──▶ analytics_daily + analytics_daily_{paths,countries,...}
analytics_events ┘
```

Imports append to a fact ledger keyed by
`sha256(project, provider, source project, date, dimension, value)`. Tracked
events are stored raw, deduplicated on `(project_id, dedupe_key)`.

The daily tables are **recomputed** from those sources: delete the range, insert
the rollup, in one transaction. Nothing is ever `+= 1`.

That single decision is what makes re-running an import safe, a redelivered job
harmless, and a backfill after a retention sweep correct. Idempotency is a
property of the design rather than a discipline the code has to maintain.

The trade-off is that recomputation costs more than incrementing. It is bounded
by scheduling aggregation per day, and by collapsing repeated requests for the
same day into one task.

### 3. Long work never happens in a request

The HTTP layer validates, records and queues. Everything else runs in the
worker:

| Task | Queue | Retries |
|---|---|---|
| `analytics:import` | default | 5, escalating 0s → 5s → 30s → 2m → 10m with jitter |
| `analytics:aggregate` | critical | 3 |
| `analytics:reconcile` | default | 3 |
| `analytics:export` | low | 3 |
| `provider:sync` | low | 2 |
| `analytics:retention` | low | scheduled hourly |

Normalisation happens inside the import task rather than as its own task,
because it is not independently resumable: it only makes sense in the context of
the page it came from.

---

## The import pipeline

```
create ──▶ queue ──▶ claim ──▶ fetch ──▶ normalise ──▶ persist ──▶ aggregate ──▶ reconcile ──▶ done
                       ▲          │                       │
                       └──────────┴── checkpoint ─────────┘
```

Each step matters for a specific failure:

- **Claim** is a conditional update from `pending`/`running` to `running`. A
  task the queue delivers twice cannot start a second run, and a cancelled or
  finished import is not resurrected.
- **Checkpoint** is written after each slice is durable. A retried import
  resumes from there instead of refetching the whole range.
- **Cancellation** is checked between slices only. Stopping at an arbitrary
  point could leave a partially written slice; stopping between them cannot.
- **Aggregate** recomputes only the days the import actually touched.
- **Reconcile** compares what the source reported against what the ledger holds
  and stores the difference. A discrepancy is reported, never hidden.

Transient failures return `imports.ErrRetryable`, which leaves the import
`running` so the redelivered task resumes. Permanent failures mark it `failed`
with a stable error code. An import that stored data but lost some slices ends
as `completed_with_errors` — distinct from `failed`, because a partially useful
import is not a total loss.

---

## Collection

`POST /v1/collect` is public, authenticated only by the project's tracking id,
which is not a secret. Everything the browser sends is untrusted:

1. **Rate limit** per project and client address, in Redis.
2. **Resolve** the tracking id, from a 30-second in-process cache.
3. **Bot filter**, if the project has it enabled.
4. **Validate** each event: type, URL scheme, sizes, metadata shape. Invalid
   events are reported individually rather than failing the batch.
5. **Derive identity**. In the default anonymous mode the visitor id is
   `sha256(project salt, project id, local date, ip, user agent)`. Nothing is
   stored on the client, and because the date is an input, the identifier
   rotates daily — a visitor cannot be followed across days.
6. **Resolve the session** from Redis with a 30-minute sliding expiry.
7. **Deduplicate** on the client-supplied event id, or on a hash of the event's
   identity truncated to the second, so a retried beacon collapses.
8. **Store**, touch the project's first and last event timestamps, verify any
   matching domain, and schedule aggregation.

The IP address is used for the visitor hash and for geography, then discarded.
It is never stored.

Geography comes only from a CDN header (`CF-IPCountry`, `X-Vercel-IP-Country`),
and only when the request arrived from a network listed in
`TRUSTED_PROXY_CIDRS`. Without that list, no forwarded header is believed —
otherwise any client could set its own country and IP.

---

## Authorization

One matrix, in `internal/organizations/roles.go`:

| Permission | viewer | member | admin | owner |
|---|:---:|:---:|:---:|:---:|
| `analytics:view` | ✓ | ✓ | ✓ | ✓ |
| `imports:manage` | | ✓ | ✓ | ✓ |
| `exports:manage` | | ✓ | ✓ | ✓ |
| `migrations:manage` | | ✓ | ✓ | ✓ |
| `projects:manage` | | | ✓ | ✓ |
| `providers:manage` | | | ✓ | ✓ |
| `projects:delete` | | | ✓ | ✓ |
| `members:manage` | | | ✓ | ✓ |
| `audit:view` | | | ✓ | ✓ |
| `organization:manage` | | | | ✓ |

Every project-scoped endpoint goes through `projects.Service.Authorize`, which
loads the project and checks the caller's role in its organization. A caller who
is not a member gets **404, not 403** — confirming that a project exists would
leak it.

---

## Failure handling summary

| Situation | Behaviour |
|---|---|
| Provider rate limit | Retry honouring `Retry-After` / `X-RateLimit-Reset`, then the ladder |
| Provider 5xx | Retry with exponential backoff and jitter |
| Provider 401 | Fail immediately, mark the connection expired |
| Provider 403 | Fail immediately, mark the connection errored |
| Malformed provider response | Fail with `invalid_response`; never partially parse |
| Duplicate import | Facts collapse on the dedupe key; counted as skipped |
| Partially completed import | Resume from the checkpoint on retry |
| Cancelled import | Stop between slices, terminal state `cancelled` |
| Redelivered job | Conditional claim refuses to restart |
| Database down | Readiness fails; the API returns 503 |
| Redis down | Ingest limiting fails **open** so analytics are not lost; auth limiting fails **closed** so brute-force protection cannot be bypassed |
| Object storage down | Exports and payloads fall back to PostgreSQL |
| Duplicate tracking event | Collapsed on `(project_id, dedupe_key)` |
| Abusive tracking traffic | Rate limited, size limited, bot filtered, optionally domain restricted |
| Expired credentials | Connection marked expired; imports refused with a clear code |
| Concurrent imports | Refused per project and provider |
| Concurrent migrations | Refused by a partial unique index |
