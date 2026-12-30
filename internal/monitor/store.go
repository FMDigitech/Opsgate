package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	db  *pgxpool.Pool
	box *crypto.Box
}

func NewStore(db *pgxpool.Pool, box *crypto.Box) *Store {
	return &Store{db: db, box: box}
}

func mapErr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return ErrNameTaken
		case "23503", "23001":
			return invalid("referenced host, target or check does not exist, or item is still in use")
		case "23514":
			return invalid("value out of range")
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *Store) sealSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	return s.box.Seal([]byte(plain))
}

func (s *Store) openSecret(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	b, err := s.box.Open(sealed)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// --- Targets ---

const targetSelect = `
SELECT t.id, t.name, t.kind, t.enabled, t.host_id, COALESCE(h.name, ''),
       CASE WHEN t.kind = 'agent' THEN COALESCE(h.address, '') ELSE t.address END,
       t.port,
       t.config, t.secret <> '', t.interval_sec, t.last_collected_at,
       t.last_status, t.last_error, t.last_snapshot, t.agent_update, t.agent_update_error, t.created_at,
       (SELECT COALESCE(jsonb_object_agg(x.state, x.n), '{}') FROM
          (SELECT state, count(*) AS n FROM monitor_service_view WHERE target_id = t.id AND monitored GROUP BY state) x),
       (SELECT jsonb_build_object('new', count(*) FILTER (WHERE phase = 'new'), 'vanished', count(*) FILTER (WHERE phase = 'monitored' AND vanished))
          FROM monitor_service_view WHERE target_id = t.id AND disabled_rule IS NULL)
FROM monitor_targets t
LEFT JOIN hosts h ON h.id = t.host_id`

func scanTarget(row pgx.Row) (*Target, error) {
	var t Target
	var snapRaw []byte
	if err := row.Scan(
		&t.ID, &t.Name, &t.Kind, &t.Enabled, &t.HostID, &t.HostName,
		&t.Address, &t.Port, &t.Config, &t.SecretSet, &t.IntervalSec,
		&t.LastCollectedAt, &t.LastStatus, &t.LastError, &snapRaw, &t.AgentUpdate, &t.AgentUpdateErr, &t.CreatedAt, &t.Services, &t.Discovery,
	); err != nil {
		return nil, mapErr(err)
	}
	if len(snapRaw) > 2 {
		var snap Snapshot
		if err := json.Unmarshal(snapRaw, &snap); err == nil && !snap.CollectedAt.IsZero() {
			t.LastSnapshot = &snap
		}
	}
	return &t, nil
}

func (s *Store) ListTargets(ctx context.Context) ([]Target, error) {
	rows, err := s.db.Query(ctx, targetSelect+` ORDER BY t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Target{}
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (s *Store) GetTarget(ctx context.Context, id int64) (*Target, error) {
	return scanTarget(s.db.QueryRow(ctx, targetSelect+` WHERE t.id = $1`, id))
}

func (s *Store) GetTargetByHost(ctx context.Context, hostID int64) (*Target, error) {
	return scanTarget(s.db.QueryRow(ctx, targetSelect+` WHERE t.host_id = $1 ORDER BY t.id LIMIT 1`, hostID))
}

func (s *Store) TargetSecret(ctx context.Context, id int64) (string, error) {
	var sealed string
	if err := s.db.QueryRow(ctx, `SELECT secret FROM monitor_targets WHERE id = $1`, id).Scan(&sealed); err != nil {
		return "", mapErr(err)
	}
	return s.openSecret(sealed)
}

func (s *Store) CreateTarget(ctx context.Context, in TargetInput, cfgJSON []byte, enabled bool, userID int64) (*Target, error) {
	sealed, err := s.sealSecret(in.Secret)
	if err != nil {
		return nil, err
	}
	var id int64
	err = s.db.QueryRow(ctx,
		`INSERT INTO monitor_targets (name, kind, enabled, host_id, address, port, config, secret, interval_sec, created_by)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		in.Name, in.Kind, enabled, in.HostID, in.Address, in.Port, cfgJSON, sealed, in.IntervalSec, userID,
	).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetTarget(ctx, id)
}

func (s *Store) UpdateTarget(ctx context.Context, id int64, in TargetInput, cfgJSON []byte, enabled bool) (*Target, error) {
	var tag pgconn.CommandTag
	var err error
	if in.Secret != "" || in.ClearSecret {
		sealed, serr := s.sealSecret(in.Secret)
		if serr != nil {
			return nil, serr
		}
		tag, err = s.db.Exec(ctx,
			`UPDATE monitor_targets SET name=$2, kind=$3, enabled=$4, host_id=$5, address=$6, port=$7, config=$8, secret=$9, interval_sec=$10 WHERE id=$1`,
			id, in.Name, in.Kind, enabled, in.HostID, in.Address, in.Port, cfgJSON, sealed, in.IntervalSec,
		)
	} else {
		tag, err = s.db.Exec(ctx,
			`UPDATE monitor_targets SET name=$2, kind=$3, enabled=$4, host_id=$5, address=$6, port=$7, config=$8, interval_sec=$9 WHERE id=$1`,
			id, in.Name, in.Kind, enabled, in.HostID, in.Address, in.Port, cfgJSON, in.IntervalSec,
		)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetTarget(ctx, id)
}

func (s *Store) DeleteTarget(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM monitor_targets WHERE id = $1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Samples ---

func (s *Store) LatestSample(ctx context.Context, targetID int64) (*Sample, error) {
	var sm Sample
	var raw []byte
	err := s.db.QueryRow(ctx,
		`SELECT id, target_id, collected_at, reachable, cpu_pct, mem_pct, mem_used_bytes, mem_total_bytes,
		        disk_pct, disk_used_bytes, disk_total_bytes, load1, net_rx_bps, net_tx_bps, uptime_sec, raw_counters
		 FROM metric_samples WHERE target_id = $1 ORDER BY collected_at DESC LIMIT 1`,
		targetID,
	).Scan(
		&sm.ID, &sm.TargetID, &sm.CollectedAt, &sm.Reachable, &sm.CPUPct, &sm.MemPct,
		&sm.MemUsedBytes, &sm.MemTotalBytes, &sm.DiskPct, &sm.DiskUsedBytes, &sm.DiskTotalBytes,
		&sm.Load1, &sm.NetRxBps, &sm.NetTxBps, &sm.UptimeSec, &raw,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	if len(raw) > 2 {
		_ = json.Unmarshal(raw, &sm.RawCounters)
	}
	return &sm, nil
}

func (s *Store) RecordSample(ctx context.Context, targetID int64, snap *Snapshot, errMsg string) (*Sample, error) {
	rawJSON, _ := json.Marshal(snap.RawCounters)
	snapJSON, _ := json.Marshal(snap)
	status := "ok"
	if !snap.Reachable {
		status = "error"
	}

	var sm Sample
	sm.TargetID = targetID
	sm.CollectedAt = snap.CollectedAt
	sm.Reachable = snap.Reachable
	sm.CPUPct = snap.CPUPct
	sm.MemPct = snap.MemPct
	sm.MemUsedBytes = snap.MemUsedBytes
	sm.MemTotalBytes = snap.MemTotalBytes
	sm.DiskPct = snap.DiskPct
	sm.DiskUsedBytes = snap.DiskUsedBytes
	sm.DiskTotalBytes = snap.DiskTotalBytes
	sm.Load1 = snap.Load1
	sm.NetRxBps = snap.NetRxBps
	sm.NetTxBps = snap.NetTxBps
	sm.UptimeSec = snap.UptimeSec
	sm.RawCounters = snap.RawCounters

	err := s.db.QueryRow(ctx,
		`INSERT INTO metric_samples (target_id, collected_at, reachable, cpu_pct, mem_pct, mem_used_bytes, mem_total_bytes,
		                             disk_pct, disk_used_bytes, disk_total_bytes, load1, net_rx_bps, net_tx_bps, uptime_sec, raw_counters, services)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16) RETURNING id`,
		targetID, snap.CollectedAt, snap.Reachable, snap.CPUPct, snap.MemPct, snap.MemUsedBytes, snap.MemTotalBytes,
		snap.DiskPct, snap.DiskUsedBytes, snap.DiskTotalBytes, snap.Load1, snap.NetRxBps, snap.NetTxBps, snap.UptimeSec, rawJSON, serviceValues(snap),
	).Scan(&sm.ID)
	if err != nil {
		return nil, mapErr(err)
	}

	if snap.Reachable {
		_, err = s.db.Exec(ctx,
			`UPDATE monitor_targets SET last_collected_at=$2, last_status=$3, last_error='', last_snapshot=$4 WHERE id=$1`,
			targetID, snap.CollectedAt, status, snapJSON,
		)
	} else {
		_, err = s.db.Exec(ctx,
			`UPDATE monitor_targets SET last_collected_at=$2, last_status=$3, last_error=$4 WHERE id=$1`,
			targetID, snap.CollectedAt, status, errMsg,
		)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return &sm, nil
}

// ListSamples returns chronological samples for targetID since the given time, downsampled in SQL to at most maxPoints.
func (s *Store) ListSamples(ctx context.Context, targetID int64, since time.Time, maxPoints int) ([]Sample, error) {
	if maxPoints <= 0 || maxPoints > 2000 {
		maxPoints = 500
	}
	rows, err := s.db.Query(ctx,
		`WITH numbered AS (
			SELECT id, target_id, collected_at, reachable, cpu_pct, mem_pct, mem_used_bytes, mem_total_bytes,
			       disk_pct, disk_used_bytes, disk_total_bytes, load1, net_rx_bps, net_tx_bps, uptime_sec,
			       row_number() OVER (ORDER BY collected_at ASC, id ASC) AS rn,
			       count(*) OVER () AS cnt
			FROM metric_samples
			WHERE target_id = $1 AND collected_at >= $2
		 )
		 SELECT id, target_id, collected_at, reachable, cpu_pct, mem_pct, mem_used_bytes, mem_total_bytes,
		        disk_pct, disk_used_bytes, disk_total_bytes, load1, net_rx_bps, net_tx_bps, uptime_sec
		 FROM numbered
		 WHERE cnt <= $3
		    OR rn = 1
		    OR rn = cnt
		    OR ((rn - 1) % GREATEST(1, (cnt - 1) / GREATEST(1, $3 - 1))) = 0
		 ORDER BY collected_at ASC, id ASC
		 LIMIT $3`,
		targetID, since, maxPoints,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Sample{}
	for rows.Next() {
		var sm Sample
		if err := rows.Scan(
			&sm.ID, &sm.TargetID, &sm.CollectedAt, &sm.Reachable, &sm.CPUPct, &sm.MemPct,
			&sm.MemUsedBytes, &sm.MemTotalBytes, &sm.DiskPct, &sm.DiskUsedBytes, &sm.DiskTotalBytes,
			&sm.Load1, &sm.NetRxBps, &sm.NetTxBps, &sm.UptimeSec,
		); err != nil {
			return nil, err
		}
		out = append(out, sm)
	}
	return out, rows.Err()
}

func (s *Store) PruneOldSamples(ctx context.Context, olderThan time.Time) error {
	_, err := s.db.Exec(ctx, `DELETE FROM metric_samples WHERE collected_at < $1`, olderThan)
	return err
}

// --- Service checks ---

const checkSelect = `
SELECT c.id, c.name, c.kind, c.enabled, c.host_id, COALESCE(h.name, ''),
       c.target_id, COALESCE(t.name, ''), c.config, c.interval_sec,
       c.last_checked_at, c.last_status, c.last_latency_ms, c.last_message, c.created_at
FROM service_checks c
LEFT JOIN hosts h ON h.id = c.host_id
LEFT JOIN monitor_targets t ON t.id = c.target_id`

func scanCheck(row pgx.Row) (*ServiceCheck, error) {
	var c ServiceCheck
	if err := row.Scan(
		&c.ID, &c.Name, &c.Kind, &c.Enabled, &c.HostID, &c.HostName,
		&c.TargetID, &c.TargetName, &c.Config, &c.IntervalSec,
		&c.LastCheckedAt, &c.LastStatus, &c.LastLatencyMs, &c.LastMessage, &c.CreatedAt,
	); err != nil {
		return nil, mapErr(err)
	}
	return &c, nil
}

func (s *Store) ListChecks(ctx context.Context) ([]ServiceCheck, error) {
	rows, err := s.db.Query(ctx, checkSelect+` ORDER BY c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServiceCheck{}
	for rows.Next() {
		c, err := scanCheck(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *Store) GetCheck(ctx context.Context, id int64) (*ServiceCheck, error) {
	return scanCheck(s.db.QueryRow(ctx, checkSelect+` WHERE c.id = $1`, id))
}

func (s *Store) CreateCheck(ctx context.Context, in ServiceCheckInput, cfgJSON []byte, enabled bool, userID int64) (*ServiceCheck, error) {
	var id int64
	err := s.db.QueryRow(ctx,
		`INSERT INTO service_checks (name, kind, enabled, host_id, target_id, config, interval_sec, created_by)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
		in.Name, in.Kind, enabled, in.HostID, in.TargetID, cfgJSON, in.IntervalSec, userID,
	).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetCheck(ctx, id)
}

func (s *Store) UpdateCheck(ctx context.Context, id int64, in ServiceCheckInput, cfgJSON []byte, enabled bool) (*ServiceCheck, error) {
	tag, err := s.db.Exec(ctx,
		`UPDATE service_checks SET name=$2, kind=$3, enabled=$4, host_id=$5, target_id=$6, config=$7, interval_sec=$8 WHERE id=$1`,
		id, in.Name, in.Kind, enabled, in.HostID, in.TargetID, cfgJSON, in.IntervalSec,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetCheck(ctx, id)
}

func (s *Store) DeleteCheck(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM service_checks WHERE id = $1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateCheckResult(ctx context.Context, id int64, status string, latencyMs int, msg string, at time.Time) (*ServiceCheck, error) {
	_, err := s.db.Exec(ctx,
		`UPDATE service_checks SET last_checked_at=$2, last_status=$3, last_latency_ms=$4, last_message=$5 WHERE id=$1`,
		id, at, status, latencyMs, msg,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetCheck(ctx, id)
}

// --- Alert channels ---

func (s *Store) ListChannels(ctx context.Context) ([]AlertChannel, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id, name, kind, enabled, events, config, secret <> '', created_at FROM alert_channels ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertChannel{}
	for rows.Next() {
		var c AlertChannel
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Enabled, &c.Events, &c.Config, &c.SecretSet, &c.CreatedAt); err != nil {
			return nil, err
		}
		if len(c.Events) == 0 {
			c.Events = []string{EventAlert}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetChannel(ctx context.Context, id int64) (*AlertChannel, error) {
	var c AlertChannel
	err := s.db.QueryRow(ctx,
		`SELECT id, name, kind, enabled, events, config, secret <> '', created_at FROM alert_channels WHERE id = $1`, id,
	).Scan(&c.ID, &c.Name, &c.Kind, &c.Enabled, &c.Events, &c.Config, &c.SecretSet, &c.CreatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	if len(c.Events) == 0 {
		c.Events = []string{EventAlert}
	}
	return &c, nil
}

func (s *Store) ChannelSecret(ctx context.Context, id int64) (string, error) {
	var sealed string
	if err := s.db.QueryRow(ctx, `SELECT secret FROM alert_channels WHERE id = $1`, id).Scan(&sealed); err != nil {
		return "", mapErr(err)
	}
	return s.openSecret(sealed)
}

func (s *Store) CreateChannel(ctx context.Context, in AlertChannelInput, cfgJSON []byte, enabled bool, userID int64) (*AlertChannel, error) {
	sealed, err := s.sealSecret(in.Secret)
	if err != nil {
		return nil, err
	}
	events := in.Events
	if len(events) == 0 {
		events = []string{EventAlert}
	}
	var id int64
	err = s.db.QueryRow(ctx,
		`INSERT INTO alert_channels (name, kind, enabled, events, config, secret, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		in.Name, in.Kind, enabled, events, cfgJSON, sealed, userID,
	).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetChannel(ctx, id)
}

func (s *Store) UpdateChannel(ctx context.Context, id int64, in AlertChannelInput, cfgJSON []byte, enabled bool) (*AlertChannel, error) {
	var tag pgconn.CommandTag
	var err error
	events := in.Events
	if len(events) == 0 {
		events = []string{EventAlert}
	}
	if in.Secret != "" || in.ClearSecret {
		sealed, serr := s.sealSecret(in.Secret)
		if serr != nil {
			return nil, serr
		}
		tag, err = s.db.Exec(ctx,
			`UPDATE alert_channels SET name=$2, kind=$3, enabled=$4, events=$5, config=$6, secret=$7 WHERE id=$1`,
			id, in.Name, in.Kind, enabled, events, cfgJSON, sealed,
		)
	} else {
		tag, err = s.db.Exec(ctx,
			`UPDATE alert_channels SET name=$2, kind=$3, enabled=$4, events=$5, config=$6 WHERE id=$1`,
			id, in.Name, in.Kind, enabled, events, cfgJSON,
		)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetChannel(ctx, id)
}

func (s *Store) DeleteChannel(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM alert_channels WHERE id = $1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Alert rules ---

const ruleSelect = `
SELECT r.id, r.name, r.enabled, r.target_id, COALESCE(t.name, ''), r.check_id, COALESCE(c.name, ''),
       r.metric, r.operator, r.threshold, r.consecutive, r.cooldown_sec, r.severity, r.channel_ids,
       st.firing, st.last_fired_at, st.last_resolved_at, r.created_at
FROM alert_rules r
LEFT JOIN LATERAL (
    SELECT max(x.last_fired_at) AS last_fired_at, max(x.last_resolved_at) AS last_resolved_at,
           COALESCE(jsonb_agg(jsonb_build_object('target_id', x.target_id, 'check_id', x.check_id, 'name', COALESCE(xt.name, xc.name), 'since', x.last_fired_at)
               ORDER BY COALESCE(xt.name, xc.name)) FILTER (WHERE x.state = 'firing' AND COALESCE(xt.enabled, xc.enabled)), '[]') AS firing
    FROM alert_rule_states x
    LEFT JOIN monitor_targets xt ON xt.id = x.target_id
    LEFT JOIN service_checks xc ON xc.id = x.check_id
    WHERE x.rule_id = r.id) st ON TRUE
LEFT JOIN monitor_targets t ON t.id = r.target_id
LEFT JOIN service_checks c ON c.id = r.check_id`

func scanRule(row pgx.Row) (*AlertRule, error) {
	var r AlertRule
	var chRaw []byte
	if err := row.Scan(
		&r.ID, &r.Name, &r.Enabled, &r.TargetID, &r.TargetName, &r.CheckID, &r.CheckName,
		&r.Metric, &r.Operator, &r.Threshold, &r.Consecutive, &r.CooldownSec, &r.Severity, &chRaw,
		&r.Firing, &r.LastFiredAt, &r.LastResolvedAt, &r.CreatedAt,
	); err != nil {
		return nil, mapErr(err)
	}
	r.State = "ok"
	if len(r.Firing) > 0 {
		r.State = "firing"
	}
	r.ChannelIDs = []int64{}
	_ = json.Unmarshal(chRaw, &r.ChannelIDs)
	return &r, nil
}

func (s *Store) ListRules(ctx context.Context) ([]AlertRule, error) {
	rows, err := s.db.Query(ctx, ruleSelect+` ORDER BY r.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertRule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (s *Store) GetRule(ctx context.Context, id int64) (*AlertRule, error) {
	return scanRule(s.db.QueryRow(ctx, ruleSelect+` WHERE r.id = $1`, id))
}

func (s *Store) CreateRule(ctx context.Context, in AlertRuleInput, enabled bool, userID int64) (*AlertRule, error) {
	chJSON, _ := json.Marshal(in.ChannelIDs)
	var id int64
	err := s.db.QueryRow(ctx,
		`INSERT INTO alert_rules (name, enabled, target_id, check_id, metric, operator, threshold, consecutive, cooldown_sec, severity, channel_ids, created_by)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
		in.Name, enabled, in.TargetID, in.CheckID, in.Metric, in.Operator, in.Threshold,
		in.Consecutive, in.CooldownSec, in.Severity, chJSON, userID,
	).Scan(&id)
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetRule(ctx, id)
}

func (s *Store) UpdateRule(ctx context.Context, id int64, in AlertRuleInput, enabled bool) (*AlertRule, error) {
	chJSON, _ := json.Marshal(in.ChannelIDs)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// About something else now: what it was firing for says nothing any more.
	if _, err := tx.Exec(ctx, `DELETE FROM alert_rule_states USING alert_rules r WHERE rule_id = r.id AND r.id = $1
		AND (r.target_id, r.check_id, r.metric) IS DISTINCT FROM ($2::bigint, $3::bigint, $4::text)`, id, in.TargetID, in.CheckID, in.Metric); err != nil {
		return nil, mapErr(err)
	}
	tag, err := tx.Exec(ctx,
		`UPDATE alert_rules SET name=$2, enabled=$3, target_id=$4, check_id=$5, metric=$6, operator=$7,
		 threshold=$8, consecutive=$9, cooldown_sec=$10, severity=$11, channel_ids=$12 WHERE id=$1`,
		id, in.Name, enabled, in.TargetID, in.CheckID, in.Metric, in.Operator,
		in.Threshold, in.Consecutive, in.CooldownSec, in.Severity, chJSON,
	)
	if err != nil {
		return nil, mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetRule(ctx, id)
}

func (s *Store) DeleteRule(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM alert_rules WHERE id = $1`, id)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RuleStates gives where each rule stands for a target or for a check (the other is nil); a rule not listed is ok.
func (s *Store) RuleStates(ctx context.Context, targetID, checkID *int64) (map[int64]RuleState, error) {
	rows, err := s.db.Query(ctx, `SELECT rule_id, state = 'firing', breach_count, last_fired_at FROM alert_rule_states
		WHERE target_id = $1 OR check_id = $2`, targetID, checkID)
	if err != nil {
		return nil, err
	}
	out := map[int64]RuleState{}
	var id int64
	var st RuleState
	_, err = pgx.ForEachRow(rows, []any{&id, &st.Firing, &st.BreachCount, &st.LastFiredAt}, func() error {
		out[id] = st
		return nil
	})
	return out, err
}

func (s *Store) UpdateRuleState(ctx context.Context, ruleID int64, targetID, checkID *int64, state string, breachCount int, firedAt, resolvedAt *time.Time) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO alert_rule_states AS x (rule_id, target_id, check_id, state, breach_count, last_fired_at, last_resolved_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7)
		 ON CONFLICT (rule_id, target_id, check_id) DO UPDATE SET state=$4, breach_count=$5,
		 last_fired_at=COALESCE($6, x.last_fired_at),
		 last_resolved_at=COALESCE($7, x.last_resolved_at)`,
		ruleID, targetID, checkID, state, breachCount, firedAt, resolvedAt,
	)
	return mapErr(err)
}

// --- Alert events ---

func (s *Store) RecordAlertEvent(ctx context.Context, ev AlertEvent) (*AlertEvent, error) {
	delJSON, _ := json.Marshal(ev.Deliveries)
	if len(ev.Deliveries) == 0 {
		delJSON = []byte("[]")
	}
	err := s.db.QueryRow(ctx,
		`INSERT INTO alert_events (rule_id, rule_name, target_id, target_name, check_id, check_name, metric, severity, status, value, threshold, message, deliveries)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id, created_at`,
		ev.RuleID, ev.RuleName, ev.TargetID, ev.TargetName, ev.CheckID, ev.CheckName,
		ev.Metric, ev.Severity, ev.Status, ev.Value, ev.Threshold, ev.Message, delJSON,
	).Scan(&ev.ID, &ev.CreatedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return &ev, nil
}

func (s *Store) ListAlertEvents(ctx context.Context, status string, limit int) ([]AlertEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var rows pgx.Rows
	var err error
	if status == "firing" || status == "resolved" {
		rows, err = s.db.Query(ctx,
			`SELECT id, rule_id, rule_name, target_id, target_name, check_id, check_name, metric, severity, status, value, threshold, message, deliveries, created_at
			 FROM alert_events WHERE status = $1 ORDER BY id DESC LIMIT $2`, status, limit)
	} else {
		rows, err = s.db.Query(ctx,
			`SELECT id, rule_id, rule_name, target_id, target_name, check_id, check_name, metric, severity, status, value, threshold, message, deliveries, created_at
			 FROM alert_events ORDER BY id DESC LIMIT $1`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertEvent{}
	for rows.Next() {
		var ev AlertEvent
		var delRaw []byte
		if err := rows.Scan(
			&ev.ID, &ev.RuleID, &ev.RuleName, &ev.TargetID, &ev.TargetName, &ev.CheckID, &ev.CheckName,
			&ev.Metric, &ev.Severity, &ev.Status, &ev.Value, &ev.Threshold, &ev.Message, &delRaw, &ev.CreatedAt,
		); err != nil {
			return nil, err
		}
		ev.Deliveries = []DeliveryResult{}
		_ = json.Unmarshal(delRaw, &ev.Deliveries)
		out = append(out, ev)
	}
	return out, rows.Err()
}
