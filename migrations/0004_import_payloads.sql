CREATE TABLE import_payloads (
    import_id    UUID PRIMARY KEY REFERENCES analytics_imports (id) ON DELETE CASCADE,
    content_type TEXT NOT NULL,
    filename     TEXT NOT NULL DEFAULT '',
    content      BYTEA NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE export_files (
    export_id    UUID PRIMARY KEY REFERENCES analytics_exports (id) ON DELETE CASCADE,
    content_type TEXT NOT NULL,
    filename     TEXT NOT NULL,
    content      BYTEA NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
