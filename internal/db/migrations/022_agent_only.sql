-- Linux hosts are monitored by the agent only, no longer over SSH.

-- What the new modules of the agent find.
INSERT INTO monitor_thresholds (kind, warn, crit, attempts) VALUES
    ('container', NULL, NULL, 2),
    ('raid',      NULL, NULL, 1),
    ('smart',     NULL, NULL, 1),
    ('temp',      60,   70,   2); -- °C

-- Hosts followed over SSH keep history, services and levels, and wait for the first report of the agent.
DELETE FROM alert_rule_states WHERE target_id IN (SELECT id FROM monitor_targets WHERE kind = 'ssh');
UPDATE monitor_services SET state = 'pending', attempt = 0, value = NULL, summary = ''
    WHERE target_id IN (SELECT id FROM monitor_targets WHERE kind = 'ssh');
ALTER TABLE monitor_targets DROP CONSTRAINT monitor_targets_kind_check;
UPDATE monitor_targets SET kind = 'agent', config = '{}', last_collected_at = NULL, last_status = '', last_error = '', last_snapshot = '{}'
    WHERE kind = 'ssh';
ALTER TABLE monitor_targets ADD CONSTRAINT monitor_targets_kind_check CHECK (kind IN ('snmp', 'node_exporter', 'agent'));

-- Checks of a systemd unit become the service of that unit, on hosts that get an agent for it if they have none.
INSERT INTO monitor_targets (name, kind, host_id)
    SELECT CASE WHEN EXISTS (SELECT 1 FROM monitor_targets t WHERE t.name = h.name) THEN h.name || ' (agent ' || h.id || ')' ELSE h.name END, 'agent', h.id
    FROM hosts h
    WHERE EXISTS (SELECT 1 FROM service_checks c WHERE c.kind = 'systemd' AND c.host_id = h.id)
      AND NOT EXISTS (SELECT 1 FROM monitor_targets t WHERE t.kind = 'agent' AND t.host_id = h.id);
INSERT INTO monitor_services (target_id, key, kind, name, phase)
    SELECT t.id, 'unit:' || u.name, 'unit', u.name, CASE WHEN bool_or(c.enabled) THEN 'monitored' ELSE 'disabled' END
    FROM service_checks c
    CROSS JOIN LATERAL (SELECT (c.config->>'unit') || CASE WHEN c.config->>'unit' LIKE '%.service' THEN '' ELSE '.service' END AS name) u
    JOIN LATERAL (SELECT id FROM monitor_targets WHERE kind = 'agent' AND host_id = c.host_id ORDER BY id LIMIT 1) t ON TRUE
    WHERE c.kind = 'systemd' AND c.config->>'unit' !~ '\.(timer|socket|mount|automount|target|path|slice|scope|swap|device)$' -- not in the report
    GROUP BY t.id, u.name
    ON CONFLICT (target_id, key) DO UPDATE SET phase = 'monitored' WHERE EXCLUDED.phase = 'monitored';
DELETE FROM service_checks WHERE kind = 'systemd';
ALTER TABLE service_checks DROP CONSTRAINT service_checks_kind_check;
ALTER TABLE service_checks ADD CONSTRAINT service_checks_kind_check CHECK (kind IN ('http', 'tcp'));
