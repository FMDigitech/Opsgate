-- Limits per directory group: which host folders and which sections its members can use. NULL = no limit, '{}' = nothing.
-- Deleting a folder leaves its id here on purpose: it then matches nothing, so nobody gains access.

ALTER TABLE realm_group_roles
    ADD COLUMN IF NOT EXISTS folder_ids BIGINT[],
    ADD COLUMN IF NOT EXISTS sections   TEXT[];

-- What the groups gave the person at the last sign-in, and the groups themselves, so that changing the
-- mapping applies at once (API tokens included) instead of at the next sign-in.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS folder_ids       BIGINT[],
    ADD COLUMN IF NOT EXISTS sections         TEXT[],
    ADD COLUMN IF NOT EXISTS directory_groups TEXT[];
