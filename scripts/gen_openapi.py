#!/usr/bin/env python3
"""Generate docs/openapi.json.

The document is a checked-in artefact rather than something built at runtime,
so the API contract is reviewable in a diff. internal/httpapi/openapi_test.go
asserts that every route the router registers appears here, which is what keeps
the two from drifting.
"""
import json, pathlib

SEC_SESSION = [{"sessionCookie": []}, {"bearerToken": []}, {"apiKey": []}]

# Shared error responses live in components.responses and are referenced, so the
# document stays small and every endpoint documents failures identically.
SHARED_ERRORS = {
    "BadRequest": "The request was malformed.",
    "Unauthorized": "Authentication is missing or invalid.",
    "Forbidden": "The caller's role does not permit this action.",
    "NotFound": "The resource does not exist, or is not visible to the caller.",
    "Conflict": "The request conflicts with the current state of the resource.",
    "PayloadTooLarge": "The request body is too large.",
    "UnsupportedMediaType": "The request content type is not supported.",
    "ValidationFailed": "The request failed validation.",
    "RateLimited": "The rate limit was exceeded.",
    "InternalError": "An unexpected error occurred.",
    "ProviderError": "The provider rejected the request or was unreachable.",
    "ServiceUnavailable": "A required dependency is unavailable.",
}

def err(desc):
    return {"description": desc,
            "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorEnvelope"}}}}

def eref(name):
    return {"$ref": f"#/components/responses/{name}"}

def ok(schema, desc="Success", example=None):
    content = {"schema": schema}
    if example is not None:
        content["example"] = example
    return {"description": desc, "content": {"application/json": content}}

def envelope(data_schema):
    return {"type": "object", "required": ["data"], "properties": {
        "data": data_schema,
        "meta": {"type": "object", "additionalProperties": True}}}

def ref(name):
    return {"$ref": f"#/components/schemas/{name}"}

def listing(name):
    return envelope({"type": "array", "items": ref(name)})

COMMON_ERRORS = {
    "400": eref("BadRequest"),
    "401": eref("Unauthorized"),
    "403": eref("Forbidden"),
    "404": eref("NotFound"),
    "422": eref("ValidationFailed"),
    "429": eref("RateLimited"),
    "500": eref("InternalError"),
}

def op(tag, summary, description, *, security=True, params=None, body=None,
       responses=None, extra_errors=None, operation_id=None):
    o = {
        "tags": [tag],
        "summary": summary,
        "description": description,
        "responses": dict(responses or {}),
    }
    if operation_id:
        o["operationId"] = operation_id
    if security:
        o["security"] = SEC_SESSION
    else:
        o["security"] = []
    if params:
        o["parameters"] = params
    if body:
        o["requestBody"] = body
    errors = dict(COMMON_ERRORS)
    if not security:
        errors.pop("401"); errors.pop("403")
    errors.update(extra_errors or {})
    for code, resp in errors.items():
        o["responses"].setdefault(code, resp)
    return o

def json_body(schema, example=None, required=True):
    content = {"schema": schema}
    if example is not None:
        content["example"] = example
    return {"required": required, "content": {"application/json": content}}

def path_param(name, desc, fmt="uuid"):
    schema = {"type": "string"}
    if fmt:
        schema["format"] = fmt
    return {"name": name, "in": "path", "required": True, "description": desc, "schema": schema}

PROVIDER_PARAM = {"name": "provider", "in": "path", "required": True,
                  "description": "Provider name.",
                  "schema": {"type": "string",
                             "enum": ["vercel", "netlify", "cloudflare", "brimble", "pxxl", "manual"]}}

RANGE_PARAMS = [
    {"name": "from", "in": "query", "required": False,
     "description": "Inclusive start date (YYYY-MM-DD) in the project timezone. Defaults to 29 days before `to`.",
     "schema": {"type": "string", "format": "date"}, "example": "2026-01-01"},
    {"name": "to", "in": "query", "required": False,
     "description": "Inclusive end date (YYYY-MM-DD) in the project timezone. Defaults to today.",
     "schema": {"type": "string", "format": "date"}, "example": "2026-08-21"},
]

