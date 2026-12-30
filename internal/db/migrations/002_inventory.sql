CREATE TABLE groups (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT        NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE tags (
    id    BIGSERIAL PRIMARY KEY,
    name  TEXT NOT NULL UNIQUE,
    color TEXT NOT NULL CHECK (color ~ '^#[0-9a-fA-F]{6}$')
);

-- host_key: impronta SHA256 della chiave dell'host, fissata alla prima connessione (TOFU).
-- Una credenziale in uso non si può eliminare (RESTRICT).
CREATE TABLE hosts (
    id            BIGSERIAL PRIMARY KEY,
    name          TEXT        NOT NULL UNIQUE,
    address       TEXT        NOT NULL,
    port          INTEGER     NOT NULL DEFAULT 22 CHECK (port BETWEEN 1 AND 65535),
    username      TEXT        NOT NULL,
    credential_id BIGINT      NOT NULL REFERENCES credentials (id) ON DELETE RESTRICT,
    group_id      BIGINT      REFERENCES groups (id) ON DELETE SET NULL,
    profile       TEXT        NOT NULL DEFAULT 'restricted' CHECK (profile IN ('trusted', 'restricted')),
    host_key      TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE host_tags (
    host_id BIGINT NOT NULL REFERENCES hosts (id) ON DELETE CASCADE,
    tag_id  BIGINT NOT NULL REFERENCES tags (id) ON DELETE CASCADE,
    PRIMARY KEY (host_id, tag_id)
);

-- Log dei comandi per host (stdout/stderr troncati a livello applicativo).
CREATE TABLE command_runs (
    id          BIGSERIAL PRIMARY KEY,
    batch_id    TEXT        NOT NULL,
    host_id     BIGINT      NOT NULL REFERENCES hosts (id) ON DELETE CASCADE,
    user_id     BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    command     TEXT        NOT NULL,
    status      TEXT        NOT NULL CHECK (status IN ('ok', 'failed', 'denied', 'error')),
    exit_code   INTEGER,
    stdout      TEXT        NOT NULL DEFAULT '',
    stderr      TEXT        NOT NULL DEFAULT '',
    truncated   BOOLEAN     NOT NULL DEFAULT FALSE,
    error       TEXT        NOT NULL DEFAULT '',
    started_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    duration_ms INTEGER     NOT NULL DEFAULT 0
);
CREATE INDEX command_runs_host ON command_runs (host_id, id DESC);
