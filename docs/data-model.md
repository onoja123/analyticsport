# The canonical data model

The central architectural decision is that provider data is normalised into a
provider-independent schema. Nothing in the analytics layer knows which hosting
provider a number came from, beyond an opaque `source_provider` label kept for
debugging and reconciliation.

---

## Two sources, one timeline

```
imported_facts ──┐
                 ├──▶ analytics_daily
analytics_events ┘    analytics_daily_paths
                      analytics_daily_countries
                      analytics_daily_referrers
                      analytics_daily_devices
                      analytics_daily_browsers
                      analytics_daily_os
```

**`analytics_events`** holds individual events, almost all of them from the
tracker. Unique on `(project_id, dedupe_key)`.

**`imported_facts`** is the ledger of aggregate rows an import produced —
providers give daily aggregates, not events. Unique on
`(project_id, dedupe_key)`.

**The daily tables are derived** from both, and carry `data_origin` so every
number can be attributed to `imported` or `tracked`. They are recomputed, never
incremented.

---

## The event

```go
type Event struct {
    ID        uuid.UUID
    ProjectID uuid.UUID
    Timestamp time.Time 
    LocalDate time.Time 

    EventType EventType  
    EventName string

    Path, URL, Hostname       string
    Referrer, ReferrerHost    string
    Country, Region, City     string
    DeviceType, Browser, BrowserVersion, OS string
    ScreenWidth, ScreenHeight *int
    Language, ClientTZ        string

    SessionID, VisitorID      string
    Source, Medium, Campaign  string

    Origin          DataOrigin  
    Provider        string    
    SourceProjectID string
    ProviderEventID string
    ImportID        *uuid.UUID

    DedupeKey string
    Metadata  map[string]any
}
```

Every record preserves where it came from — `source_provider`,
`source_project_id`, `source_record_id`, `data_origin`, `import_id` — which is
what makes reconciliation and debugging possible at all.

### Timestamps are UTC; dates are local

`Timestamp` is stored in UTC. `LocalDate` is the calendar date in the project's
timezone, computed on write.

Storing both is a deliberate denormalisation. Aggregation groups by a project's
local day, and converting on every read would mean an index-defeating expression
in the hot path. An event at 23:30 UTC belongs to the next day for a project in
`Africa/Lagos`, and the timezone integration test asserts exactly that.

---

## The fact

```go
type Fact struct {
    ProjectID uuid.UUID
    ImportID  uuid.UUID
    Provider  string
    SourceProjectID, SourceRecordID string

    Date           time.Time
    Dimension      Dimension 
    DimensionValue string

    PageViews, UniqueVisitors, Sessions int64
    SessionsSupported bool
    Quality           Quality
}
```

### The dedupe key

```go
sha256("fact", project_id, provider, source_project_id, date, dimension, dimension_value)
```

Everything that determines *which measurement* the row represents is included.
The metric values deliberately are **not**, so a corrected figure updates the
existing row instead of creating a second one.

The upsert distinguishes the three outcomes in one statement:

```sql
INSERT INTO imported_facts (...) VALUES (...)
ON CONFLICT (project_id, dedupe_key) DO UPDATE SET ...
WHERE imported_facts.page_views IS DISTINCT FROM EXCLUDED.page_views
   OR ...
RETURNING (xmax = 0) AS inserted
```

`xmax = 0` is true for a tuple this statement inserted and false for one it
updated — the only way to tell them apart in a single upsert. A row whose values
are unchanged matches neither, returns nothing, and is counted as skipped. Those
three counts feed `records_imported` and `records_skipped` directly.

### `sessions_supported`

A provider that cannot report sessions must not contribute zeroes that dilute
the total. The flag separates "the provider reported zero sessions" from "the
provider cannot report sessions", and aggregation sums sessions only over facts
where it is true.

---

## Data quality

| Quality | Meaning |
|---|---|
| `exact` | Directly counted. |
| `estimated` | Derived, typically by summing per-day distinct counts. |
| `partial` | The source truncated its result, or one contributor could not report the metric. |
| `unsupported` | No source could provide it. |

Every metric in every API response carries one:

```json
{ "page_views": { "value": 1384492, "quality": "exact" } }
```

A total is never better than its weakest contributor.

### Why unique visitors are usually estimated

Unique visitors are not additive. A visitor who comes back on three days is one
unique visitor for the period, but appears in three daily counts.

