-- Discovery as in Checkmk: what is found waits for a decision, and rules cover many hosts at once.

ALTER TABLE monitor_services ADD COLUMN phase TEXT NOT NULL DEFAULT 'new' CHECK (phase IN ('new', 'monitored', 'disabled'));
ALTER TABLE monitor_services ADD COLUMN vanished BOOLEAN NOT NULL DEFAULT FALSE; -- monitored or disabled, but no longer found
UPDATE monitor_services SET phase = CASE WHEN monitored THEN 'monitored' ELSE 'disabled' END;
DROP INDEX monitor_services_problem_idx;
ALTER TABLE monitor_services DROP COLUMN monitored;
CREATE INDEX monitor_services_problem_idx ON monitor_services (target_id) WHERE phase = 'monitored' AND state IN ('warn', 'crit', 'unknown');

-- For services by kind and name on the hosts that match. The first rule of the list that matches wins.
CREATE TABLE monitor_service_rules (
    id     BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    action TEXT NOT NULL CHECK (action IN ('disable', 'levels')),
    kind   TEXT NOT NULL REFERENCES monitor_thresholds (kind),
    item   TEXT NOT NULL, -- what follows the kind in the key ("/var", "nginx.service", "443"); * stands for anything
    host   TEXT NOT NULL,
    warn   DOUBLE PRECISION CHECK (warn >= 0),
    crit   DOUBLE PRECISION CHECK (crit >= 0)
);
-- They come and go by themselves.
INSERT INTO monitor_service_rules (action, kind, item, host) VALUES
    ('disable', 'disk',  '/media/*', '*'),
    ('disable', 'inode', '/media/*', '*'),
    ('disable', 'unit',  'user@*', '*'),
    ('disable', 'unit',  'user-runtime-dir@*', '*');

CREATE FUNCTION monitor_glob(value TEXT, pattern TEXT) RETURNS BOOLEAN LANGUAGE sql IMMUTABLE AS $$
    SELECT value ILIKE replace(replace(replace(replace(pattern, '\', '\\'), '%', '\%'), '_', '\_'), '*', '%')
$$;

-- Every service with the rules applied. Levels: its own, else those of a rule, else the defaults of the kind.
CREATE VIEW monitor_service_view AS
SELECT s.target_id, t.name AS target_name, t.enabled AS target_enabled, s.key, s.kind, s.name, s.phase, s.vanished, s.override,
       hide.id AS disabled_rule, CASE WHEN s.override THEN NULL ELSE lvl.id END AS level_rule,
       s.phase = 'monitored' AND hide.id IS NULL AS monitored,
       CASE WHEN s.override THEN s.warn WHEN lvl.id IS NOT NULL THEN lvl.warn ELSE d.warn END AS warn,
       CASE WHEN s.override THEN s.crit WHEN lvl.id IS NOT NULL THEN lvl.crit ELSE d.crit END AS crit,
       s.state, s.attempt, s.value, s.summary, s.changed_at, d.attempts
FROM monitor_services s
JOIN monitor_targets t ON t.id = s.target_id
JOIN monitor_thresholds d ON d.kind = s.kind
LEFT JOIN LATERAL (SELECT r.id FROM monitor_service_rules r
    WHERE r.action = 'disable' AND r.kind = s.kind AND monitor_glob(substr(s.key, length(s.kind) + 2), r.item) AND monitor_glob(t.name, r.host)
    ORDER BY r.id LIMIT 1) hide ON TRUE
LEFT JOIN LATERAL (SELECT r.id, r.warn, r.crit FROM monitor_service_rules r
    WHERE r.action = 'levels' AND r.kind = s.kind AND monitor_glob(substr(s.key, length(s.kind) + 2), r.item) AND monitor_glob(t.name, r.host)
    ORDER BY r.id LIMIT 1) lvl ON TRUE;
