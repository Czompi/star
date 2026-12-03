-- +goose Up
CREATE TABLE backup_settings (
    id INTEGER PRIMARY KEY,
    provider VARCHAR(16) NOT NULL DEFAULT 'disabled',
    s3_endpoint VARCHAR(2048) NOT NULL DEFAULT '',
    s3_region VARCHAR(64) NOT NULL DEFAULT '',
    s3_bucket VARCHAR(255) NOT NULL DEFAULT '',
    s3_prefix VARCHAR(512) NOT NULL DEFAULT '',
    s3_access_key VARCHAR(255) NOT NULL DEFAULT '',
    s3_secret_key TEXT NOT NULL DEFAULT '',
    s3_path_style BOOLEAN NOT NULL DEFAULT FALSE,
    schedule_hours INTEGER NOT NULL DEFAULT 24,
    retention_count INTEGER NOT NULL DEFAULT 14,
    retention_days INTEGER NOT NULL DEFAULT 0,
    recipient TEXT NOT NULL DEFAULT '',
    recovery_key TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL,
    mac TEXT
);

CREATE TABLE backup_jobs (
    id VARCHAR(64) PRIMARY KEY,
    kind VARCHAR(16) NOT NULL,
    trigger VARCHAR(16) NOT NULL,
    status VARCHAR(16) NOT NULL,
    provider VARCHAR(16) NOT NULL,
    object_key TEXT,
    size_bytes BIGINT NOT NULL DEFAULT 0,
    data_bytes BIGINT NOT NULL DEFAULT 0,
    row_count BIGINT NOT NULL DEFAULT 0,
    schema_version BIGINT NOT NULL DEFAULT 0,
    key_id VARCHAR(16) NOT NULL DEFAULT '',
    recipient TEXT NOT NULL DEFAULT '',
    star_version VARCHAR(64) NOT NULL DEFAULT '',
    source_id VARCHAR(64),
    created_by VARCHAR(64),
    error TEXT,
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ
);

CREATE INDEX backup_jobs_started ON backup_jobs (started_at DESC, id DESC);
CREATE INDEX backup_jobs_stored ON backup_jobs (kind, status, started_at DESC);

-- +goose Down
DROP TABLE IF EXISTS backup_jobs;
DROP TABLE IF EXISTS backup_settings;
