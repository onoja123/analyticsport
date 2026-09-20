# Provider integrations

Every adapter in this repository is built against a provider's real, published
API. Where an API does not exist, the adapter says so and refuses, rather than
returning an empty result that would be indistinguishable from a working
integration seeing no traffic.

The live matrix is at `GET /v1/providers/capabilities`. This document explains
what is behind each row.

---

## The contract

```go
type Provider interface {
    Name() Name
    Capabilities() Capabilities

    Connect(ctx context.Context, config ConnectConfig) (*Connection, error)
    ListProjects(ctx context.Context, conn *Connection) ([]RemoteProject, error)
    GetAnalytics(ctx context.Context, conn *Connection, project RemoteProject,
        query AnalyticsQuery) (AnalyticsPage, error)

    Supports(metric analytics.Metric) bool
}
```

Adding a provider means implementing this and registering it in
`internal/app/providers.go`. Nothing else changes: the import pipeline, the
dashboard, the migration wizard and the export layer all work in terms of the
canonical model.

`GetAnalytics` returns rows that are **already normalised**. Translation from
the provider's vocabulary happens inside the adapter, which is what keeps
`if provider == "vercel"` out of the rest of the codebase.

### Pagination is the adapter's business

`AnalyticsQuery.Cursor` is opaque and provider defined. The importer only ever
echoes back what the adapter returned:

```go
for {
    page, err := provider.GetAnalytics(ctx, conn, remote, query)
    // ... persist page.Rows ...
    if !page.HasMore { break }
    query.Cursor = page.NextCursor
}
```

A provider that pages with a token uses the token. Vercel, which has no cursor
at all, encodes its own position in the range. The importer cannot tell the
difference, and the checkpoint it stores makes a retried import resume rather
than restart.

### Errors are classified, not guessed

Adapters return `providers.Error` with one of:

`authentication_error`, `permission_error`, `rate_limit`, `provider_unavailable`,
`invalid_response`, `unsupported_metric`, `invalid_project`, `unknown`.

The pipeline retries only `rate_limit`, `provider_unavailable` and `unknown`.
Everything else is deterministic, and retrying it would only consume the
provider's quota. An `authentication_error` additionally marks the stored
connection expired, so the dashboard can ask for a reconnect instead of leaving
the user to guess why imports keep failing.

### Data quality is part of the answer

Every row carries a quality:

| Quality | Meaning |
|---|---|
| `exact` | Directly counted. |
| `estimated` | Derived, typically by summing per-day distinct counts. |
| `partial` | The source truncated its result. |
| `unsupported` | No source could provide the metric at all. |

A total is never reported as better than its weakest contributor.

---

## Vercel

**Status:** available · **Source:** yes · **Destination:** yes · **Historical import:** yes

Built against the public REST API:

| Purpose | Endpoint |
|---|---|
| Identify the account | `GET /v2/user` |
| Discover projects | `GET /v9/projects` |
| Query analytics | `GET /v1/query/web-analytics/visits/aggregate` |
| OAuth exchange | `POST /v2/oauth/access_token` |

Reference: <https://vercel.com/docs/analytics/web-analytics-api> and
<https://vercel.com/docs/rest-api>.

### Authentication

Either a personal access token or the integration OAuth flow. Team-owned
projects need a `teamId`, which the adapter stores on the connection and
attaches to every request. The credential is verified against `/v2/user` before
it is stored, so a bad token is rejected at connect time.

### What it can and cannot report

**Supported:** page views, unique visitors.

**Not supported:** sessions. The Vercel visits dataset reports `pageviews` and
`visitors` only; there is no session metric. The adapter declares
`sessions: unsupported`, the import stores facts with `sessions_supported =
false`, and the dashboard reports the session total as `unsupported` rather than
as zero. A zero would be a lie about what Vercel measured.

**Dimensions:** `path` (`requestPath`), `country`, `referrer`
(`referrerHostname`), `device` (`deviceType`), `browser` (`browserName`),
`os` (`osName`).

### How it paginates

The aggregate endpoint has no cursor. It has `limit`, capped at 100, and
collapses everything beyond that into a single `Others` row. The adapter
therefore walks a grid:

1. **Totals** — `by=day` over 31-day windows. One request covers a month, and
   every row is exact.
2. **Breakdowns** — `by=<dimension>` for a single day, `limit=100`, repeated for
   each day and then for each requested dimension.

A day whose breakdown came back at the limit, or containing an `Others` row, has
all of its rows marked `partial` and produces a warning naming the day and
dimension. The import completes; it just does not claim precision it does not
have.

The cost is one request per day per dimension. Eighteen months across five
dimensions is roughly 2,700 requests, which is why imports are background jobs
with checkpoints and rate-limit handling rather than something attempted in a
request handler.

### Documented limitations