PAGE_PARAMS = [
    {"name": "cursor", "in": "query", "required": False,
     "description": "Opaque cursor from a previous response's `meta.pagination.next_cursor`.",
     "schema": {"type": "string"}},
    {"name": "limit", "in": "query", "required": False,
     "description": "Maximum items to return (1-200).",
     "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}},
]

BREAKDOWN_PARAMS = RANGE_PARAMS + [
    {"name": "limit", "in": "query", "required": False,
     "description": "Maximum distinct values to return (1-200).",
     "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 20}},
    {"name": "data_origin", "in": "query", "required": False,
     "description": "Restrict the breakdown to imported history or tracked traffic.",
     "schema": {"type": "string", "enum": ["imported", "tracked"]}},
]

schemas = {
    "ErrorEnvelope": {
        "type": "object", "required": ["error"],
        "properties": {"error": {
            "type": "object", "required": ["code", "message"],
            "properties": {
                "code": {"type": "string",
                         "description": "Stable machine-readable error code.",
                         "example": "provider_authentication_failed"},
                "message": {"type": "string", "example": "Unable to authenticate with the provider."},
                "details": {"type": "object", "additionalProperties": True}}}},
        "example": {"error": {"code": "provider_authentication_failed",
                              "message": "Unable to authenticate with the provider."}},
    },
    "MetricValue": {
        "type": "object", "required": ["value", "quality"],
        "properties": {
            "value": {"type": "integer", "format": "int64", "example": 1384492},
            "quality": {"type": "string", "enum": ["exact", "estimated", "partial", "unsupported"],
                        "description": "How the number was obtained. `estimated` means daily distinct counts were summed; `partial` means the source truncated its result; `unsupported` means no source could provide it."}}},
    "OriginMetrics": {
        "type": "object",
        "properties": {"page_views": ref("MetricValue"),
                       "unique_visitors": ref("MetricValue"),
                       "sessions": ref("MetricValue")}},
    "Period": {"type": "object",
               "properties": {"from": {"type": "string", "format": "date"},
                              "to": {"type": "string", "format": "date"},
                              "timezone": {"type": "string", "example": "Africa/Lagos"}}},
    "User": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "email": {"type": "string", "format": "email"},
        "name": {"type": "string"},
        "created_at": {"type": "string", "format": "date-time"}}},
    "Organization": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "name": {"type": "string"},
        "slug": {"type": "string"},
        "role": {"type": "string", "enum": ["owner", "admin", "member", "viewer"]},
        "created_at": {"type": "string", "format": "date-time"}}},
    "Member": {"type": "object", "properties": {
        "user_id": {"type": "string", "format": "uuid"},
        "email": {"type": "string", "format": "email"},
        "name": {"type": "string"},
        "role": {"type": "string", "enum": ["owner", "admin", "member", "viewer"]},
        "created_at": {"type": "string", "format": "date-time"}}},
    "Session": {"type": "object", "properties": {
        "user": ref("User"),
        "organization": ref("Organization"),
        "token": {"type": "string", "description": "JWT session token. Also set as an HttpOnly cookie."},
        "expires_at": {"type": "string", "format": "date-time"}}},
    "Snippet": {"type": "object", "properties": {
        "script_url": {"type": "string", "format": "uri"},
        "collect_url": {"type": "string", "format": "uri"},
        "tracking_id": {"type": "string"},
        "html": {"type": "string", "description": "Ready-to-paste script tag."}}},
    "Project": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "organization_id": {"type": "string", "format": "uuid"},
        "name": {"type": "string"},
        "slug": {"type": "string"},
        "tracking_id": {"type": "string", "example": "prj_2Yh8s0Kq"},
        "timezone": {"type": "string", "example": "Africa/Lagos"},
        "tracking_mode": {"type": "string", "enum": ["anonymous", "cookie", "no_cookie"]},
        "bot_filtering": {"type": "boolean"},
        "enforce_domains": {"type": "boolean"},
        "retention_days": {"type": "integer", "nullable": True,
                           "description": "Null means data is retained indefinitely."},
        "first_event_at": {"type": "string", "format": "date-time", "nullable": True},
        "last_event_at": {"type": "string", "format": "date-time", "nullable": True},
        "snippet": ref("Snippet"),
        "created_at": {"type": "string", "format": "date-time"},
        "updated_at": {"type": "string", "format": "date-time"}}},
    "Domain": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "domain": {"type": "string", "example": "iamthecode.xyz"},
        "verified": {"type": "boolean"},
        "verification_token": {"type": "string"},
        "verified_at": {"type": "string", "format": "date-time", "nullable": True},
        "created_at": {"type": "string", "format": "date-time"}}},
    "MetricSupport": {"type": "object", "properties": {
        "supported": {"type": "boolean"},
        "quality": {"type": "string", "enum": ["exact", "estimated", "partial", "unsupported"]},
        "note": {"type": "string"}}},
    "ProviderCapabilities": {"type": "object", "properties": {
        "name": {"type": "string"},
        "status": {"type": "string", "enum": ["available", "planned"]},
        "source": {"type": "boolean", "description": "History can be read from this provider."},
        "destination": {"type": "boolean", "description": "A project can be migrated to this provider."},
        "historical_import": {"type": "boolean"},
        "requires_connection": {"type": "boolean"},
        "auth_methods": {"type": "array", "items": {"type": "string", "enum": ["token", "oauth", "none"]}},
        "metrics": {"type": "object", "additionalProperties": ref("MetricSupport")},
        "dimensions": {"type": "array", "items": {"type": "string"}},
        "max_history_days": {"type": "integer"},
        "limitations": {"type": "array", "items": {"type": "string"},
                        "description": "Caveats an operator must know before trusting imported numbers."},
        "docs_url": {"type": "string", "format": "uri"},
        "supported_metrics": {"type": "array", "items": {"type": "string"}}}},
    "ProviderConnection": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "provider": {"type": "string"},
        "account_identifier": {"type": "string"},
        "status": {"type": "string", "enum": ["connected", "expired", "revoked", "error"]},
        "last_error": {"type": "string"},
        "last_verified_at": {"type": "string", "format": "date-time", "nullable": True},
        "token_expires_at": {"type": "string", "format": "date-time", "nullable": True},
        "created_at": {"type": "string", "format": "date-time"},
        "updated_at": {"type": "string", "format": "date-time"}},
        "description": "Credentials are never returned; only the fact that a connection exists."},
    "RemoteProject": {"type": "object", "properties": {
        "id": {"type": "string"}, "name": {"type": "string"},
        "url": {"type": "string"}, "domains": {"type": "array", "items": {"type": "string"}},
        "metadata": {"type": "object", "additionalProperties": {"type": "string"}}}},
    "ImportProgress": {"type": "object", "properties": {
        "percent": {"type": "integer", "minimum": 0, "maximum": 100},
        "stage": {"type": "string",
                  "enum": ["queued", "fetching", "normalizing", "persisting", "aggregating", "reconciling", "done"]},
        "records_discovered": {"type": "integer", "format": "int64"},
        "records_imported": {"type": "integer", "format": "int64"},
        "records_skipped": {"type": "integer", "format": "int64"},
        "records_failed": {"type": "integer", "format": "int64"}}},
    "Reconciliation": {"type": "object", "properties": {
        "source_reported": {"type": "object", "additionalProperties": {"type": "integer", "format": "int64"}},
        "imported": {"type": "object", "additionalProperties": {"type": "integer", "format": "int64"}},
        "difference": {"type": "object", "additionalProperties": {"type": "integer", "format": "int64"}},
        "discrepancy_percent": {"type": "object", "additionalProperties": {"type": "number"}},
        "unsupported_metrics": {"type": "array", "items": {"type": "string"}},
        "summary": {"type": "string"},
        "matched": {"type": "boolean"}},
        "description": "Comparison between what the source reported and what was stored. Discrepancies are always reported."},
    "Import": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "project_id": {"type": "string", "format": "uuid"},
        "provider": {"type": "string"},
        "kind": {"type": "string", "enum": ["provider", "csv"]},
        "source_project_id": {"type": "string"},
        "source_project_name": {"type": "string"},
        "status": {"type": "string",
                   "enum": ["pending", "running", "completed", "completed_with_errors", "failed", "cancelled"]},
        "progress": ref("ImportProgress"),
        "date_from": {"type": "string", "format": "date"},
        "date_to": {"type": "string", "format": "date"},
        "dimensions": {"type": "array", "items": {"type": "string"}},
        "reconciliation": ref("Reconciliation"),
        "warnings": {"type": "array", "items": {"type": "string"}},
        "error_code": {"type": "string"},
        "error_message": {"type": "string"},
        "started_at": {"type": "string", "format": "date-time", "nullable": True},
        "completed_at": {"type": "string", "format": "date-time", "nullable": True},
        "created_at": {"type": "string", "format": "date-time"}}},
    "CSVReport": {"type": "object", "properties": {
        "rows_read": {"type": "integer"},
        "rows_accepted": {"type": "integer"},
        "rows_rejected": {"type": "integer"},
        "duplicate_rows_merged": {"type": "integer"},
        "dimension": {"type": "string"},
        "has_sessions": {"type": "boolean"},
        "totals": {"type": "object", "additionalProperties": {"type": "integer", "format": "int64"}},
        "date_from": {"type": "string", "format": "date"},
        "date_to": {"type": "string", "format": "date"},
        "errors": {"type": "array", "items": {"type": "object", "properties": {
            "line": {"type": "integer"}, "column": {"type": "string"}, "message": {"type": "string"}}}},
        "warnings": {"type": "array", "items": {"type": "string"}}}},
    "TimeseriesPoint": {"type": "object", "properties": {
        "date": {"type": "string", "format": "date"},
        "imported": ref("OriginMetrics"),
        "tracked": ref("OriginMetrics"),
        "total": ref("OriginMetrics")}},
    "BreakdownRow": {"type": "object", "properties": {
        "value": {"type": "string", "description": "An empty string means the source could not attribute the traffic."},
        "page_views": ref("MetricValue"),
        "unique_visitors": ref("MetricValue")}},
    "Export": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "project_id": {"type": "string", "format": "uuid"},
        "format": {"type": "string", "enum": ["csv", "json"]},
        "dataset": {"type": "string",
                    "enum": ["daily", "paths", "countries", "referrers", "devices", "browsers", "os", "events"]},
        "date_from": {"type": "string", "format": "date"},
        "date_to": {"type": "string", "format": "date"},
        "metrics": {"type": "array", "items": {"type": "string"}},
        "status": {"type": "string", "enum": ["pending", "running", "completed", "failed"]},
        "row_count": {"type": "integer", "format": "int64"},
        "byte_size": {"type": "integer", "format": "int64"},
        "filename": {"type": "string"},
        "download_url": {"type": "string"},
        "error_code": {"type": "string"},
        "error_message": {"type": "string"},
        "expires_at": {"type": "string", "format": "date-time", "nullable": True},
        "completed_at": {"type": "string", "format": "date-time", "nullable": True},
        "created_at": {"type": "string", "format": "date-time"}}},
    "Migration": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "project_id": {"type": "string", "format": "uuid"},
        "source_provider": {"type": "string"},
        "destination_provider": {"type": "string"},
        "migration_at": {"type": "string", "format": "date-time", "nullable": True,
                         "description": "The confirmed boundary between imported history and tracked traffic. Never inferred from the first event."},
        "status": {"type": "string", "enum": ["planning", "importing", "tracking", "completed", "failed"]},
        "import_id": {"type": "string", "format": "uuid", "nullable": True},
        "tracking_verified_at": {"type": "string", "format": "date-time", "nullable": True},
        "notes": {"type": "string"},
        "created_at": {"type": "string", "format": "date-time"},
        "updated_at": {"type": "string", "format": "date-time"}}},
    "MigrationReport": {"type": "object", "properties": {
        "migration": ref("Migration"),
        "history_imported": {"type": "boolean"},
        "imported_page_views": {"type": "integer", "format": "int64"},
        "tracked_page_views": {"type": "integer", "format": "int64"},
        "tracking_status": {"type": "string", "enum": ["waiting", "active", "stalled"]},
        "first_tracked_event_at": {"type": "string", "format": "date-time", "nullable": True},
        "analytics_continuity": {"type": "boolean"},
        "warnings": {"type": "array", "items": {"type": "string"}},
        "gap": {"type": "object", "nullable": True, "properties": {
            "from": {"type": "string", "format": "date"},
            "to": {"type": "string", "format": "date"},
            "days": {"type": "integer"}},
            "description": "Days covered by neither imported history nor tracking."}}},
    "APIKey": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "name": {"type": "string"},
        "prefix": {"type": "string"},
        "last_used_at": {"type": "string", "format": "date-time", "nullable": True},
        "expires_at": {"type": "string", "format": "date-time", "nullable": True},
        "revoked_at": {"type": "string", "format": "date-time", "nullable": True},
        "created_at": {"type": "string", "format": "date-time"},
        "key": {"type": "string", "description": "The plaintext key. Returned only when the key is created."}}},
    "AuditLog": {"type": "object", "properties": {
        "id": {"type": "string", "format": "uuid"},
        "action": {"type": "string", "example": "import.completed"},
        "user_id": {"type": "string", "format": "uuid", "nullable": True},
        "resource_type": {"type": "string"},
        "resource_id": {"type": "string", "format": "uuid", "nullable": True},
        "request_id": {"type": "string"},
        "metadata": {"type": "object", "additionalProperties": True},
        "created_at": {"type": "string", "format": "date-time"}}},
    "UsageSummary": {"type": "object", "properties": {
        "from": {"type": "string", "format": "date"},
        "to": {"type": "string", "format": "date"},
        "total": ref("DailyUsage"),
        "days": {"type": "array", "items": ref("DailyUsage")}}},
    "DailyUsage": {"type": "object", "properties": {
        "date": {"type": "string", "format": "date"},
        "events_received": {"type": "integer", "format": "int64"},
        "events_stored": {"type": "integer", "format": "int64"},
        "events_rejected": {"type": "integer", "format": "int64"},
        "imports_started": {"type": "integer", "format": "int64"},
        "exports_created": {"type": "integer", "format": "int64"}}},
    "CollectEvent": {"type": "object", "required": ["project_id"], "properties": {
        "project_id": {"type": "string", "description": "The project's public tracking id.", "example": "prj_2Yh8s0Kq"},
        "type": {"type": "string", "enum": ["page_view", "custom"], "default": "page_view"},
        "name": {"type": "string", "description": "Required for custom events."},
        "timestamp": {"type": "string", "format": "date-time"},
        "url": {"type": "string", "format": "uri"},
        "path": {"type": "string", "description": "Used only when no url is supplied."},
        "referrer": {"type": "string"},
        "session_id": {"type": "string", "description": "Honoured only in cookie tracking mode."},
        "visitor_id": {"type": "string", "description": "Honoured only in cookie tracking mode."},
        "event_id": {"type": "string", "description": "Client-generated id used to deduplicate retried beacons."},
        "language": {"type": "string"},
        "timezone": {"type": "string"},
        "screen": {"type": "object", "properties": {
            "width": {"type": "integer"}, "height": {"type": "integer"}}},
        "metadata": {"type": "object", "additionalProperties": True},
        "events": {"type": "array", "items": {"type": "object"},
                   "description": "Optional batch. When present, the top-level event fields are ignored."}}},
    "CollectResult": {"type": "object", "properties": {
        "accepted": {"type": "integer"},
        "duplicates": {"type": "integer"},
        "rejected": {"type": "array", "items": {"type": "object", "properties": {
            "index": {"type": "integer"}, "code": {"type": "string"}, "reason": {"type": "string"}}}},
        "warnings": {"type": "array", "items": {"type": "string"}}}},
}

