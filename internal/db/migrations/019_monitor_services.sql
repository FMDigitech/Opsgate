-- Push agent and per-host services (each disk, interface, unit, port…) with their own state and thresholds.

ALTER TABLE monitor_targets DROP CONSTRAINT monitor_targets_kind_check;
ALTER TABLE monitor_targets ADD CONSTRAINT monitor_targets_kind_check
    CHECK (kind IN ('ssh', 'snmp', 'node_exporter', 'agent'));

-- Value of every service at that moment, {"disk:/var": 81.2}: one row per poll instead of one per service.
ALTER TABLE metric_samples ADD COLUMN services JSONB NOT NULL DEFAULT '{}';

-- Default levels by kind; a NULL level is never reached.
CREATE TABLE monitor_thresholds (
    kind     TEXT PRIMARY KEY,
    warn     DOUBLE PRECISION CHECK (warn >= 0),
    crit     DOUBLE PRECISION CHECK (crit >= 0),
    attempts INT NOT NULL DEFAULT 1 CHECK (attempts BETWEEN 1 AND 20) -- polls in a row before the state changes
);
INSERT INTO monitor_thresholds (kind, warn, crit, attempts) VALUES
    ('host',  NULL, NULL, 2),
    ('cpu',   85,   95,   3),
    ('load',  2,    4,    3),
    ('mem',   80,   90,   3),
    ('swap',  50,   80,   3),
    ('disk',  80,   90,   1),
    ('inode', 80,   90,   1),
    ('io',    NULL, NULL, 3),
    ('net',   NULL, NULL, 2),
    ('units', 1,    NULL, 2),
    ('unit',  NULL, NULL, 2),
    ('port',  NULL, NULL, 2);

CREATE TABLE monitor_services (
    target_id  BIGINT      NOT NULL REFERENCES monitor_targets (id) ON DELETE CASCADE,
    key        TEXT        NOT NULL, -- "cpu", "disk:/var", "unit:nginx.service"
    kind       TEXT        NOT NULL REFERENCES monitor_thresholds (kind),
    name       TEXT        NOT NULL,
    monitored  BOOLEAN     NOT NULL,
    override   BOOLEAN     NOT NULL DEFAULT FALSE, -- TRUE: use warn/crit below instead of the defaults
    warn       DOUBLE PRECISION CHECK (warn >= 0),
    crit       DOUBLE PRECISION CHECK (crit >= 0),
    state      TEXT        NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'ok', 'warn', 'crit', 'unknown')),
    attempt    INT         NOT NULL DEFAULT 0,
    value      DOUBLE PRECISION,
    summary    TEXT        NOT NULL DEFAULT '',
    changed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (target_id, key)
);
CREATE INDEX monitor_services_problem_idx ON monitor_services (target_id) WHERE monitored AND state IN ('warn', 'crit', 'unknown');
