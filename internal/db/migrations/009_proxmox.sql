-- M5: Proxmox VE via API token. Monitoring and operations tokens are separate; both are sealed with the installation key.
CREATE TABLE pve_servers (
    id            BIGSERIAL PRIMARY KEY,
    name          TEXT        NOT NULL UNIQUE,
    url           TEXT        NOT NULL,
    fingerprint   TEXT        NOT NULL, -- SHA-256 of the pinned TLS certificate (hex)
    monitor_token TEXT        NOT NULL, -- sealed "user@realm!id=secret"
    ops_token     TEXT,                 -- sealed, optional: without it no action can be queued
    created_by    BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE approvals ADD COLUMN pve_id BIGINT REFERENCES pve_servers (id) ON DELETE CASCADE;
ALTER TABLE approvals DROP CONSTRAINT approval_target;
ALTER TABLE approvals ADD CONSTRAINT approval_target CHECK (num_nonnulls(host_id, cluster_id, pve_id) = 1);