paths = {}

# --- operational -----------------------------------------------------------
paths["/health"] = {"get": op("Operations", "Liveness probe",
    "Returns 200 while the process is running. It performs no dependency checks, so an orchestrator can use it to decide whether to restart the container.",
    security=False,
    responses={"200": ok(envelope({"type": "object", "properties": {
        "status": {"type": "string"}, "version": {"type": "string"}}}),
        "The process is alive.", {"data": {"status": "ok", "version": "1.0.0"}})})}

paths["/ready"] = {"get": op("Operations", "Readiness probe",
    "Checks PostgreSQL, Redis and, when configured, object storage. Returns 503 when any required dependency is unavailable, so traffic is only routed to a replica that can serve it. Object storage reports `disabled` rather than failing when it is not configured.",
    security=False,
    responses={
        "200": ok(envelope({"type": "object", "properties": {
            "ready": {"type": "boolean"}, "version": {"type": "string"},
            "checks": {"type": "object", "additionalProperties": {"type": "string"}}}}),
            "Every dependency is reachable.",
            {"data": {"ready": True, "version": "1.0.0",
                      "checks": {"postgres": "ok", "redis": "ok", "object_storage": "disabled"}}}),
        "503": ok(envelope({"type": "object"}), "A dependency is unavailable.")})}

paths["/metrics"] = {"get": op("Operations", "Prometheus metrics",
    "Exposes `api_requests_total`, `api_request_duration_seconds`, `events_received_total`, `events_rejected_total` and the Go runtime collectors in the Prometheus text format.",
    security=False,
    responses={"200": {"description": "Metrics in the Prometheus exposition format.",
                       "content": {"text/plain": {"schema": {"type": "string"}}}}})}

paths["/openapi.json"] = {"get": op("Operations", "OpenAPI document",
    "Returns this document.", security=False,
    responses={"200": {"description": "The OpenAPI 3 document.",
                       "content": {"application/json": {"schema": {"type": "object"}}}}})}

