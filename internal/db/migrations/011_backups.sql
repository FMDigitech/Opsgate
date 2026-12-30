-- M6: Backups with independent automated restore verification.

CREATE TABLE backup_targets (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT        NOT NULL UNIQUE,
    kind       TEXT        NOT NULL CHECK (kind IN ('local', 'sftp', 's3')),
    config     JSONB       NOT NULL DEFAULT '{}',
    secret     TEXT        NOT NULL DEFAULT '' CHECK (secret = '' OR secret LIKE 'v1:%'),
    created_by BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE backup_jobs (
    id                 BIGSERIAL PRIMARY KEY,
    name               TEXT        NOT NULL UNIQUE,
    enabled            BOOLEAN     NOT NULL DEFAULT TRUE,
    host_id            BIGINT      NOT NULL REFERENCES hosts (id) ON DELETE RESTRICT,
    source_kind        TEXT        NOT NULL CHECK (source_kind IN ('postgres', 'mysql', 'docker_volume', 'directory')),
    source_config      JSONB       NOT NULL DEFAULT '{}',
    source_secret      TEXT        NOT NULL DEFAULT '' CHECK (source_secret = '' OR source_secret LIKE 'v1:%'),
    target_id          BIGINT      NOT NULL REFERENCES backup_targets (id) ON DELETE RESTRICT,
    schedule           TEXT        NOT NULL DEFAULT '',
    retention_count    INT         NOT NULL DEFAULT 7 CHECK (retention_count >= 1 AND retention_count <= 365),
    encrypt            BOOLEAN     NOT NULL DEFAULT TRUE,
    verify_enabled     BOOLEAN     NOT NULL DEFAULT FALSE,
    verify_host_id     BIGINT      REFERENCES hosts (id) ON DELETE RESTRICT,
    verify_schedule    TEXT        NOT NULL DEFAULT '',
    verify_config      JSONB       NOT NULL DEFAULT '{}',
    last_backup_at     TIMESTAMPTZ,
    last_backup_status TEXT        NOT NULL DEFAULT '',
    last_verify_at     TIMESTAMPTZ,
    last_verify_status TEXT        NOT NULL DEFAULT '',
    created_by         BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE backup_runs (
    id                 BIGSERIAL PRIMARY KEY,
    job_id             BIGINT      NOT NULL REFERENCES backup_jobs (id) ON DELETE CASCADE,
    trigger            TEXT        NOT NULL,
    triggered_by       TEXT        NOT NULL DEFAULT '',
    status             TEXT        NOT NULL CHECK (status IN ('running', 'ok', 'failed', 'pruned')),
    started_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at        TIMESTAMPTZ,
    duration_ms        INT         NOT NULL DEFAULT 0,
    artifact_key       TEXT        NOT NULL DEFAULT '',
    size_bytes         BIGINT      NOT NULL DEFAULT 0,
    sha256             TEXT        NOT NULL DEFAULT '',
    encrypted          BOOLEAN     NOT NULL DEFAULT TRUE,
    error              TEXT        NOT NULL DEFAULT '',
    last_verify_status TEXT        NOT NULL DEFAULT '',
    last_verified_at   TIMESTAMPTZ
);

CREATE INDEX backup_runs_job_id_idx ON backup_runs (job_id, id DESC);

CREATE TABLE backup_verifications (
    id               BIGSERIAL PRIMARY KEY,
    job_id           BIGINT      NOT NULL REFERENCES backup_jobs (id) ON DELETE CASCADE,
    run_id           BIGINT      NOT NULL REFERENCES backup_runs (id) ON DELETE CASCADE,
    verify_host_id   BIGINT      REFERENCES hosts (id) ON DELETE SET NULL,
    verify_host_name TEXT        NOT NULL DEFAULT '',
    trigger          TEXT        NOT NULL,
    triggered_by     TEXT        NOT NULL DEFAULT '',
    status           TEXT        NOT NULL CHECK (status IN ('running', 'verified', 'failed')),
    started_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at      TIMESTAMPTZ,
    duration_ms      INT         NOT NULL DEFAULT 0,
    checksum_ok      BOOLEAN     NOT NULL DEFAULT FALSE,
    restore_ok       BOOLEAN     NOT NULL DEFAULT FALSE,
    check_ok         BOOLEAN     NOT NULL DEFAULT FALSE,
    summary          TEXT        NOT NULL DEFAULT '',
    report           TEXT        NOT NULL DEFAULT '',
    error            TEXT        NOT NULL DEFAULT ''
);

CREATE INDEX backup_verifications_job_id_idx ON backup_verifications (job_id, id DESC);
CREATE INDEX backup_verifications_run_id_idx ON backup_verifications (run_id, id DESC);
