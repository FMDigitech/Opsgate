-- A rule on all hosts (or checks) needs a state for each: with a single one, a healthy host resolved the alert of another.
CREATE TABLE alert_rule_states (
    rule_id          BIGINT NOT NULL REFERENCES alert_rules (id) ON DELETE CASCADE,
    target_id        BIGINT REFERENCES monitor_targets (id) ON DELETE CASCADE,
    check_id         BIGINT REFERENCES service_checks (id) ON DELETE CASCADE,
    state            TEXT NOT NULL CHECK (state IN ('ok', 'firing')),
    breach_count     INT NOT NULL,
    last_fired_at    TIMESTAMPTZ,
    last_resolved_at TIMESTAMPTZ,
    CHECK (num_nonnulls(target_id, check_id) = 1),
    UNIQUE NULLS NOT DISTINCT (rule_id, target_id, check_id)
);
-- For the rules on everything nobody knows whose state it was: they start afresh.
INSERT INTO alert_rule_states (rule_id, target_id, check_id, state, breach_count, last_fired_at, last_resolved_at)
    SELECT id, CASE WHEN check_id IS NULL THEN target_id END, check_id, state, breach_count, last_fired_at, last_resolved_at
    FROM alert_rules WHERE target_id IS NOT NULL OR check_id IS NOT NULL;
ALTER TABLE alert_rules DROP COLUMN state, DROP COLUMN breach_count, DROP COLUMN last_fired_at, DROP COLUMN last_resolved_at;
