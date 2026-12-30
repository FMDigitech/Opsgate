-- M7: Monitoring (SSH metrics, SNMP, node_exporter, systemd/HTTP/TCP service checks, history, alerts).

CREATE TABLE monitor_targets (
    id                BIGSERIAL PRIMARY KEY,
    name              TEXT        NOT NULL UNIQUE,
    kind              TEXT        NOT NULL CHECK (kind IN ('ssh', 'snmp', 'node_exporter')),
    enabled           BOOLEAN     NOT NULL DEFAULT TRUE,
    host_id           BIGINT      REFERENCES hosts (id) ON DELETE CASCADE,
    address           TEXT        NOT NULL DEFAULT '',
    port              INT         NOT NULL DEFAULT 0 CHECK (port >= 0 AND port <= 65535),
    config            JSONB       NOT NULL DEFAULT '{}',
    secret            TEXT        NOT NULL DEFAULT '' CHECK (secret = '' OR secret LIKE 'v1:%'),
    interval_sec      INT         NOT NULL DEFAULT 60 CHECK (interval_sec >= 15 AND interval_sec <= 3600),
    last_collected_at TIMESTAMPTZ,
    last_status       TEXT        NOT NULL DEFAULT '',
    last_error        TEXT        NOT NULL DEFAULT '',
    last_snapshot     JSONB       NOT NULL DEFAULT '{}',
    created_by        BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX monitor_targets_host_id_idx ON monitor_targets (host_id);

CREATE TABLE metric_samples (
    id               BIGSERIAL PRIMARY KEY,
    target_id        BIGINT           NOT NULL REFERENCES monitor_targets (id) ON DELETE CASCADE,
    collected_at     TIMESTAMPTZ      NOT NULL DEFAULT now(),
    reachable        BOOLEAN          NOT NULL DEFAULT TRUE,
    cpu_pct          DOUBLE PRECISION,
    mem_pct          DOUBLE PRECISION,
    mem_used_bytes   BIGINT,
    mem_total_bytes  BIGINT,
    disk_pct         DOUBLE PRECISION,
    disk_used_bytes  BIGINT,
    disk_total_bytes BIGINT,
    load1            DOUBLE PRECISION,
    net_rx_bps       DOUBLE PRECISION,
    net_tx_bps       DOUBLE PRECISION,
    uptime_sec       BIGINT,
    raw_counters     JSONB            NOT NULL DEFAULT '{}'
);

CREATE INDEX metric_samples_target_time_idx ON metric_samples (target_id, collected_at DESC);

CREATE TABLE service_checks (
    id              BIGSERIAL PRIMARY KEY,
    name            TEXT        NOT NULL UNIQUE,
    kind            TEXT        NOT NULL CHECK (kind IN ('http', 'tcp', 'systemd')),
    enabled         BOOLEAN     NOT NULL DEFAULT TRUE,
    host_id         BIGINT      REFERENCES hosts (id) ON DELETE CASCADE,
    target_id       BIGINT      REFERENCES monitor_targets (id) ON DELETE SET NULL,
    config          JSONB       NOT NULL DEFAULT '{}',
    interval_sec    INT         NOT NULL DEFAULT 60 CHECK (interval_sec >= 15 AND interval_sec <= 3600),
    last_checked_at TIMESTAMPTZ,
    last_status     TEXT        NOT NULL DEFAULT '',
    last_latency_ms INT         NOT NULL DEFAULT 0,
    last_message    TEXT        NOT NULL DEFAULT '',
    created_by      BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX service_checks_host_id_idx ON service_checks (host_id);

CREATE TABLE alert_channels (
    id         BIGSERIAL PRIMARY KEY,
    name       TEXT        NOT NULL UNIQUE,
    kind       TEXT        NOT NULL CHECK (kind IN ('webhook', 'email')),
    enabled    BOOLEAN     NOT NULL DEFAULT TRUE,
    config     JSONB       NOT NULL DEFAULT '{}',
    secret     TEXT        NOT NULL DEFAULT '' CHECK (secret = '' OR secret LIKE 'v1:%'),
    created_by BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE alert_rules (
    id               BIGSERIAL PRIMARY KEY,
    name             TEXT             NOT NULL UNIQUE,
    enabled          BOOLEAN          NOT NULL DEFAULT TRUE,
    target_id        BIGINT           REFERENCES monitor_targets (id) ON DELETE CASCADE,
    check_id         BIGINT           REFERENCES service_checks (id) ON DELETE CASCADE,
    metric           TEXT             NOT NULL CHECK (metric IN ('cpu_pct', 'mem_pct', 'disk_pct', 'load1', 'net_rx_bps', 'net_tx_bps', 'target_down', 'service_down')),
    operator         TEXT             NOT NULL DEFAULT 'gt' CHECK (operator IN ('gt', 'gte', 'lt', 'lte', 'eq')),
    threshold        DOUBLE PRECISION NOT NULL DEFAULT 0,
    consecutive      INT              NOT NULL DEFAULT 1 CHECK (consecutive >= 1 AND consecutive <= 20),
    cooldown_sec     INT              NOT NULL DEFAULT 300 CHECK (cooldown_sec >= 0 AND cooldown_sec <= 86400),
    severity         TEXT             NOT NULL DEFAULT 'warning' CHECK (severity IN ('info', 'warning', 'critical')),
    channel_ids      JSONB            NOT NULL DEFAULT '[]',
    state            TEXT             NOT NULL DEFAULT 'ok' CHECK (state IN ('ok', 'firing')),
    breach_count     INT              NOT NULL DEFAULT 0,
    last_fired_at    TIMESTAMPTZ,
    last_resolved_at TIMESTAMPTZ,
    created_by       BIGINT           REFERENCES users (id) ON DELETE SET NULL,
    created_at       TIMESTAMPTZ      NOT NULL DEFAULT now()
);

CREATE TABLE alert_events (
    id          BIGSERIAL PRIMARY KEY,
    rule_id     BIGINT           REFERENCES alert_rules (id) ON DELETE SET NULL,
    rule_name   TEXT             NOT NULL,
    target_id   BIGINT           REFERENCES monitor_targets (id) ON DELETE SET NULL,
    target_name TEXT             NOT NULL DEFAULT '',
    check_id    BIGINT           REFERENCES service_checks (id) ON DELETE SET NULL,
    check_name  TEXT             NOT NULL DEFAULT '',
    metric      TEXT             NOT NULL,
    severity    TEXT             NOT NULL,
    status      TEXT             NOT NULL CHECK (status IN ('firing', 'resolved')),
    value       DOUBLE PRECISION,
    threshold   DOUBLE PRECISION,
    message     TEXT             NOT NULL,
    deliveries  JSONB            NOT NULL DEFAULT '[]',
    created_at  TIMESTAMPTZ      NOT NULL DEFAULT now()
);

CREATE INDEX alert_events_created_idx ON alert_events (created_at DESC);
CREATE INDEX alert_events_rule_idx ON alert_events (rule_id, created_at DESC);
