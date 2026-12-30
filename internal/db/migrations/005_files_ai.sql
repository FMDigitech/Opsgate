-- M3: operazioni su file (SFTP) in coda di approvazione e assistente AI.
-- op != NULL: la richiesta è una modifica di file (es. {"op":"delete","path":"/x"}), non un comando shell;
-- command ne contiene la descrizione leggibile.
ALTER TABLE approvals ADD COLUMN op JSONB;

-- Impostazioni dell'assistente: una sola riga. La chiave API è cifrata come le altre credenziali e non torna mai al browser.
CREATE TABLE ai_settings (
    id         BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    provider   TEXT        NOT NULL CHECK (provider IN ('anthropic', 'openai')),
    base_url   TEXT        NOT NULL,
    model      TEXT        NOT NULL,
    api_key    TEXT        NOT NULL, -- cifrata (AES-256-GCM); vuota per i server locali senza chiave
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
