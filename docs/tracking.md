# Tracking

The tracker is what makes analytics survive a change of host. It reports
directly to AnalyticsPort, so the collection endpoint does not care whether the
page came from Vercel, Netlify, Brimble, Pxxl, Cloudflare Pages, AWS, Render,
Railway, Fly.io, Kubernetes or a machine under a desk.

```html
<script defer
        src="https://cdn.analyticsport.dev/analyticsport.js"
        data-project="prj_..."
        data-api="https://api.analyticsport.dev/v1/collect"></script>
```

Every project carries a ready-to-paste snippet, on the project resource and at
`GET /v1/projects/{id}/tracking`.

About 2.6 KB gzipped, no dependencies, `defer`, and it never blocks rendering.

---

## Script attributes

| Attribute | Default | Purpose |
|---|---|---|
| `data-project` | required | The project's public tracking id |
| `data-api` | derived from `src` | Collection endpoint |
| `data-mode` | `anonymous` | `cookie` persists a first-party visitor id |
| `data-respect-dnt` | `false` | Skip collection when the browser sends DNT |
| `data-auto` | `true` | Send the initial page view automatically |
| `data-spa` | `true` | Track History API navigation |
| `data-exclude` | | Comma-separated path patterns to skip, `*` allowed |

Localhost and `file:` pages are never tracked, so development traffic cannot
pollute production analytics.

## Custom events

```js
analyticsport.track('signup', { plan: 'pro' });
```

Metadata values must be strings, numbers or booleans: at most 20 entries, keys
up to 60 characters, values up to 500. Nested objects are rejected, which keeps
the event payload bounded and the column type predictable.

---

## Privacy

The default mode stores **nothing on the client** — no cookie, no localStorage,
no fingerprinting.

The visitor identifier is derived server-side:

```
visitor_id = sha256(project_salt, project_id, local_date, ip, user_agent)[:32]
```

Because the local date is an input, the identifier **rotates every day**. A
visitor cannot be followed across days, which is the property that makes the
default privacy-friendly rather than merely privacy-flavoured.

The IP address is used for that hash and for coarse geography, then discarded.
It is never stored.

### Modes

| Mode | Client storage | Cross-day identity |
|---|---|---|
| `anonymous` (default) | none | no |
| `no_cookie` | none | no |
| `cookie` | first-party random id in localStorage | yes |

In `cookie` mode the tracker generates a random identifier and the server
accepts it. In the other modes anything the browser sends is ignored, so a
caller cannot pin an identifier of its choosing onto a visitor.

Set the mode with `PATCH /v1/projects/{id}` (`tracking_mode`).

### Sessions

A session continues while the visitor keeps being active, and ends after 30
minutes of inactivity. The mapping lives in Redis with a sliding expiry.

If Redis is unavailable the session id is derived from the visitor and a
30-minute time bucket instead. Boundaries then land on fixed clock intervals
rather than on real inactivity, so counts drift slightly. That degradation is
deliberate: losing the traffic entirely would be worse, and the fallback is
logged.

---

## Geography

There is no bundled GeoIP database, so AnalyticsPort does not guess a location
from an IP address.

Country, region and city come only from a CDN edge header — `CF-IPCountry`,
`X-Vercel-IP-Country` and their region and city equivalents — and only when the
request arrived from a network listed in `TRUSTED_PROXY_CIDRS`. Without that
configuration no forwarded header is believed, because otherwise any client
could set its own country.

Events with no country are stored with an empty value and appear in breakdowns
as an unattributed row. They are kept rather than dropped so the breakdown still
reconciles against the totals.

---

## Abuse protection

The collection endpoint is on the public internet, so it assumes hostility.

| Control | Behaviour |
|---|---|
| Rate limiting | Per project **and** per client address, so one abusive source cannot exhaust a project's quota for everyone else |
| Payload size | 64 KB per request; 20 events per batch |
| Field limits | Path and URL 2 KB, identifiers 128 bytes, metadata bounded |
| Schema validation | Unknown event types, relative URLs and non-HTTP schemes rejected |
| Bot filtering | User-agent match against known crawlers, tools and headless browsers; configurable per project |
| Domain allow-list | Optional; when `enforce_domains` is on, events from unregistered hostnames are rejected |
| Deduplication | Unique on `(project_id, dedupe_key)` |
| Clock skew | Timestamps more than 24 hours from server time are replaced with the time of receipt |

Nothing from the browser is trusted as security data. The project id, hostname,
referrer and country are all treated as claims, not facts.

Invalid events inside a batch are reported individually:

```json
{
  "accepted": 1,
  "duplicates": 0,
  "rejected": [
    { "index": 1, "code": "invalid_event", "reason": "Either a url or a path is required." },
    { "index": 2, "code": "invalid_event", "reason": "A custom event requires a name." }
  ]
}
```

One malformed event never discards the good ones alongside it. A fully
successful collection returns `202` with no body at all, because `sendBeacon`
ignores it anyway.

### Why domain enforcement is off by default

Most users add the tracker before registering the domain. Rejecting that traffic
would lose real analytics to a configuration step. Enforcement is therefore
opt-in, and a domain verifies itself automatically the first time an event
arrives from it.

---

## Verifying the installation

```
GET /v1/projects/{id}/tracking
```

```json
{
  "status": "active",
  "first_event_at": "2026-08-21T01:30:22Z",
  "last_event_at": "2026-08-21T09:14:03Z",
  "snippet": { "html": "<script defer ...></script>" }
}
```

- `waiting` — no event has ever arrived.
- `active` — traffic is being received.
- `stalled` — nothing for 48 hours. Generous, because low-traffic sites are
  common.

The migration wizard polls this for its "waiting for traffic" step.

**The first event does not set the migration boundary.** It can arrive long
before or after the real cutover — during a staging deploy, or days later on a
quiet site. The user confirms `migration_at` explicitly, and the migration
cannot be completed until they do.

---

## Fallback pixel

For contexts that cannot run JavaScript:

```
GET /v1/collect?e=<base64url-encoded JSON event>
```

Returns a 1×1 transparent GIF. Errors other than rate limiting still return the
pixel, so a rejected event never breaks a page.

---

## Serving the script

The API serves it at `/analyticsport.js` and `/v1/script.js`, with
`Cache-Control: public, max-age=3600, stale-while-revalidate=86400` and an ETag,
so repeat visitors revalidate with a 304.

For production, put a CDN in front and point `CDN_BASE_URL` at it. The file is
static and embedded in the binary, so it can also be copied out and uploaded
anywhere.