paths["/docs"] = {"get": op("Operations", "API documentation",
    "Serves a self-contained HTML page that renders the OpenAPI document.", security=False,
    responses={"200": {"description": "HTML documentation.",
                       "content": {"text/html": {"schema": {"type": "string"}}}}})}

tracker_op = op("Tracking", "Tracking script",
    "Serves the browser tracker (about 2.6 KB gzipped). Cached for an hour and validated by ETag. It works on any host, which is what makes analytics survive a change of hosting provider.",
    security=False,
    responses={"200": {"description": "The tracker script.",
                       "content": {"application/javascript": {"schema": {"type": "string"}}}},
               "304": {"description": "The cached copy is current."}})
paths["/analyticsport.js"] = {"get": tracker_op}
paths["/v1/script.js"] = {"get": dict(tracker_op, summary="Tracking script (versioned path)")}

# --- collection ------------------------------------------------------------
paths["/v1/collect"] = {
    "post": op("Tracking", "Collect events",
        "Public ingest endpoint used by the tracker. Accepts one event or a batch. "
        "Authentication is the project's public tracking id; nothing the browser sends is trusted as security data. "
        "The request is rate limited per project and client address, payloads are capped at 64 KB, and obvious bots are filtered when the project enables it. "
        "Individual invalid events are reported in `rejected` rather than failing the whole batch. "
        "`text/plain` is accepted so `navigator.sendBeacon` can post a Blob without triggering a CORS preflight.",
        security=False,
        body=json_body(ref("CollectEvent"), {
            "project_id": "prj_2Yh8s0Kq", "type": "page_view",
            "timestamp": "2026-08-21T00:00:00Z", "path": "/pricing",
            "url": "https://example.com/pricing", "referrer": "https://google.com/",
            "screen": {"width": 1440, "height": 900}}),
        responses={"202": ok(envelope(ref("CollectResult")),
            "The events were accepted. An empty body is returned when nothing was rejected.")},
        extra_errors={"413": eref("PayloadTooLarge"),
                      "415": eref("UnsupportedMediaType")}),
    "get": op("Tracking", "Collect via tracking pixel",
        "Fallback ingest for environments that cannot run JavaScript. The event is a base64url-encoded JSON document in the `e` query parameter and the response is a 1x1 transparent GIF. Errors other than rate limiting still return the pixel, so a rejected event never breaks a page.",
        security=False,
        params=[{"name": "e", "in": "query", "required": True,
                 "description": "Base64url-encoded JSON event.", "schema": {"type": "string"}}],
        responses={"200": {"description": "A 1x1 transparent GIF.",
                           "content": {"image/gif": {"schema": {"type": "string", "format": "binary"}}}}}),
}

# --- auth ------------------------------------------------------------------
paths["/v1/auth/register"] = {"post": op("Authentication", "Register",
    "Creates a user and, unless `organization_name` is empty, a first organization owned by them. Returns a session token, also set as an HttpOnly cookie. Passwords are hashed with Argon2id and never stored or logged in any other form.",
    security=False,
    body=json_body({"type": "object", "required": ["email", "password"], "properties": {
        "email": {"type": "string", "format": "email"},
        "name": {"type": "string", "maxLength": 200},
        "password": {"type": "string", "minLength": 12, "maxLength": 256},
        "organization_name": {"type": "string"}}},
        {"email": "godwin@example.com", "name": "Godwin",
         "password": "correct-horse-battery", "organization_name": "Onoja Labs"}),
    responses={"201": ok(envelope(ref("Session")), "The account was created.")},
    extra_errors={"409": eref("Conflict")})}

paths["/v1/auth/login"] = {"post": op("Authentication", "Log in",
    "Exchanges credentials for a session. The same error is returned for an unknown email and a wrong password, so the endpoint cannot be used to enumerate accounts.",
    security=False,
    body=json_body({"type": "object", "required": ["email", "password"], "properties": {
        "email": {"type": "string", "format": "email"},
        "password": {"type": "string"}}},
        {"email": "godwin@example.com", "password": "correct-horse-battery"}),
    responses={"200": ok(envelope(ref("Session")), "The session was created.")})}

paths["/v1/auth/logout"] = {"post": op("Authentication", "Log out",
    "Clears the session cookie. The JWT stays valid until it expires; sessions are short lived and the API is stateless by design.",
    security=False,
    responses={"200": ok(envelope({"type": "object", "properties": {"logged_out": {"type": "boolean"}}}),
                         "The cookie was cleared.")})}

paths["/v1/auth/me"] = {"get": op("Authentication", "Current user",
    "Returns the caller's profile and every organization they belong to, with their role in each.",
    responses={"200": ok(envelope({"type": "object", "properties": {
        "user": ref("User"),
        "organizations": {"type": "array", "items": ref("Organization")}}}), "The caller's profile.")})}

# --- providers -------------------------------------------------------------
paths["/v1/providers"] = {"get": op("Providers", "List providers",
    "Lists every provider adapter this deployment ships, with its honest capabilities. A provider with no real integration is reported with status `planned` rather than being given a stub that would look like a working integration reporting no traffic.",
    security=False,
    responses={"200": ok(listing("ProviderCapabilities"), "The available providers.")})}

paths["/v1/providers/capabilities"] = {"get": op("Providers", "Capability matrix",
    "The capability matrix the frontend uses to decide which features to offer. It is the contract that stops the UI promising something a provider API cannot deliver: for example Vercel reports `sessions` as unsupported because its Web Analytics API has no session metric, and Netlify, Brimble and Pxxl report `historical_import: false` because none of them publishes an analytics query API.",
    security=False,
    responses={"200": ok(envelope({"type": "object", "properties": {
        "providers": {"type": "array", "items": ref("ProviderCapabilities")}}}),
        "The capability matrix.",
        {"data": {"providers": [
            {"name": "vercel", "status": "available", "source": True, "destination": True,
             "historical_import": True, "supported_metrics": ["page_views", "unique_visitors"],
             "limitations": ["Sessions are not available from the Vercel Web Analytics API."]},
            {"name": "netlify", "status": "available", "source": False, "destination": True,
             "historical_import": False, "supported_metrics": []}]}})})}

paths["/v1/providers/{provider}"] = {"get": op("Providers", "Get a provider",
    "Returns one provider's capabilities and documented limitations.",
    security=False, params=[PROVIDER_PARAM],
    responses={"200": ok(envelope(ref("ProviderCapabilities")), "The provider.")})}

# --- organizations ---------------------------------------------------------
ORG_PARAM = path_param("organization_id", "Organization identifier.")

paths["/v1/organizations"] = {
    "post": op("Organizations", "Create an organization",
        "Creates an organization with the caller as its owner. The organization row and the owner membership are written in one transaction, so an organization can never exist without an owner.",
        body=json_body({"type": "object", "required": ["name"], "properties": {
            "name": {"type": "string", "maxLength": 120},
            "slug": {"type": "string", "pattern": "^[a-z0-9]+(?:-[a-z0-9]+)*$",
                     "description": "Derived from the name when omitted."}}},
            {"name": "Onoja Labs", "slug": "onoja-labs"}),
        responses={"201": ok(envelope(ref("Organization")), "The organization was created.")},
        extra_errors={"409": eref("Conflict")}),
    "get": op("Organizations", "List organizations",
        "Lists the organizations the caller belongs to, with their role in each.",
        responses={"200": ok(listing("Organization"), "The caller's organizations.")}),
}

