-- The state shown follows every report; only the notification waits for enough reports in a row.
ALTER TABLE monitor_services ADD COLUMN notified TEXT NOT NULL DEFAULT 'pending' -- the last state people were told about
    CHECK (notified IN ('pending', 'ok', 'warn', 'crit', 'unknown'));
UPDATE monitor_services SET notified = state WHERE phase = 'monitored';

-- As in 020, with notified at the end.
CREATE OR REPLACE VIEW monitor_service_view AS
SELECT s.target_id, t.name AS target_name, t.enabled AS target_enabled, s.key, s.kind, s.name, s.phase, s.vanished, s.override,
       hide.id AS disabled_rule, CASE WHEN s.override THEN NULL ELSE lvl.id END AS level_rule,
       s.phase = 'monitored' AND hide.id IS NULL AS monitored,
       CASE WHEN s.override THEN s.warn WHEN lvl.id IS NOT NULL THEN lvl.warn ELSE d.warn END AS warn,
       CASE WHEN s.override THEN s.crit WHEN lvl.id IS NOT NULL THEN lvl.crit ELSE d.crit END AS crit,
       s.state, s.attempt, s.value, s.summary, s.changed_at, d.attempts, s.notified
FROM monitor_services s
JOIN monitor_targets t ON t.id = s.target_id
JOIN monitor_thresholds d ON d.kind = s.kind
LEFT JOIN LATERAL (SELECT r.id FROM monitor_service_rules r
    WHERE r.action = 'disable' AND r.kind = s.kind AND monitor_glob(substr(s.key, length(s.kind) + 2), r.item) AND monitor_glob(t.name, r.host)
    ORDER BY r.id LIMIT 1) hide ON TRUE
LEFT JOIN LATERAL (SELECT r.id, r.warn, r.crit FROM monitor_service_rules r
    WHERE r.action = 'levels' AND r.kind = s.kind AND monitor_glob(substr(s.key, length(s.kind) + 2), r.item) AND monitor_glob(t.name, r.host)
    ORDER BY r.id LIMIT 1) lvl ON TRUE;
