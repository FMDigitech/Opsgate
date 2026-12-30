-- OAuth 2.1 per i client MCP che non possono mandare un header fisso (Claude.ai, ChatGPT):
-- registrazione dinamica del client, codice di autorizzazione monouso con PKCE, token con scadenza.
-- Il token di accesso OAuth è una riga di api_tokens: si vede e si revoca dalla stessa pagina dei token manuali.
CREATE TABLE oauth_clients (
    id            TEXT        PRIMARY KEY,
    name          TEXT        NOT NULL,
    redirect_uris TEXT[]      NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE oauth_codes (
    code_hash      TEXT        PRIMARY KEY,
    client_id      TEXT        NOT NULL REFERENCES oauth_clients (id) ON DELETE CASCADE,
    user_id        BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    level          TEXT        NOT NULL CHECK (level IN ('read', 'exec', 'privileged')),
    redirect_uri   TEXT        NOT NULL,
    code_challenge TEXT        NOT NULL,
    expires_at     TIMESTAMPTZ NOT NULL
);

-- expires_at NULL = token manuale senza scadenza. refresh_hash e client_id solo per i token OAuth.
ALTER TABLE api_tokens ADD COLUMN expires_at   TIMESTAMPTZ;
ALTER TABLE api_tokens ADD COLUMN refresh_hash TEXT UNIQUE;
ALTER TABLE api_tokens ADD COLUMN client_id    TEXT REFERENCES oauth_clients (id) ON DELETE CASCADE;
