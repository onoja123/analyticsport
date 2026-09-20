#!/usr/bin/env bash
#
# Walks the complete AnalyticsPort migration flow against a running API:
# register, create a project, import history, receive live traffic, view the
# unified timeline, complete the migration and export the result.
#
# Usage: ./scripts/demo.sh [base-url]     (default http://localhost:8080)

set -euo pipefail

API="${1:-http://localhost:8080}"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

EMAIL="demo-$(date +%s)@example.com"
PASSWORD="correct-horse-battery"

bold() { printf '\n\033[1m%s\033[0m\n' "$1"; }
fail() { printf '\033[31m%s\033[0m\n' "$1" >&2; exit 1; }

jqlike() { python3 -c "import sys,json;d=json.load(sys.stdin);print(eval('d'+sys.argv[1]))" "$1"; }

command -v curl >/dev/null || fail "curl is required"
command -v python3 >/dev/null || fail "python3 is required"

bold "0. Checking the API"
curl -fsS "$API/health" >/dev/null || fail "the API is not reachable at $API"
curl -fsS "$API/ready" | python3 -m json.tool

bold "1. Register"
curl -fsS -X POST "$API/v1/auth/register" -H 'Content-Type: application/json' \
  -d "{\"email\":\"$EMAIL\",\"name\":\"Demo User\",\"password\":\"$PASSWORD\",\"organization_name\":\"Demo Labs\"}" \
  > "$WORK/session.json"

TOKEN=$(jqlike "['data']['token']" < "$WORK/session.json")
ORG=$(jqlike "['data']['organization']['id']" < "$WORK/session.json")
AUTH=(-H "Authorization: Bearer $TOKEN")
echo "organization: $ORG"