- **Tracked** traffic is counted **exactly**, with `COUNT(DISTINCT visitor_id)`
  over the raw events for the whole period.
- **Imported** history can only be summed from the provider's daily figures,
  because the underlying events do not exist. For a multi-day range that is an
  over-count, so it is labelled `estimated`. For a single day it is `exact`.

This is the honest answer to a real limitation, not a shortcut. Presenting a
sum of daily uniques as an exact period figure would be wrong.

---

## Dimensions

One registry, in `internal/analytics/dimensions.go`, binds each dimension to its
storage:

| Dimension | Table | Value column | Event column |
|---|---|---|---|
| `path` | `analytics_daily_paths` | `path` | `path` |
| `country` | `analytics_daily_countries` | `country` | `country` |
| `referrer` | `analytics_daily_referrers` | `referrer` | `referrer_host` |
| `device` | `analytics_daily_devices` | `device` | `device_type` |
| `browser` | `analytics_daily_browsers` | `browser` | `browser` |
| `os` | `analytics_daily_os` | `os` | `os` |

The specification asks for separate tables per dimension, which is what makes
each table's index narrow and its unique constraint meaningful. Driving them
from one registry means there is still exactly one aggregation code path: adding
a dimension is one registry entry and one migration, not a seventh copy of the
same SQL.

Every identifier in a query comes from this compile-time registry. Request input
never selects an identifier.

`region` and `city` exist on the event but have no aggregate table. They are
only populated when a CDN edge header supplies them, which is too sparse to
build a dashboard on; exposing an empty breakdown would suggest otherwise.

---

## Aggregation

Per origin, per date range, in one transaction:

```sql
DELETE FROM analytics_daily
 WHERE project_id = $1 AND data_origin = $2 AND date BETWEEN $3 AND $4;

INSERT INTO analytics_daily (...)
SELECT project_id, local_date, 'tracked',
       COUNT(*) FILTER (WHERE event_type = 'page_view'),
       COUNT(DISTINCT visitor_id),
       COUNT(DISTINCT session_id),
       'exact', 'exact', NOW()
  FROM analytics_events
 WHERE project_id = $1 AND data_origin = $2 AND local_date BETWEEN $3 AND $4
 GROUP BY project_id, local_date;
```

The imported variant reads `imported_facts` instead and rolls up quality with:

```sql
CASE WHEN bool_or(quality = 'unsupported') THEN 'unsupported'
     WHEN bool_or(quality = 'partial')     THEN 'partial'
     WHEN bool_or(quality = 'estimated')   THEN 'estimated'
     ELSE 'exact' END
```

Delete-then-insert inside a transaction means a dashboard read never sees a
partially cleared range, and recomputation converges rather than accumulating.

---

## The migration boundary

```sql
CREATE TABLE migrations (
    id                        UUID PRIMARY KEY,
    project_id                UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    source_provider           TEXT NOT NULL,
    destination_provider      TEXT NOT NULL,
    migration_at              TIMESTAMPTZ,
    status                    TEXT NOT NULL,
    tracking_verified_at      TIMESTAMPTZ,
    ...
);

CREATE UNIQUE INDEX migrations_one_active_per_project_idx ON migrations (project_id)
    WHERE status IN ('planning', 'importing', 'tracking');
```

`migration_at` is the boundary between imported history and tracked traffic. It
is set by the user and never inferred from the first tracked event, which can
arrive long before or after the real cutover.

The partial unique index enforces one in-flight migration per project at the
database level, because two would make the boundary ambiguous.

A migration cannot be marked `completed` until a tracked event has arrived
**and** the boundary has been confirmed. Recording a completion that never
happened is the one thing a migration tool must not do.

---

## Migrations and schema evolution

SQL files in `migrations/`, embedded in both binaries.

```
0001_core.sql               users, organizations, projects, domains, api keys, audit, usage
0002_providers_imports.sql  connections, imports, the fact ledger, migrations, exports
0003_analytics.sql          events and the daily aggregates
0004_import_payloads.sql    upload handover and generated export files
```

The runner takes a PostgreSQL advisory lock, so several replicas starting at
once cannot apply the same file twice. Each file runs in its own transaction
together with its bookkeeping row, so a failure leaves the schema at a known
version. Checksums are recorded: editing an applied migration is a startup
error, not silent drift.
