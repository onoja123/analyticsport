# CSV import

Provider APIs are the exception, not the rule. Netlify, Brimble, Pxxl and
Cloudflare all publish analytics products without a query API, so CSV import is
how history reaches AnalyticsPort from most places.

```bash
curl -X POST "$API/v1/projects/$PROJECT_ID/imports/csv" \
  -H "Authorization: Bearer $TOKEN" \
  -F "file=@history.csv"
```

The file is validated **synchronously** and the report comes back with the
response, so a broken export is rejected immediately with the exact lines at
fault rather than failing in a worker minutes later. The import itself then runs
in the background.

---

## Format

```csv
date,path,page_views,unique_visitors,sessions
2026-01-01,/,1200,600,800
2026-01-01,/pricing,340,210,280
2026-01-02,/,900,500,700
```

**Required:** a `date` column, and at least one of `page_views`,
`unique_visitors`, `sessions`.

**Optional:** exactly one dimension column — `path`, `country`, `referrer`,
`device`, `browser` or `os`.

### Why only one dimension per file

A row naming two dimensions at once (`path` *and* `country`) describes a cell in
a cross-tabulation. The canonical model stores one dimension per fact, so such a
row could not be attributed to either dimension without counting its metrics
twice. Files with more than one dimension column are rejected with an
explanation. Upload one file per dimension instead.

### Accepted spellings

Headers are case-insensitive, trimmed, and a UTF-8 byte-order mark is ignored.
These aliases are accepted so exports from other tools import unedited:

| Alias | Canonical |
|---|---|
| `pageviews`, `page views`, `views` | `page_views` |
| `visitors`, `uniques` | `unique_visitors` |
| `visits` | `sessions` |
| `page`, `pathname`, `url` | `path` |
| `referer`, `source` | `referrer` |
| `device_type` | `device` |

Dates are accepted as `YYYY-MM-DD` (documented), RFC 3339, `YYYY/MM/DD` or
`DD/MM/YYYY`. Numbers may carry thousands separators: `"1,200"` is 1200.

---

## What validation does

1. **Headers** — unknown columns are a hard error, so a misspelled header cannot
   be silently ignored and its data lost.
2. **Dates** — a row with an unparsable date is rejected and reported with its
   line number.
3. **Numbers** — non-numeric or negative values are rejected per row.
4. **Duplicates** — rows repeating a `(date, dimension value)` pair are summed
   rather than the last one silently winning, and the merge is reported.
5. **Sanity** — a row claiming more unique visitors than page views is imported
   unchanged but produces a warning, because it cannot describe real traffic.
6. **Limits** — 16 MB and 500,000 rows.

Bad rows do not fail the file. They are counted, reported with line numbers and
skipped, and the good rows are imported. A file with *no* usable rows is
rejected outright.

### The report

```json
{
  "rows_read": 2384,
  "rows_accepted": 2384,
  "rows_rejected": 0,
  "duplicate_rows_merged": 0,
  "dimension": "path",
  "has_sessions": true,
  "totals": { "page_views": 1529324, "unique_visitors": 641125, "sessions": 931693 },
  "date_from": "2025-01-01",
  "date_to": "2026-08-19",
  "warnings": [
    "The file breaks traffic down by path. Daily totals are derived by summing those rows and are marked estimated, because a partial breakdown would understate the day."
  ]
}
```

---

## Derived daily totals

A file broken down by a dimension does not state each day's total. Without one,
the dashboard overview would read zero while the breakdown showed traffic.

AnalyticsPort therefore derives the daily total by summing that day's rows, and
marks it **`estimated`**. The derivation is only correct if the file enumerates
every value for the day; a top-10 export would understate it. Labelling it
estimated is the honest way to be useful here: you get a total, and you are told
how it was arrived at.

If your file already contains daily totals — rows with no dimension value, or a
file with no dimension column at all — those are stored as `exact` and nothing
is derived.

---

## Sessions

A file without a `sessions` column produces facts with
`sessions_supported = false`. Those days report sessions as **`unsupported`**,
not as zero.

The distinction matters when combining sources: a zero would drag the session
total down as though those days genuinely had none.

---

## Re-importing is safe

Every fact is keyed by
`sha256(project_id, provider, source_project_id, date, dimension, dimension_value)`.
The metric values are deliberately **not** part of the key.

- Upload the same file twice: every row collapses onto the same key, nothing is
  written, and the second import reports `records_imported: 0`,
  `records_skipped: N`.
- Upload a corrected file: the rows update in place. One row per measurement,
  carrying the latest figures.

The daily aggregates are then recomputed from the ledger, so they converge on
the corrected numbers rather than accumulating.

---

## Reconciliation

Every import is reconciled and the result is stored on it:

```json
{
  "source_reported": { "records": 2980 },
  "imported":        { "records": 2980, "page_views": 1529324 },
  "difference":      { "records": 0 },
  "discrepancy_percent": { "records": 0 },
  "summary": "Import completed. 2980 records discovered and 2980 accounted for, with no discrepancy.",
  "matched": true
}
```

When rows fail, the summary says so with the percentage:

> Import completed with a discrepancy of 0.25%. 6 records failed and were not stored.

Discrepancies are never hidden.

---

## Worked example

Exporting from a provider's dashboard usually gives one file per view. Import
them one at a time:

```bash
# Daily totals, giving exact figures for the overview.
curl -X POST "$API/v1/projects/$PROJECT/imports/csv" -H "Authorization: Bearer $TOKEN" \
  -F "file=@daily-totals.csv"     # date,page_views,unique_visitors,sessions

# Then the breakdowns, each as its own file.
curl -X POST "$API/v1/projects/$PROJECT/imports/csv" -H "Authorization: Bearer $TOKEN" \
  -F "file=@by-page.csv"          # date,path,page_views,unique_visitors

curl -X POST "$API/v1/projects/$PROJECT/imports/csv" -H "Authorization: Bearer $TOKEN" \
  -F "file=@by-country.csv"       # date,country,page_views,unique_visitors
```

Because the totals file arrived first with `exact` quality, the derived
estimates from the breakdown files do not replace it: totals and breakdowns are
separate facts, keyed by different dimensions.

Only one import runs per project and provider at a time; a second upload while
one is in flight is refused with `import_already_in_progress`.
