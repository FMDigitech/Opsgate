-- Folders are independent of groups and tags. Deleting a folder never deletes a host.
CREATE TABLE host_folders (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    parent_id BIGINT REFERENCES host_folders (id) ON DELETE RESTRICT
);
CREATE UNIQUE INDEX host_folder_sibling ON host_folders (COALESCE(parent_id, 0), name);
ALTER TABLE hosts ADD COLUMN folder_id BIGINT REFERENCES host_folders (id) ON DELETE SET NULL;
ALTER TABLE hosts ALTER COLUMN credential_id DROP NOT NULL;

-- Cluster actions are opt-in. Pending restarts reference the cluster, not an SSH host.
ALTER TABLE k8s_clusters ADD COLUMN managed BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE approvals ALTER COLUMN host_id DROP NOT NULL;
ALTER TABLE approvals ADD COLUMN cluster_id BIGINT REFERENCES k8s_clusters (id) ON DELETE CASCADE;
ALTER TABLE approvals ADD CONSTRAINT approval_target CHECK (num_nonnulls(host_id, cluster_id) = 1);
