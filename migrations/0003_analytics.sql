CREATE TABLE analytics_events (
    id                UUID PRIMARY KEY,
    project_id        UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    occurred_at       TIMESTAMPTZ NOT NULL,
    local_date        DATE NOT NULL,
    event_type        TEXT NOT NULL CHECK (event_type IN ('page_view', 'custom')),
    event_name        TEXT NOT NULL DEFAULT '',
    path              TEXT NOT NULL DEFAULT '',
    url               TEXT NOT NULL DEFAULT '',
    referrer          TEXT NOT NULL DEFAULT '',
    referrer_host     TEXT NOT NULL DEFAULT '',
    hostname          TEXT NOT NULL DEFAULT '',
    country           TEXT NOT NULL DEFAULT '',
    region            TEXT NOT NULL DEFAULT '',
    city              TEXT NOT NULL DEFAULT '',
    device_type       TEXT NOT NULL DEFAULT '',
    browser           TEXT NOT NULL DEFAULT '',
    browser_version   TEXT NOT NULL DEFAULT '',
    os                TEXT NOT NULL DEFAULT '',
    screen_width      INTEGER,
    screen_height     INTEGER,
    language          TEXT NOT NULL DEFAULT '',
    client_timezone   TEXT NOT NULL DEFAULT '',
    session_id        TEXT NOT NULL,
    visitor_id        TEXT NOT NULL,
    utm_source        TEXT NOT NULL DEFAULT '',
    utm_medium        TEXT NOT NULL DEFAULT '',
    utm_campaign      TEXT NOT NULL DEFAULT '',
    data_origin       TEXT NOT NULL CHECK (data_origin IN ('tracked', 'imported')),
    source_provider   TEXT NOT NULL,
    source_project_id TEXT NOT NULL DEFAULT '',
    source_record_id  TEXT NOT NULL DEFAULT '',
    import_id         UUID REFERENCES analytics_imports (id) ON DELETE SET NULL,
    dedupe_key        TEXT NOT NULL,
    metadata          JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, dedupe_key)
);

CREATE INDEX analytics_events_project_time_idx ON analytics_events (project_id, occurred_at DESC);
CREATE INDEX analytics_events_project_date_idx ON analytics_events (project_id, local_date);
CREATE INDEX analytics_events_visitor_idx ON analytics_events (project_id, visitor_id, occurred_at DESC);

CREATE TABLE analytics_daily (
    id              BIGSERIAL PRIMARY KEY,
    project_id      UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    date            DATE NOT NULL,
    data_origin     TEXT NOT NULL CHECK (data_origin IN ('tracked', 'imported')),
    page_views      BIGINT NOT NULL DEFAULT 0,
    unique_visitors BIGINT NOT NULL DEFAULT 0,
    sessions        BIGINT NOT NULL DEFAULT 0,
    quality         TEXT NOT NULL DEFAULT 'exact'
        CHECK (quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    sessions_quality TEXT NOT NULL DEFAULT 'exact'
        CHECK (sessions_quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, date, data_origin)
);

CREATE INDEX analytics_daily_project_date_idx ON analytics_daily (project_id, date);

CREATE TABLE analytics_daily_paths (
    id              BIGSERIAL PRIMARY KEY,
    project_id      UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    date            DATE NOT NULL,
    data_origin     TEXT NOT NULL CHECK (data_origin IN ('tracked', 'imported')),
    path            TEXT NOT NULL,
    page_views      BIGINT NOT NULL DEFAULT 0,
    unique_visitors BIGINT NOT NULL DEFAULT 0,
    quality         TEXT NOT NULL DEFAULT 'exact'
        CHECK (quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, date, data_origin, path)
);

CREATE INDEX analytics_daily_paths_lookup_idx ON analytics_daily_paths (project_id, date, page_views DESC);

CREATE TABLE analytics_daily_countries (
    id              BIGSERIAL PRIMARY KEY,
    project_id      UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    date            DATE NOT NULL,
    data_origin     TEXT NOT NULL CHECK (data_origin IN ('tracked', 'imported')),
    country         TEXT NOT NULL,
    page_views      BIGINT NOT NULL DEFAULT 0,
    unique_visitors BIGINT NOT NULL DEFAULT 0,
    quality         TEXT NOT NULL DEFAULT 'exact'
        CHECK (quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, date, data_origin, country)
);

CREATE INDEX analytics_daily_countries_lookup_idx ON analytics_daily_countries (project_id, date, page_views DESC);

CREATE TABLE analytics_daily_referrers (
    id              BIGSERIAL PRIMARY KEY,
    project_id      UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    date            DATE NOT NULL,
    data_origin     TEXT NOT NULL CHECK (data_origin IN ('tracked', 'imported')),
    referrer        TEXT NOT NULL,
    page_views      BIGINT NOT NULL DEFAULT 0,
    unique_visitors BIGINT NOT NULL DEFAULT 0,
    quality         TEXT NOT NULL DEFAULT 'exact'
        CHECK (quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, date, data_origin, referrer)
);

CREATE INDEX analytics_daily_referrers_lookup_idx ON analytics_daily_referrers (project_id, date, page_views DESC);

CREATE TABLE analytics_daily_devices (
    id              BIGSERIAL PRIMARY KEY,
    project_id      UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    date            DATE NOT NULL,
    data_origin     TEXT NOT NULL CHECK (data_origin IN ('tracked', 'imported')),
    device          TEXT NOT NULL,
    page_views      BIGINT NOT NULL DEFAULT 0,
    unique_visitors BIGINT NOT NULL DEFAULT 0,
    quality         TEXT NOT NULL DEFAULT 'exact'
        CHECK (quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, date, data_origin, device)
);

CREATE INDEX analytics_daily_devices_lookup_idx ON analytics_daily_devices (project_id, date, page_views DESC);

CREATE TABLE analytics_daily_browsers (
    id              BIGSERIAL PRIMARY KEY,
    project_id      UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    date            DATE NOT NULL,
    data_origin     TEXT NOT NULL CHECK (data_origin IN ('tracked', 'imported')),
    browser         TEXT NOT NULL,
    page_views      BIGINT NOT NULL DEFAULT 0,
    unique_visitors BIGINT NOT NULL DEFAULT 0,
    quality         TEXT NOT NULL DEFAULT 'exact'
        CHECK (quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, date, data_origin, browser)
);

CREATE INDEX analytics_daily_browsers_lookup_idx ON analytics_daily_browsers (project_id, date, page_views DESC);

CREATE TABLE analytics_daily_os (
    id              BIGSERIAL PRIMARY KEY,
    project_id      UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    date            DATE NOT NULL,
    data_origin     TEXT NOT NULL CHECK (data_origin IN ('tracked', 'imported')),
    os              TEXT NOT NULL,
    page_views      BIGINT NOT NULL DEFAULT 0,
    unique_visitors BIGINT NOT NULL DEFAULT 0,
    quality         TEXT NOT NULL DEFAULT 'exact'
        CHECK (quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, date, data_origin, os)
);

CREATE INDEX analytics_daily_os_lookup_idx ON analytics_daily_os (project_id, date, page_views DESC);