paths["/v1/organizations/{organization_id}"] = {"get": op("Organizations", "Get an organization",
    "Returns one organization. A caller who is not a member gets 404 rather than 403, so the API does not confirm the existence of organizations they cannot see.",
    params=[ORG_PARAM],
    responses={"200": ok(envelope(ref("Organization")), "The organization.")})}

paths["/v1/organizations/{organization_id}/members"] = {
    "get": op("Organizations", "List members", "Lists the organization's members.",
        params=[ORG_PARAM],
        responses={"200": ok(listing("Member"), "The members.")}),
    "post": op("Organizations", "Add a member",
        "Grants an existing user access. Requires the admin role; only an owner may grant the owner role, so an admin cannot escalate its own tenancy.",
        params=[ORG_PARAM],
        body=json_body({"type": "object", "required": ["email", "role"], "properties": {
            "email": {"type": "string", "format": "email"},
            "role": {"type": "string", "enum": ["owner", "admin", "member", "viewer"]}}},
            {"email": "teammate@example.com", "role": "member"}),
        responses={"201": ok(envelope(ref("Member")), "The member was added.")}),
}

paths["/v1/organizations/{organization_id}/members/{user_id}"] = {
    "delete": op("Organizations", "Remove a member",
        "Revokes a user's access. The last owner cannot be removed, because the organization would become unmanageable.",
        params=[ORG_PARAM, path_param("user_id", "User identifier.")],
        responses={"204": {"description": "The member was removed."}},
        extra_errors={"409": eref("Conflict")}),
}

paths["/v1/organizations/{organization_id}/audit-logs"] = {"get": op("Organizations", "List audit logs",
    "Lists audit entries newest first. Every mutating action records who did what to which resource, together with the request id so an entry can be joined against application logs.",
    params=[ORG_PARAM] + PAGE_PARAMS + [
        {"name": "action", "in": "query", "required": False,
         "description": "Filter by action, for example `import.completed`.", "schema": {"type": "string"}},
        {"name": "resource_id", "in": "query", "required": False,
         "description": "Filter by the affected resource.", "schema": {"type": "string", "format": "uuid"}}],
    responses={"200": ok(listing("AuditLog"), "The audit entries.")})}

paths["/v1/organizations/{organization_id}/usage"] = {"get": op("Organizations", "Usage summary",
    "Daily counts of events received and stored, imports started and exports created. This is the accounting a billing system would price; no billing is implemented.",
    params=[ORG_PARAM] + RANGE_PARAMS,
    responses={"200": ok(envelope(ref("UsageSummary")), "The usage summary.")})}

paths["/v1/organizations/{organization_id}/api-keys"] = {
    "get": op("Organizations", "List API keys",
        "Lists the organization's API keys. Only the prefix is stored in clear; the secret is stored as a digest and cannot be recovered.",
        params=[ORG_PARAM],
        responses={"200": ok(listing("APIKey"), "The API keys.")}),
    "post": op("Organizations", "Create an API key",
        "Creates a key for programmatic access. The plaintext key is returned exactly once, in this response. Present it as `Authorization: ApiKey <prefix>.<secret>`.",
        params=[ORG_PARAM],
        body=json_body({"type": "object", "required": ["name"], "properties": {
            "name": {"type": "string", "maxLength": 120},
            "expires_at": {"type": "string", "format": "date-time"}}},
            {"name": "CI import bot", "expires_at": "2027-01-01T00:00:00Z"}),
        responses={"201": ok(envelope(ref("APIKey")), "The key was created.")}),
}

paths["/v1/organizations/{organization_id}/api-keys/{key_id}"] = {
    "delete": op("Organizations", "Revoke an API key",
        "Revokes a key immediately. Revocation is permanent.",
        params=[ORG_PARAM, path_param("key_id", "API key identifier.")],
        responses={"204": {"description": "The key was revoked."}}),
}

# --- projects --------------------------------------------------------------
PROJ_PARAM = path_param("project_id", "Project identifier.")

paths["/v1/projects"] = {
    "post": op("Projects", "Create a project",
        "Creates a project and its public tracking id. The timezone is the one analytics are aggregated in; timestamps are always stored in UTC.",
        body=json_body({"type": "object", "required": ["organization_id", "name"], "properties": {
            "organization_id": {"type": "string", "format": "uuid"},
            "name": {"type": "string", "maxLength": 120},
            "slug": {"type": "string"},
            "timezone": {"type": "string", "default": "UTC", "example": "Africa/Lagos"},
            "tracking_mode": {"type": "string", "enum": ["anonymous", "cookie", "no_cookie"], "default": "anonymous"},
            "retention_days": {"type": "integer", "nullable": True,
                               "description": "Null retains data indefinitely."}}},
            {"organization_id": "0f3a...", "name": "My Portfolio", "timezone": "Africa/Lagos"}),
        responses={"201": ok(envelope(ref("Project")), "The project was created.")},
        extra_errors={"409": eref("Conflict")}),
    "get": op("Projects", "List projects",
        "Lists every project the caller can see, optionally filtered to one organization.",
        params=[{"name": "organization_id", "in": "query", "required": False,
                 "schema": {"type": "string", "format": "uuid"}}],
        responses={"200": ok(listing("Project"), "The projects.")}),
}

paths["/v1/projects/{project_id}"] = {
    "get": op("Projects", "Get a project", "Returns one project, including the ready-to-paste tracking snippet.",
        params=[PROJ_PARAM],
        responses={"200": ok(envelope(ref("Project")), "The project.")}),
    "patch": op("Projects", "Update a project",
        "Updates project settings. Only the supplied fields change. `clear_retention` removes the retention limit, which a null `retention_days` cannot express distinctly from an absent field.",
        params=[PROJ_PARAM],
        body=json_body({"type": "object", "properties": {
            "name": {"type": "string"},
            "timezone": {"type": "string"},
            "tracking_mode": {"type": "string", "enum": ["anonymous", "cookie", "no_cookie"]},
            "bot_filtering": {"type": "boolean"},
            "enforce_domains": {"type": "boolean",
                                "description": "Reject events whose hostname is not a registered domain."},
            "retention_days": {"type": "integer"},
            "clear_retention": {"type": "boolean"}}},
            {"timezone": "Europe/London", "enforce_domains": True}),
        responses={"200": ok(envelope(ref("Project")), "The project was updated.")}),
    "delete": op("Projects", "Delete a project",
        "Permanently deletes the project and every analytics record, import, export and migration belonging to it. This cannot be undone.",
        params=[PROJ_PARAM],
        responses={"204": {"description": "The project was deleted."}}),
}

paths["/v1/projects/{project_id}/tracking"] = {"get": op("Tracking", "Tracking status",
    "Reports whether AnalyticsPort has observed live traffic yet. This backs the \"waiting for traffic\" step of the migration wizard: `waiting` until the first event, `active` afterwards, and `stalled` when nothing has arrived for 48 hours.",
    params=[PROJ_PARAM],
    responses={"200": ok(envelope({"type": "object", "properties": {
        "status": {"type": "string", "enum": ["waiting", "active", "stalled"]},
        "first_event_at": {"type": "string", "format": "date-time", "nullable": True},
        "last_event_at": {"type": "string", "format": "date-time", "nullable": True},
        "snippet": ref("Snippet")}}),
        "The tracking status.",
        {"data": {"status": "active", "first_event_at": "2026-08-21T01:30:22Z"}})})}

