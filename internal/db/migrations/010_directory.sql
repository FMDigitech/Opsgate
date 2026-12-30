-- Roles: operator sits between admin and readonly (it can do what the "exec" level can; privileged things stay with admins).
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('admin', 'operator', 'readonly'));

-- Directory sign-in (Active Directory / LDAP). The service account password is sealed with the installation key.
CREATE TABLE auth_realms (
    id          BIGSERIAL PRIMARY KEY,
    name        TEXT        NOT NULL UNIQUE,
    url         TEXT        NOT NULL,                -- ldaps://host:636, or ldap://host:389 (then StartTLS is required)
    fingerprint TEXT        NOT NULL,                -- SHA-256 of the pinned server certificate (hex)
    base_dn     TEXT        NOT NULL,
    bind_dn     TEXT        NOT NULL,
    bind_secret TEXT        NOT NULL CHECK (bind_secret LIKE 'v1:%'),
    user_filter TEXT        NOT NULL,                -- %s is replaced by the escaped login name
    nested      BOOLEAN     NOT NULL DEFAULT FALSE,  -- also count groups reached through other groups (Active Directory only)
    enabled     BOOLEAN     NOT NULL DEFAULT TRUE,
    created_by  BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- A directory group gives its members a role; a person in several mapped groups gets the highest one.
CREATE TABLE realm_group_roles (
    realm_id BIGINT NOT NULL REFERENCES auth_realms (id) ON DELETE CASCADE,
    group_dn TEXT   NOT NULL,                         -- stored lower-case: DNs are compared case-insensitively
    role     TEXT   NOT NULL CHECK (role IN ('admin', 'operator', 'readonly')),
    PRIMARY KEY (realm_id, group_dn)
);

-- A directory user is created at the first successful sign-in; the role is refreshed at every sign-in.
-- It has no local password (password_hash is empty and never matches).
ALTER TABLE users ADD COLUMN realm_id BIGINT REFERENCES auth_realms (id) ON DELETE RESTRICT;
ALTER TABLE users ADD COLUMN external_dn TEXT;
