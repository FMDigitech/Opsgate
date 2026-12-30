-- Contenuto di un file in attesa di approvazione (upload su host restricted o sovrascrittura).
-- Cifrato con la chiave dell'installazione e azzerato appena la richiesta è decisa (o scaduta).
ALTER TABLE approvals ADD COLUMN payload TEXT;

-- Cronologia dell'assistente: ogni utente vede solo le proprie sessioni.
-- body è un JSON cifrato {"text": ..., "steps": [...]}: le risposte possono contenere output dei server.
CREATE TABLE chat_sessions (
    id         BIGSERIAL PRIMARY KEY,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    title      TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX chat_sessions_user ON chat_sessions (user_id, updated_at DESC);

CREATE TABLE chat_messages (
    id         BIGSERIAL PRIMARY KEY,
    session_id BIGINT      NOT NULL REFERENCES chat_sessions (id) ON DELETE CASCADE,
    role       TEXT        NOT NULL CHECK (role IN ('user', 'assistant')),
    body       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX chat_messages_session ON chat_messages (session_id, id);