bold "2. Provider capabilities (what each provider can honestly do)"
curl -fsS "$API/v1/providers/capabilities" | python3 -c "
import sys, json
print(f\"{'provider':<12}{'status':<11}{'source':<8}{'dest':<7}{'import':<8}metrics\")
for p in json.load(sys.stdin)['data']['providers']:
    print(f\"{p['name']:<12}{p['status']:<11}{str(p['source']):<8}{str(p['destination']):<7}\"
          f\"{str(p['historical_import']):<8}{','.join(p.get('supported_metrics') or []) or '-'}\")"

bold "3. Create a project"
curl -fsS -X POST "$API/v1/projects" "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d "{\"organization_id\":\"$ORG\",\"name\":\"My Portfolio\",\"timezone\":\"Africa/Lagos\"}" \
  > "$WORK/project.json"

PROJECT=$(jqlike "['data']['id']" < "$WORK/project.json")
TRACKING=$(jqlike "['data']['tracking_id']" < "$WORK/project.json")
SNIPPET=$(jqlike "['data']['snippet']['html']" < "$WORK/project.json")
echo "project:  $PROJECT"
echo "snippet:  $SNIPPET"

bold "4. Register the domain"
curl -fsS -X POST "$API/v1/projects/$PROJECT/domains" "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d '{"domain":"myapp.com"}' | python3 -m json.tool | head -8

bold "5. Generate 18 months of history and import it"
python3 - "$WORK/history.csv" <<'PY'
import datetime, random, sys
random.seed(7)
end = datetime.date.today() - datetime.timedelta(days=2)
start = end - datetime.timedelta(days=545)
paths = [("/", 0.55), ("/pricing", 0.20), ("/docs", 0.18), ("/contact", 0.07)]
rows = ["date,path,page_views,unique_visitors,sessions"]
day = start
while day <= end:
    daily = random.randint(1800, 3400)
    for path, weight in paths:
        views = int(daily * weight)
        rows.append(f"{day.isoformat()},{path},{views},{int(views*0.42)},{int(views*0.61)}")
    day += datetime.timedelta(days=1)
open(sys.argv[1], "w").write("\n".join(rows) + "\n")
print(f"wrote {len(rows)-1} rows covering {start} to {end}")
PY

curl -fsS -X POST "$API/v1/projects/$PROJECT/imports/csv" "${AUTH[@]}" \
  -F "file=@$WORK/history.csv" > "$WORK/import.json"

IMPORT=$(jqlike "['data']['id']" < "$WORK/import.json")
python3 -c "
import sys, json
d = json.load(open('$WORK/import.json'))
r = d['meta']['report']
print(f\"accepted {r['rows_accepted']} rows, rejected {r['rows_rejected']}, dimension {r['dimension']}\")
print('totals:', r['totals'])
for w in r.get('warnings') or []: print('  warning:', w)"

bold "6. Watch the import (this is what the SSE stream reports)"
for _ in $(seq 1 30); do
  curl -fsS "$API/v1/projects/$PROJECT/imports/$IMPORT" "${AUTH[@]}" > "$WORK/status.json"
  STATUS=$(jqlike "['data']['status']" < "$WORK/status.json")
  python3 -c "
import json
d = json.load(open('$WORK/status.json'))['data']
p = d['progress']
print(f\"  {d['status']:<12} {p['stage']:<12} {p['percent']:>3}%  imported={p['records_imported']} skipped={p['records_skipped']} failed={p['records_failed']}\")"
  case "$STATUS" in completed|completed_with_errors|failed|cancelled) break;; esac
  sleep 1
done

[ "$STATUS" = completed ] || fail "the import finished as $STATUS (is the worker running?)"
python3 -c "
import json
r = json.load(open('$WORK/status.json'))['data']['reconciliation']
print('reconciliation:', r['summary'])"

bold "7. Send live traffic, as the deployed site would"
UA='Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36'
for i in $(seq 1 12); do
  PATH_CHOICE=$(python3 -c "import random;random.seed($i);print(random.choice(['/','/pricing','/docs','/contact']))")
  curl -fsS -o /dev/null -X POST "$API/v1/collect" -H 'Content-Type: application/json' -H "User-Agent: $UA" \
    -d "{\"project_id\":\"$TRACKING\",\"type\":\"page_view\",\"url\":\"https://myapp.com$PATH_CHOICE\",\"referrer\":\"https://www.google.com/\",\"event_id\":\"demo-$i\"}"
done
echo "sent 12 page views"

echo "a bot is filtered:"
curl -fsS -X POST "$API/v1/collect" -H 'Content-Type: application/json' -H 'User-Agent: Googlebot/2.1' \
  -d "{\"project_id\":\"$TRACKING\",\"type\":\"page_view\",\"url\":\"https://myapp.com/\"}" | python3 -m json.tool

echo "waiting for the aggregation job..."
sleep 25

bold "8. One timeline, both sources"
curl -fsS "$API/v1/projects/$PROJECT/analytics/overview?from=2025-01-01&to=$(date +%F)" "${AUTH[@]}" | python3 -c "
import sys, json
d = json.load(sys.stdin)['data']
m, s = d['metrics'], d['sources']
print(f\"Total page views    {m['page_views']['value']:>12,}  ({m['page_views']['quality']})\")
print(f\"  imported history  {s['imported']['page_views']['value']:>12,}\")
print(f\"  AnalyticsPort     {s['tracked']['page_views']['value']:>12,}\")
print(f\"Unique visitors     {m['unique_visitors']['value']:>12,}  ({m['unique_visitors']['quality']})\")
print(f\"Sessions            {m['sessions']['value']:>12,}  ({m['sessions']['quality']})\")"

bold "Top pages"
curl -fsS "$API/v1/projects/$PROJECT/analytics/pages?from=2025-01-01&to=$(date +%F)&limit=5" "${AUTH[@]}" | python3 -c "
import sys, json
for r in json.load(sys.stdin)['data']['rows']:
    print(f\"  {r['value']:<14}{r['page_views']['value']:>10,}\")"

bold "9. Record the migration"
curl -fsS -X POST "$API/v1/projects/$PROJECT/migrations" "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d '{"source_provider":"manual","destination_provider":"brimble","notes":"Demo migration"}' \
  > "$WORK/migration.json"
MIGRATION=$(jqlike "['data']['id']" < "$WORK/migration.json")

curl -fsS -X POST "$API/v1/projects/$PROJECT/migrations/$MIGRATION/verify-tracking" "${AUTH[@]}" | python3 -c "
import sys, json
d = json.load(sys.stdin)
print('tracking:', d['meta']['tracking']['status'], '| migration:', d['data']['status'])"

curl -fsS -X PATCH "$API/v1/projects/$PROJECT/migrations/$MIGRATION" "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d "{\"status\":\"completed\",\"migration_at\":\"$(date -u +%Y-%m-%dT00:00:00Z)\"}" | python3 -c "
import sys, json
d = json.load(sys.stdin)['data']
print('migration:', d['status'], 'boundary:', d['migration_at'])"

bold "10. Migration report"
curl -fsS "$API/v1/projects/$PROJECT/migrations/$MIGRATION/report" "${AUTH[@]}" | python3 -c "
import sys, json
d = json.load(sys.stdin)['data']
print(f\"history imported : {d['history_imported']} ({d['imported_page_views']:,} page views)\")
print(f\"tracked          : {d['tracked_page_views']:,} page views\")
print(f\"continuity       : {d['analytics_continuity']}\")
print(f\"gap              : {d['gap']}\")
for w in d.get('warnings') or []: print('  warning:', w)"

bold "11. Export"
curl -fsS -X POST "$API/v1/projects/$PROJECT/exports" "${AUTH[@]}" -H 'Content-Type: application/json' \
  -d "{\"format\":\"csv\",\"dataset\":\"daily\",\"date_from\":\"$(date -u -v-7d +%F 2>/dev/null || date -u -d '7 days ago' +%F)\",\"date_to\":\"$(date +%F)\"}" \
  > "$WORK/export.json"
EXPORT=$(jqlike "['data']['id']" < "$WORK/export.json")

for _ in $(seq 1 20); do
  ESTATUS=$(curl -fsS "$API/v1/projects/$PROJECT/exports/$EXPORT" "${AUTH[@]}" | jqlike "['data']['status']")
  [ "$ESTATUS" = completed ] && break
  [ "$ESTATUS" = failed ] && fail "the export failed"
  sleep 1
done

echo "export $ESTATUS:"
curl -fsSL "$API/v1/projects/$PROJECT/exports/$EXPORT/download" "${AUTH[@]}"

bold "Done"
echo "project id:   $PROJECT"
echo "tracking id:  $TRACKING"
echo "sign in as:   $EMAIL / $PASSWORD"
