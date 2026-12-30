-- Databases asked by the agent of a host, and the update of the agent started from OpsGate.

CREATE TABLE monitor_databases (
    id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    target_id BIGINT  NOT NULL REFERENCES monitor_targets (id) ON DELETE CASCADE,
    name      TEXT    NOT NULL,
    engine    TEXT    NOT NULL CHECK (engine IN ('postgres', 'mysql')),
    host      TEXT    NOT NULL, -- a path is a Unix socket
    port      INT     NOT NULL CHECK (port BETWEEN 1 AND 65535),
    username  TEXT    NOT NULL,
    secret    TEXT    NOT NULL DEFAULT '' CHECK (secret = '' OR secret LIKE 'v1:%'),
    dbname    TEXT    NOT NULL,
    tls       BOOLEAN NOT NULL,
    UNIQUE (target_id, name)
);

INSERT INTO monitor_thresholds (kind, warn, crit, attempts) VALUES
    ('db',     NULL, NULL, 2),
    ('dbconn', 80,   90,   2),  -- % of the connections allowed
    ('dblag',  60,   300,  2);  -- seconds behind

ALTER TABLE monitor_targets
    ADD COLUMN agent_update       BOOLEAN NOT NULL DEFAULT FALSE, -- asked by a person, until the agent has done it or given up
    ADD COLUMN agent_update_error TEXT    NOT NULL DEFAULT '';
