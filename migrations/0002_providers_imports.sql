CREATE TABLE provider_connections (
    id                      UUID PRIMARY KEY,
    project_id              UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    provider                TEXT NOT NULL,
    account_identifier      TEXT NOT NULL DEFAULT '',
    access_token_encrypted  TEXT NOT NULL DEFAULT '',
    refresh_token_encrypted TEXT NOT NULL DEFAULT '',
    token_expires_at        TIMESTAMPTZ,
    metadata                JSONB NOT NULL DEFAULT '{}'::jsonb,
    status                  TEXT NOT NULL DEFAULT 'connected'
        CHECK (status IN ('connected', 'expired', 'revoked', 'error')),
    last_error              TEXT NOT NULL DEFAULT '',
    last_verified_at        TIMESTAMPTZ,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, provider)
);

CREATE TABLE analytics_imports (
    id                     UUID PRIMARY KEY,
    project_id             UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    provider_connection_id UUID REFERENCES provider_connections (id) ON DELETE SET NULL,
    provider               TEXT NOT NULL,
    source_project_id      TEXT NOT NULL DEFAULT '',
    source_project_name    TEXT NOT NULL DEFAULT '',
    kind                   TEXT NOT NULL CHECK (kind IN ('provider', 'csv')),
    status                 TEXT NOT NULL
        CHECK (status IN ('pending', 'running', 'completed', 'completed_with_errors', 'failed', 'cancelled')),
    cancel_requested       BOOLEAN NOT NULL DEFAULT FALSE,
    date_from              DATE,
    date_to                DATE,
    dimensions             TEXT[] NOT NULL DEFAULT '{}',
    stage                  TEXT NOT NULL DEFAULT 'queued',
    attempt                INTEGER NOT NULL DEFAULT 0,
    records_discovered     BIGINT NOT NULL DEFAULT 0,
    records_imported       BIGINT NOT NULL DEFAULT 0,
    records_skipped        BIGINT NOT NULL DEFAULT 0,
    records_failed         BIGINT NOT NULL DEFAULT 0,
    checkpoint             TEXT NOT NULL DEFAULT '',
    reconciliation         JSONB,
    warnings               JSONB NOT NULL DEFAULT '[]'::jsonb,
    error_code             TEXT NOT NULL DEFAULT '',
    error_message          TEXT NOT NULL DEFAULT '',
    raw_object_key         TEXT NOT NULL DEFAULT '',
    started_at             TIMESTAMPTZ,
    completed_at           TIMESTAMPTZ,
    created_by             UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX analytics_imports_project_created_idx ON analytics_imports (project_id, created_at DESC, id DESC);
CREATE INDEX analytics_imports_active_idx ON analytics_imports (project_id, provider)
    WHERE status IN ('pending', 'running');

CREATE TABLE imported_facts (
    id                 BIGSERIAL PRIMARY KEY,
    project_id         UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    import_id          UUID REFERENCES analytics_imports (id) ON DELETE SET NULL,
    provider           TEXT NOT NULL,
    source_project_id  TEXT NOT NULL DEFAULT '',
    source_record_id   TEXT NOT NULL DEFAULT '',
    fact_date          DATE NOT NULL,
    dimension          TEXT NOT NULL,
    dimension_value    TEXT NOT NULL DEFAULT '',
    page_views         BIGINT NOT NULL DEFAULT 0 CHECK (page_views >= 0),
    unique_visitors    BIGINT NOT NULL DEFAULT 0 CHECK (unique_visitors >= 0),
    sessions           BIGINT NOT NULL DEFAULT 0 CHECK (sessions >= 0),
    sessions_supported BOOLEAN NOT NULL DEFAULT FALSE,
    quality            TEXT NOT NULL DEFAULT 'exact'
        CHECK (quality IN ('exact', 'estimated', 'partial', 'unsupported')),
    dedupe_key         TEXT NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, dedupe_key)
);

CREATE INDEX imported_facts_project_date_idx ON imported_facts (project_id, dimension, fact_date);
CREATE INDEX imported_facts_import_idx ON imported_facts (import_id);

CREATE TABLE migrations (
    id                        UUID PRIMARY KEY,
    project_id                UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    source_provider           TEXT NOT NULL,
    destination_provider      TEXT NOT NULL,
    source_connection_id      UUID REFERENCES provider_connections (id) ON DELETE SET NULL,
    destination_connection_id UUID REFERENCES provider_connections (id) ON DELETE SET NULL,
    migration_at              TIMESTAMPTZ,
    status                    TEXT NOT NULL
        CHECK (status IN ('planning', 'importing', 'tracking', 'completed', 'failed')),
    import_id                 UUID REFERENCES analytics_imports (id) ON DELETE SET NULL,
    tracking_verified_at      TIMESTAMPTZ,
    notes                     TEXT NOT NULL DEFAULT '',
    created_by                UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at                TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at                TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX migrations_project_idx ON migrations (project_id, created_at DESC, id DESC);
CREATE UNIQUE INDEX migrations_one_active_per_project_idx ON migrations (project_id)
    WHERE status IN ('planning', 'importing', 'tracking');

CREATE TABLE analytics_exports (
    id             UUID PRIMARY KEY,
    project_id     UUID NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    format         TEXT NOT NULL CHECK (format IN ('csv', 'json')),
    dataset        TEXT NOT NULL
        CHECK (dataset IN ('daily', 'paths', 'countries', 'referrers', 'devices', 'browsers', 'os', 'events')),
    date_from      DATE NOT NULL,
    date_to        DATE NOT NULL,
    metrics        TEXT[] NOT NULL DEFAULT '{}',
    status         TEXT NOT NULL CHECK (status IN ('pending', 'running', 'completed', 'failed')),
    row_count      BIGINT NOT NULL DEFAULT 0,
    byte_size      BIGINT NOT NULL DEFAULT 0,
    object_key     TEXT NOT NULL DEFAULT '',
    error_code     TEXT NOT NULL DEFAULT '',
    error_message  TEXT NOT NULL DEFAULT '',
    expires_at     TIMESTAMPTZ,
    completed_at   TIMESTAMPTZ,
    created_by     UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX analytics_exports_project_created_idx ON analytics_exports (project_id, created_at DESC, id DESC);
