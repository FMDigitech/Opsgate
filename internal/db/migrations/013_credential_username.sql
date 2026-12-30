-- Store SSH username on saved credentials so Add Host does not ask for it again.

ALTER TABLE credentials ADD COLUMN username TEXT NOT NULL DEFAULT '';
