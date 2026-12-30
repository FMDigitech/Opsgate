-- Token API per i client MCP. Il token in chiaro si mostra una sola volta: qui c'è solo l'hash SHA-256.
-- level: il livello massimo di strumenti che il token può usare (read < exec < privileged).
CREATE TABLE api_tokens (
    id           BIGSERIAL PRIMARY KEY,
    user_id      BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT        NOT NULL,
    token_hash   TEXT        NOT NULL UNIQUE,
    level        TEXT        NOT NULL CHECK (level IN ('read', 'exec', 'privileged')),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);

-- Coda di approvazione: un comando che la policy non lascia partire aspetta qui una decisione umana.
-- La password sudo non è mai salvata: la digita chi approva e vale solo per quell'esecuzione.
CREATE TABLE approvals (
    id              BIGSERIAL PRIMARY KEY,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    user_id         BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    via             TEXT        NOT NULL,
    host_id         BIGINT      NOT NULL REFERENCES hosts (id) ON DELETE CASCADE,
    command         TEXT        NOT NULL,
    class           TEXT        NOT NULL,
    timeout_seconds INTEGER     NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'denied', 'executed')),
    decided_by      BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    decided_at      TIMESTAMPTZ,
    result          JSONB
);
CREATE INDEX approvals_status ON approvals (status, id DESC);

-- Le richieste di approvazione finiscono nell'audit con esito "pending".
ALTER TABLE audit_log DROP CONSTRAINT audit_log_outcome_check;
ALTER TABLE audit_log ADD CONSTRAINT audit_log_outcome_check CHECK (outcome IN ('ok', 'denied', 'error', 'pending'));
