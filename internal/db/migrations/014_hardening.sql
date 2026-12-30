-- M8 hardening: session token version for invalidating sessions on password reset/logout.

ALTER TABLE users ADD COLUMN IF NOT EXISTS token_version INTEGER NOT NULL DEFAULT 1;