paths["/v1/projects/{project_id}/domains"] = {
    "get": op("Projects", "List domains", "Lists the project's domains.",
        params=[PROJ_PARAM], responses={"200": ok(listing("Domain"), "The domains.")}),
    "post": op("Projects", "Add a domain",
        "Registers a domain. The value is normalised to a bare hostname: scheme, port, path and a leading `www.` are all discarded. A domain is verified automatically once a tracked event arrives from it.",
        params=[PROJ_PARAM],
        body=json_body({"type": "object", "required": ["domain"], "properties": {
            "domain": {"type": "string", "example": "iamthecode.xyz"}}}),
        responses={"201": ok(envelope(ref("Domain")), "The domain was added.")},
        extra_errors={"409": eref("Conflict")}),
}

paths["/v1/projects/{project_id}/domains/{domain_id}"] = {
    "delete": op("Projects", "Remove a domain", "Removes a domain from the project.",
        params=[PROJ_PARAM, path_param("domain_id", "Domain identifier.")],
        responses={"204": {"description": "The domain was removed."}}),
}

# --- provider connections --------------------------------------------------
paths["/v1/projects/{project_id}/providers"] = {"get": op("Providers", "List connections",
    "Lists the project's provider connections. Credentials are never returned, only the fact that a connection exists and whether it still works.",
    params=[PROJ_PARAM],
    responses={"200": ok(listing("ProviderConnection"), "The connections.")})}

paths["/v1/projects/{project_id}/providers/{provider}/connect"] = {"post": op("Providers", "Connect a provider",
    "Stores credentials for a provider after validating them against its API, so a bad token is rejected here rather than at the first import. Supply either `token` (a personal access token or API key) or an OAuth `code` and `state`. Tokens are encrypted with AES-256-GCM before they reach the database.",
    params=[PROJ_PARAM, PROVIDER_PARAM],
    body=json_body({"type": "object", "properties": {
        "token": {"type": "string", "description": "Personal access token or API key."},
        "code": {"type": "string", "description": "OAuth authorization code."},
        "state": {"type": "string", "description": "The state issued by the OAuth start endpoint."},
        "redirect_uri": {"type": "string", "format": "uri"},
        "metadata": {"type": "object", "additionalProperties": {"type": "string"},
                     "description": "Provider-specific values, for example Vercel's `team_id`."}}},
        {"token": "vercel_pat_...", "metadata": {"team_id": "team_1234567890"}}),
    responses={"201": ok(envelope(ref("ProviderConnection")), "The provider was connected.")},
    extra_errors={"502": eref("ProviderError")})}

paths["/v1/projects/{project_id}/providers/{provider}"] = {"delete": op("Providers", "Disconnect a provider",
    "Deletes the stored credentials. Imported analytics are kept: disconnecting a provider never deletes history that has already been made portable.",
    params=[PROJ_PARAM, PROVIDER_PARAM],
    responses={"204": {"description": "The provider was disconnected."}})}

paths["/v1/projects/{project_id}/providers/{provider}/projects"] = {"get": op("Providers", "Discover remote projects",
    "Lists the projects the stored credentials can see, so the user can choose which one to import from. A credential the provider now rejects marks the connection as expired so the dashboard can prompt for a reconnect.",
    params=[PROJ_PARAM, PROVIDER_PARAM],
    responses={"200": ok(listing("RemoteProject"), "The provider's projects.")},
    extra_errors={"409": eref("Conflict"),
                  "502": eref("ProviderError")})}

paths["/v1/projects/{project_id}/providers/{provider}/oauth/start"] = {"post": op("Providers", "Start an OAuth flow",
    "Issues a single-use state value and returns the provider's consent URL. The state is bound to the project and provider, expires in 10 minutes and is destroyed when read, which is what prevents a replayed callback from attaching someone else's account.",
    params=[PROJ_PARAM, PROVIDER_PARAM],
    responses={"200": ok(envelope({"type": "object", "properties": {
        "authorize_url": {"type": "string", "format": "uri"}}}), "The consent URL.")},
    extra_errors={"422": eref("ValidationFailed")})}

# --- imports ---------------------------------------------------------------
IMPORT_PARAM = path_param("import_id", "Import identifier.")

paths["/v1/projects/{project_id}/imports"] = {
    "get": op("Imports", "List imports", "Lists imports newest first.",
        params=[PROJ_PARAM] + PAGE_PARAMS,
        responses={"200": ok(listing("Import"), "The imports.")}),
    "post": op("Imports", "Start an import",
        "Queues a historical import and returns immediately; no provider call happens on the request path. "
        "The requested dimensions are validated against the provider's real capabilities, so an import can never silently return less than was asked for. "
        "Imports are idempotent: re-running one converges on the same numbers rather than duplicating them.",
        params=[PROJ_PARAM],
        body=json_body({"type": "object",
            "required": ["provider", "source_project_id", "date_from", "date_to"], "properties": {
            "provider": {"type": "string", "example": "vercel"},
            "source_project_id": {"type": "string", "description": "From the discovery endpoint."},
            "date_from": {"type": "string", "format": "date"},
            "date_to": {"type": "string", "format": "date"},
            "dimensions": {"type": "array", "items": {"type": "string"},
                           "description": "Defaults to every dimension the provider supports."}}},
            {"provider": "vercel", "source_project_id": "prj_1234567890",
             "date_from": "2025-01-01", "date_to": "2026-08-20",
             "dimensions": ["total", "path", "country"]}),
        responses={"202": ok(envelope(ref("Import")), "The import was queued.")},
        extra_errors={"409": eref("Conflict"),
                      "422": eref("ValidationFailed")}),
}

paths["/v1/projects/{project_id}/imports/csv"] = {"post": op("Imports", "Import a CSV file",
    "Uploads a CSV of historical analytics as `multipart/form-data` with a `file` field. "
    "The file is validated synchronously and the report is returned with the response, so a broken file is rejected immediately with the exact lines at fault. "
    "A `date` column and at least one of `page_views`, `unique_visitors` or `sessions` are required; at most one dimension column (`path`, `country`, `referrer`, `device`, `browser`, `os`) may be present, because a row naming two dimensions could not be attributed to either without double counting.",
    params=[PROJ_PARAM],
    body={"required": True, "content": {"multipart/form-data": {"schema": {
        "type": "object", "required": ["file"], "properties": {
            "file": {"type": "string", "format": "binary",
                     "description": "CSV file, at most 16 MB and 500,000 rows."}}}}}},
    responses={"202": ok(envelope(ref("Import")), "The file was accepted and the import was queued.")},
    extra_errors={"413": eref("PayloadTooLarge"),
                  "422": eref("ValidationFailed")})}

paths["/v1/projects/{project_id}/imports/{import_id}"] = {"get": op("Imports", "Get an import",
    "Returns one import with its progress and, once finished, its reconciliation.",
    params=[PROJ_PARAM, IMPORT_PARAM],
    responses={"200": ok(envelope(ref("Import")), "The import.")})}

