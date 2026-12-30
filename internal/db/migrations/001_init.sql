CREATE TABLE users (
    id            BIGSERIAL PRIMARY KEY,
    email         TEXT        NOT NULL,
    password_hash TEXT        NOT NULL,
    role          TEXT        NOT NULL CHECK (role IN ('admin', 'readonly')),
    active        BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX users_email_lower ON users (lower(email));

-- secret è sempre testo cifrato ("v1:..."), mai in chiaro.
CREATE TABLE credentials (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT        NOT NULL UNIQUE,
    kind       TEXT        NOT NULL CHECK (kind IN ('ssh_key', 'password')),
    secret     TEXT        NOT NULL CHECK (secret LIKE 'v1:%'),
    created_by BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE audit_log (
    id       BIGSERIAL PRIMARY KEY,
    at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor    TEXT        NOT NULL,
    actor_id BIGINT,
    action   TEXT        NOT NULL,
    target   TEXT        NOT NULL DEFAULT '',
    ip       TEXT        NOT NULL DEFAULT '',
    outcome  TEXT        NOT NULL CHECK (outcome IN ('ok', 'denied', 'error')),
    detail   JSONB
);
CREATE INDEX audit_log_at ON audit_log (at DESC);

-- L'audit log è append-only: nessuna modifica né cancellazione dall'applicazione.
CREATE FUNCTION audit_log_immutable() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'audit_log is append-only';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER audit_log_no_change
    BEFORE UPDATE OR DELETE ON audit_log
    FOR EACH ROW EXECUTE FUNCTION audit_log_immutable();