- Sessions are unavailable.
- Breakdowns are truncated to the top 100 values per day.
- Aggregate queries only reach back as far as the account's plan reporting
  window; days outside it return empty rather than an error, so an import that
  covers them simply finds nothing there.
- Web Analytics must be enabled on the Vercel project, or every query returns no
  rows. A 402 or 410 is translated into `unsupported_metric` with an explanation,
  because the problem is the plan, not the request.

---

## Netlify

**Status:** available · **Source:** no · **Destination:** yes · **Historical import:** no

Built against the public REST API (<https://docs.netlify.com/api/get-started/>):

| Purpose | Endpoint |
|---|---|
| Identify the account | `GET /api/v1/user` |
| Discover sites | `GET /api/v1/sites` (page-number pagination) |

Netlify Analytics is a paid dashboard add-on and Netlify publishes **no REST API
for querying it**. `GetAnalytics` therefore returns `unsupported_metric`, and the
capability matrix reports `historical_import: false`.

Connecting Netlify is optional and only enables site discovery, which helps
confirm where the tracker belongs. To bring history into a Netlify migration,
import it from the previous provider or upload a CSV.

Netlify's documented limit is 500 requests per minute, returned as `429` with
`X-RateLimit-*` headers; the shared client honours both those and `Retry-After`.

---

## Pxxl

**Status:** available · **Source:** no · **Destination:** yes · **Historical import:** no

Built against the Pxxl Platform API (<https://docs.pxxl.app/api/overview>):

| Purpose | Endpoint |
|---|---|
| Discover projects | `GET /projects` |

Base URL `https://gateway.pxxl.dev/api/v3`, authenticated with a workspace API
key as `Authorization: Bearer`. Pxxl documents rate limiting as `429` with
exponential backoff expected, which the shared client does.

The platform API covers deployments, projects, domains, CDN and usage. It has
**no analytics or pageview endpoint**, so history cannot be imported from Pxxl.
Connecting it is optional and only enables project discovery.

One honest note about the implementation: Pxxl publishes the endpoints and the
authentication scheme but not the response envelope. The decoder accepts a bare
array, a `data` envelope or a `projects` envelope, and fails with
`invalid_response` on anything else. It validates rather than assumes.

---

## Brimble

**Status:** available · **Source:** no · **Destination:** yes · **Historical import:** no
· **Requires connection:** no

Brimble ships its own Web Analytics product
(<https://paper.brimble.io/analytics/web-analytics>), but its published API
reference covers sandboxes, volumes and snapshots only. There is no documented
endpoint for querying analytics or for listing projects.

Rather than scrape undocumented endpoints that could change without notice,
Brimble is supported exactly the way the product specification anticipates: as a
destination that needs no credentials at all. Select it, install the snippet,
deploy, and AnalyticsPort receives the traffic directly.

`Connect` returns an explicit unsupported error rather than silently succeeding,
so no useless connection row is left behind.

**Double-counting warning.** If Brimble Web Analytics stays enabled alongside the
AnalyticsPort tracker, the same traffic is counted by two independent systems
that use different visitor definitions. The two dashboards will not agree. The
migration report says so; AnalyticsPort does not disable anything on your behalf.

---

## Cloudflare

**Status:** planned · **Source:** no · **Destination:** yes · **Historical import:** no

There is no Cloudflare integration. The provider is registered so the capability
matrix, the migration wizard and the API surface can name it, and every
operation returns a clear unsupported error.

Cloudflare Pages already works as a destination, because the tracker is hosting
independent. To bring history from Cloudflare today, export it from the
Cloudflare dashboard and upload it through the CSV import.

---

## Manual (CSV)

**Status:** available · **Source:** yes · **Historical import:** yes

The pseudo-provider for data you supply directly. It exists so manually imported
records carry a source provider like every other record, and so the capability
matrix can advertise CSV import next to the API-backed providers.

It supports all three metrics and all six dimensions, because a file can contain
whatever it contains. AnalyticsPort validates the structure, not the accuracy —
that caveat is in its declared limitations. See
[csv-import.md](csv-import.md).

---

## Adding a provider

1. Create `internal/providers/<name>/`.
2. Implement `providers.Provider`. Declare capabilities honestly: every metric
   needs an explicit entry, and an unsupported one needs a reason.
3. Normalise inside the adapter. Return `providers.Row` values, never provider
   shapes.
4. Classify errors with `providers.ClassifyStatus` and
   `providers.RetryTransient`, or handle a status specially first if the
   provider gives it a particular meaning.
5. Register it in `internal/app/providers.go` and in the contract test's
   `allProviders()`.
6. Write adapter tests that replay the provider's documented response shapes
   against an `httptest` server.

The shared contract test then applies automatically, and will fail if the
adapter's declarations and behaviour disagree.