paths["/v1/projects/{project_id}/imports/{import_id}/cancel"] = {"post": op("Imports", "Cancel an import",
    "Requests cancellation. A pending import is cancelled immediately; a running import stops after the slice it is currently writing, so the data already imported stays internally consistent.",
    params=[PROJ_PARAM, IMPORT_PARAM],
    responses={"200": ok(envelope(ref("Import")), "Cancellation was requested.")},
    extra_errors={"409": eref("Conflict")})}

paths["/v1/projects/{project_id}/imports/{import_id}/reconcile"] = {"post": op("Imports", "Reconcile an import again",
    "Queues a fresh reconciliation for a finished import. It is a distinct action because the aggregates an import is compared against can change afterwards, for example once a retention sweep has removed days the import covered.",
    params=[PROJ_PARAM, IMPORT_PARAM],
    responses={"202": ok(envelope(ref("Import")), "Reconciliation was queued.")},
    extra_errors={"409": eref("Conflict")})}

paths["/v1/projects/{project_id}/imports/{import_id}/events"] = {"get": op("Imports", "Stream import progress",
    "Server-sent event stream of import progress. Emits `progress` frames when something changes, `done` when the import reaches a terminal state, `error` on failure and `timeout` after 30 minutes, at which point the client should reconnect. Comment lines keep the connection alive through proxies.",
    params=[PROJ_PARAM, IMPORT_PARAM],
    responses={"200": {"description": "An SSE stream.",
                       "content": {"text/event-stream": {"schema": {"type": "string"},
                       "example": "event: progress\\ndata: {\"status\":\"running\",\"progress\":{\"percent\":67}}\\n\\n"}}}})}

# --- analytics -------------------------------------------------------------
paths["/v1/projects/{project_id}/analytics/overview"] = {"get": op("Analytics", "Overview",
    "Totals for a period, split by where the numbers came from. "
    "Page views and sessions are additive across days. Unique visitors are not: tracked uniques are counted exactly from the raw events, while imported uniques can only be summed from the source's daily figures and are therefore labelled `estimated` for multi-day ranges. Every number carries its quality so an estimate is never presented as exact.",
    params=[PROJ_PARAM] + RANGE_PARAMS,
    responses={"200": ok(envelope({"type": "object", "properties": {
        "project_id": {"type": "string"},
        "period": ref("Period"),
        "metrics": ref("OriginMetrics"),
        "sources": {"type": "object", "additionalProperties": ref("OriginMetrics")}}}),
        "The overview.",
        {"data": {"project_id": "0f3a...",
                  "period": {"from": "2026-01-01", "to": "2026-08-21", "timezone": "Africa/Lagos"},
                  "metrics": {"page_views": {"value": 1384492, "quality": "exact"},
                              "unique_visitors": {"value": 284921, "quality": "estimated"},
                              "sessions": {"value": 391420, "quality": "partial"}},
                  "sources": {"imported": {"page_views": {"value": 1284392, "quality": "exact"}},
                              "tracked": {"page_views": {"value": 100100, "quality": "exact"}}}}})})}

paths["/v1/projects/{project_id}/analytics/timeseries"] = {"get": op("Analytics", "Timeseries",
    "The migration timeline. Imported and tracked values stay separate in every bucket so the chart can show where history ends and live tracking begins, and `migration_at` carries the confirmed boundary.",
    params=[PROJ_PARAM] + RANGE_PARAMS + [
        {"name": "granularity", "in": "query", "required": False,
         "schema": {"type": "string", "enum": ["day", "week", "month"], "default": "day"}}],
    responses={"200": ok(envelope({"type": "object", "properties": {
        "project_id": {"type": "string"},
        "period": ref("Period"),
        "granularity": {"type": "string"},
        "migration_at": {"type": "string", "format": "date-time", "nullable": True},
        "points": {"type": "array", "items": ref("TimeseriesPoint")}}}), "The series.")})}

BREAKDOWNS = [
    ("pages", "Top pages", "path"),
    ("countries", "Top countries", "country"),
    ("referrers", "Top referrers", "referrer"),
    ("devices", "Devices", "device"),
    ("browsers", "Browsers", "browser"),
    ("os", "Operating systems", "os"),
]
for segment, summary, dim in BREAKDOWNS:
    paths[f"/v1/projects/{{project_id}}/analytics/{segment}"] = {"get": op("Analytics", summary,
        f"Breaks the period down by {dim}, ordered by page views. "
        "An empty `value` means the source could not attribute the traffic, and is kept rather than dropped so the breakdown still reconciles against the totals. "
        "`truncated` reports that more distinct values exist than were returned.",
        params=[PROJ_PARAM] + BREAKDOWN_PARAMS,
        responses={"200": ok(envelope({"type": "object", "properties": {
            "project_id": {"type": "string"},
            "period": ref("Period"),
            "dimension": {"type": "string"},
            "rows": {"type": "array", "items": ref("BreakdownRow")},
            "truncated": {"type": "boolean"}}}), "The breakdown.")})}

# --- exports ---------------------------------------------------------------
EXPORT_PARAM = path_param("export_id", "Export identifier.")

paths["/v1/projects/{project_id}/exports"] = {
    "get": op("Exports", "List exports", "Lists exports newest first.",
        params=[PROJ_PARAM] + PAGE_PARAMS,
        responses={"200": ok(listing("Export"), "The exports.")}),
    "post": op("Exports", "Create an export",
        "Queues an export and returns immediately. Generation runs in a worker because a wide range can produce megabytes of output. Poll the export until its status is `completed`, then download it. Files expire after seven days.",
        params=[PROJ_PARAM],
        body=json_body({"type": "object", "properties": {
            "format": {"type": "string", "enum": ["csv", "json"], "default": "csv"},
            "dataset": {"type": "string",
                        "enum": ["daily", "paths", "countries", "referrers", "devices", "browsers", "os", "events"],
                        "default": "daily"},
            "date_from": {"type": "string", "format": "date"},
            "date_to": {"type": "string", "format": "date"},
            "metrics": {"type": "array", "items": {"type": "string",
                        "enum": ["page_views", "unique_visitors", "sessions"]}}}},
            {"format": "csv", "date_from": "2025-01-01", "date_to": "2026-08-21",
             "metrics": ["page_views", "unique_visitors", "sessions"]}),
        responses={"202": ok(envelope(ref("Export")), "The export was queued.")}),
}

paths["/v1/projects/{project_id}/exports/{export_id}"] = {"get": op("Exports", "Get an export",
    "Returns one export and its status.",
    params=[PROJ_PARAM, EXPORT_PARAM],
    responses={"200": ok(envelope(ref("Export")), "The export.")})}

paths["/v1/projects/{project_id}/exports/{export_id}/download"] = {"get": op("Exports", "Download an export",
    "Downloads a completed export. When object storage is configured the response is a 302 to a short-lived signed URL so the bytes never pass through the API; otherwise the file is streamed directly.",
    params=[PROJ_PARAM, EXPORT_PARAM],
    responses={
        "200": {"description": "The export file.",
                "content": {"text/csv": {"schema": {"type": "string", "format": "binary"}},
                            "application/json": {"schema": {"type": "string", "format": "binary"}}}},
        "302": {"description": "A redirect to a signed download URL."}},
    extra_errors={"409": eref("Conflict")})}

