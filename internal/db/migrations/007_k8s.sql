-- M4: cluster Kubernetes (sola lettura). Il kubeconfig contiene credenziali: è cifrato con la chiave dell'installazione.
CREATE TABLE k8s_clusters (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT        NOT NULL UNIQUE,
    server     TEXT        NOT NULL,
    kubeconfig TEXT        NOT NULL, -- cifrato (AES-256-GCM)
    created_by BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