# --- migrations ------------------------------------------------------------
MIG_PARAM = path_param("migration_id", "Migration identifier.")

paths["/v1/projects/{project_id}/migrations"] = {
    "get": op("Migrations", "List migrations", "Lists migrations newest first.",
        params=[PROJ_PARAM] + PAGE_PARAMS,
        responses={"200": ok(listing("Migration"), "The migrations.")}),
    "post": op("Migrations", "Start a migration",
        "Creates the record that ties the old provider, the imported history, the new provider and live tracking together. "
        "The source must be something history can actually be read from and the destination something a site can be deployed to; both are checked against the capability matrix rather than a hardcoded list. A project runs at most one migration at a time.",
        params=[PROJ_PARAM],
        body=json_body({"type": "object", "required": ["source_provider", "destination_provider"], "properties": {
            "source_provider": {"type": "string", "example": "vercel"},
            "destination_provider": {"type": "string", "example": "brimble"},
            "migration_at": {"type": "string", "format": "date-time",
                             "description": "The cutover instant. Can be confirmed later."},
            "notes": {"type": "string"}}},
            {"source_provider": "vercel", "destination_provider": "brimble",
             "migration_at": "2026-08-21T00:00:00Z"}),
        responses={"201": ok(envelope(ref("Migration")), "The migration was created.")},
        extra_errors={"409": eref("Conflict"),
                      "422": eref("ValidationFailed")}),
}

paths["/v1/projects/{project_id}/migrations/current"] = {"get": op("Migrations", "Current migration",
    "Returns the in-flight migration, or the most recent one when none is active. `data` is null when the project has never migrated.",
    params=[PROJ_PARAM],
    responses={"200": ok(envelope(ref("Migration")), "The current migration, or null.")})}

paths["/v1/projects/{project_id}/migrations/{migration_id}"] = {
    "get": op("Migrations", "Get a migration", "Returns one migration.",
        params=[PROJ_PARAM, MIG_PARAM],
        responses={"200": ok(envelope(ref("Migration")), "The migration.")}),
    "patch": op("Migrations", "Advance a migration",
        "Advances the wizard. Transitions are validated, so the recorded status always reflects a state the migration actually reached. "
        "A migration cannot be marked `completed` until a tracked event has been received and the migration timestamp has been confirmed: recording a completion that never happened is the one thing a migration tool must not do.",
        params=[PROJ_PARAM, MIG_PARAM],
        body=json_body({"type": "object", "properties": {
            "status": {"type": "string", "enum": ["planning", "importing", "tracking", "completed", "failed"]},
            "migration_at": {"type": "string", "format": "date-time"},
            "destination_provider": {"type": "string"},
            "import_id": {"type": "string", "format": "uuid"},
            "notes": {"type": "string"}}},
            {"status": "completed", "migration_at": "2026-08-21T00:00:00Z"}),
        responses={"200": ok(envelope(ref("Migration")), "The migration was updated.")},
        extra_errors={"409": eref("Conflict")}),
}

paths["/v1/projects/{project_id}/migrations/{migration_id}/verify-tracking"] = {"post": op("Migrations", "Verify tracking",
    "Checks whether live traffic has arrived and, if it has, records the verification and moves the migration to `tracking`. "
    "The migration timestamp is deliberately not set from the first event: the user confirms it, because the first event can arrive long before or after the real cutover.",
    params=[PROJ_PARAM, MIG_PARAM],
    responses={"200": ok(envelope(ref("Migration")), "The migration, with the tracking status in `meta`.")})}

paths["/v1/projects/{project_id}/migrations/{migration_id}/report"] = {"get": op("Migrations", "Migration report",
    "Summarises whether analytics continuity was actually achieved. It is deliberately blunt: it reports the gap between the end of imported history and the first tracked event, and warns when the old provider is probably still counting the same traffic in parallel.",
    params=[PROJ_PARAM, MIG_PARAM],
    responses={"200": ok(envelope(ref("MigrationReport")), "The report.")})}

document = {
    "openapi": "3.0.3",
    "info": {
        "title": "AnalyticsPort API",
        "version": "1.0.0",
        "description": (
            "AnalyticsPort is an analytics portability layer: hosting providers are data sources, "
            "and AnalyticsPort is the system of record.\n\n"
            "## Responses\n\n"
            "Successful responses are `{\"data\": ..., \"meta\": ...}`. Errors are "
            "`{\"error\": {\"code\": ..., \"message\": ..., \"details\": ...}}` where `code` is a stable, "
            "machine-readable identifier that will not be renamed once released.\n\n"
            "## Authentication\n\n"
            "The dashboard API accepts an HttpOnly session cookie, the same JWT as `Authorization: Bearer`, "
            "or `Authorization: ApiKey <prefix>.<secret>` for automation. The collection endpoint is public and "
            "authenticated only by the project's tracking id, which is not a secret; nothing a browser sends is "
            "trusted as security data.\n\n"
            "## Pagination\n\n"
            "List endpoints use opaque cursors. Pass `meta.pagination.next_cursor` back as `cursor` to continue. "
            "Offset pagination is not offered for analytics data.\n\n"
            "## Data quality\n\n"
            "Every metric carries a `quality`: `exact`, `estimated` (daily distinct counts were summed), "
            "`partial` (the source truncated its result) or `unsupported` (no source could provide it). "
            "An estimate is never presented as exact, and a provider that cannot report a metric says so rather "
            "than returning a zero."
        ),
        "license": {"name": "MIT"},
    },
    "servers": [
        {"url": "http://localhost:8080", "description": "Local development"},
        {"url": "https://api.analyticsport.dev", "description": "Production"},
    ],
    "tags": [
        {"name": "Authentication", "description": "Registration, login and the current session."},
        {"name": "Organizations", "description": "Tenancy, members, API keys, audit and usage."},
        {"name": "Projects", "description": "Projects, domains and tracking configuration."},
        {"name": "Providers", "description": "Provider capabilities and account connections."},
        {"name": "Imports", "description": "Historical import from a provider or from CSV."},
        {"name": "Analytics", "description": "The provider-independent dashboard API."},
        {"name": "Tracking", "description": "The tracker script and the public collection endpoint."},
        {"name": "Exports", "description": "Asynchronous CSV and JSON export."},
        {"name": "Migrations", "description": "The migration workflow and its boundary."},
        {"name": "Operations", "description": "Health, readiness, metrics and documentation."},
    ],
    "components": {
        "securitySchemes": {
            "sessionCookie": {"type": "apiKey", "in": "cookie", "name": "ap_session",
                              "description": "HttpOnly session cookie set by register and login."},
            "bearerToken": {"type": "http", "scheme": "bearer", "bearerFormat": "JWT",
                            "description": "The same session token as the cookie."},
            "apiKey": {"type": "apiKey", "in": "header", "name": "Authorization",
                       "description": "`ApiKey <prefix>.<secret>` for programmatic access."},
        },
        "schemas": schemas,
        "responses": {name: err(desc) for name, desc in SHARED_ERRORS.items()},
    },
    "security": SEC_SESSION,
    "paths": paths,
}

out = pathlib.Path(__file__).resolve().parent.parent / "docs" / "openapi.json"
out.write_text(json.dumps(document, indent=2, sort_keys=False) + "\n")
print(f"wrote {out} ({out.stat().st_size} bytes, {len(paths)} paths)")
