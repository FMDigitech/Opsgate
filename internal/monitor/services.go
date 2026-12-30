package monitor

// Services: what is watched on a target, one by one (each filesystem, interface, unit…), each with its own state.
// They come from the snapshot, so they work the same for every source.

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

const (
	StatePending = "pending"
	StateOK      = "ok"
	StateWarn    = "warn"
	StateCrit    = "crit"
	StateUnknown = "unknown"

	// New services wait until a person monitors or disables them; only the host itself is monitored at once.
	PhaseNew       = "new"
	PhaseMonitored = "monitored"
	PhaseDisabled  = "disabled"
)

type Service struct {
	TargetID   int64    `json:"target_id"`
	TargetName string   `json:"target_name"`
	Key        string   `json:"key"`
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Phase      string   `json:"phase"`     // what a person decided
	Vanished   bool     `json:"vanished"`  // decided on, but no longer found
	Monitored  bool     `json:"monitored"` // phase is monitored and no rule disables it
	Override   bool     `json:"override"`  // own levels instead of those of a rule or of its kind
	Warn       *float64 `json:"warn"`      // levels in use; null = never reached
	Crit       *float64 `json:"crit"`
	// The rules in force, if any.
	DisabledRule *int64 `json:"disabled_rule"`
	LevelRule    *int64 `json:"level_rule"`

	State     string    `json:"state"`
	Value     *float64  `json:"value"`
	Summary   string    `json:"summary"`
	ChangedAt time.Time `json:"changed_at"`

	attempt, attempts int
	notified          string // the last state people were told about
}

// ServiceSetting is a change made by a person; warn and crit count only with override.
type ServiceSetting struct {
	Key      string   `json:"key"`
	Phase    string   `json:"phase"` // new forgets the decision: a service that is no longer found goes away
	Override bool     `json:"override"`
	Warn     *float64 `json:"warn"`
	Crit     *float64 `json:"crit"`
}

type Threshold struct {
	Kind     string   `json:"kind"`
	Warn     *float64 `json:"warn"`
	Crit     *float64 `json:"crit"`
	Attempts int      `json:"attempts"`
}

type ServicePoint struct {
	At    time.Time `json:"at"`
	Value *float64  `json:"value"`
}

// measure is a service as one snapshot shows it. Without a fixed state, the levels decide.
type measure struct {
	key, kind, name, summary, state string
	value                           *float64
	skip                            bool // not proposed: an idle unit or a link that is down may well be meant so
}

func fmtSize(n int64) string {
	v, units := float64(n), []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	i := 0
	for ; v >= 1024 && i < len(units)-1; i++ {
		v /= 1024
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

func ptr[T any](v T) *T { return &v }

func measures(snap *Snapshot) []measure {
	if !snap.Reachable {
		return nil
	}
	var out []measure
	pct := func(key, kind, name string, v *float64, detail string) {
		if v != nil {
			out = append(out, measure{key: key, kind: kind, name: name, value: v, summary: fmt.Sprintf("%.1f%%", *v) + detail})
		}
	}
	pct("cpu", "cpu", "CPU", snap.CPUPct, " used")
	if snap.Load1 != nil && snap.NumCPU > 0 {
		v := round2(*snap.Load1 / float64(snap.NumCPU))
		out = append(out, measure{key: "load", kind: "load", name: "Load", value: &v,
			summary: fmt.Sprintf("%.2f per core (%.2f on %d)", v, *snap.Load1, snap.NumCPU)})
	}
	mem := " used"
	if snap.MemUsedBytes != nil && snap.MemTotalBytes != nil {
		mem = " · " + fmtSize(*snap.MemUsedBytes) + " of " + fmtSize(*snap.MemTotalBytes)
	}
	pct("mem", "mem", "Memory", snap.MemPct, mem)
	pct("swap", "swap", "Swap", snap.SwapPct, " used")
	for _, fs := range snap.Filesystems {
		pct("disk:"+fs.Mount, "disk", "Disk "+fs.Mount, &fs.Pct, " · "+fmtSize(fs.UsedBytes)+" of "+fmtSize(fs.TotalBytes))
		pct("inode:"+fs.Mount, "inode", "Inodes "+fs.Mount, fs.InodePct, " used")
	}
	for _, d := range snap.DiskIO {
		m := measure{key: "io:" + d.Name, kind: "io", name: "Disk I/O " + d.Name, value: d.BusyPct, summary: "waiting for the next report"}
		if d.BusyPct != nil && d.ReadBps != nil && d.WriteBps != nil {
			m.summary = fmt.Sprintf("%.1f%% busy · read %s/s · write %s/s", *d.BusyPct, fmtSize(int64(*d.ReadBps)), fmtSize(int64(*d.WriteBps)))
		} else {
			m.state = StateOK
		}
		out = append(out, m)
	}
	for _, n := range snap.Interfaces {
		m := measure{key: "net:" + n.Name, kind: "net", name: "Network " + n.Name, skip: !n.Up, summary: "up"}
		if n.RxBps != nil && n.TxBps != nil {
			m.value = ptr(round2(max(*n.RxBps, *n.TxBps) * 8 / 1e6))
			m.summary = fmt.Sprintf("in %.2f · out %.2f Mbit/s", *n.RxBps*8/1e6, *n.TxBps*8/1e6)
		} else {
			m.state = StateOK
		}
		if !n.Up {
			m.state, m.summary = StateCrit, "the link is down"
		}
		out = append(out, m)
	}
	if len(snap.SystemdUnits) > 0 {
		var failed []string
		for _, u := range snap.SystemdUnits {
			m := measure{key: "unit:" + u.Name, kind: "unit", name: u.Name, state: StateCrit, skip: u.Active != "active",
				summary: strings.TrimSpace(u.Active + " " + u.Sub)}
			switch u.Active {
			case "active", "activating", "reloading":
				m.state = StateOK
			case "failed":
				failed = append(failed, u.Name)
			}
			out = append(out, m)
		}
		m := measure{key: "units", kind: "units", name: "Systemd services", value: ptr(float64(len(failed))), summary: "none failed"}
		if len(failed) > 0 {
			m.summary = clip(fmt.Sprintf("%d failed: %s", len(failed), strings.Join(failed, ", ")), 300)
		}
		out = append(out, m)
	}
	seen := map[int]bool{}
	for _, p := range snap.ListeningPorts {
		if seen[p.Port] { // the same port on IPv4 and IPv6
			continue
		}
		seen[p.Port] = true
		m := measure{key: fmt.Sprintf("port:%d", p.Port), kind: "port", name: fmt.Sprintf("TCP port %d", p.Port), state: StateOK, summary: "listening"}
		if p.Process != "" {
			m.summary += " · " + p.Process
		}
		out = append(out, m)
	}
	for _, c := range snap.Containers {
		m := measure{key: "container:" + c.Name, kind: "container", name: c.Name, state: StateCrit, skip: c.State != "running", summary: c.Status}
		if c.State == "running" && !strings.Contains(c.Status, "(unhealthy)") {
			m.state = StateOK
		} else if c.State == "paused" {
			m.state = StateWarn
		}
		if m.summary == "" {
			m.summary = c.State
		}
		out = append(out, m)
	}
	for _, r := range snap.Raids {
		out = append(out, measure{key: "raid:" + r.Name, kind: "raid", name: "RAID " + r.Name, state: r.State, summary: r.Summary})
	}
	for _, d := range snap.DiskHealth {
		m := measure{key: "smart:" + d.Name, kind: "smart", name: "Health of " + d.Name, state: StateOK, summary: "healthy"}
		temp := measure{key: "temp:" + d.Name, kind: "temp", name: "Temperature of " + d.Name, value: d.TempC}
		switch d.Health {
		case "standby":
			m.summary, temp.summary, temp.state = "asleep", "asleep", StateOK
		case "failed":
			m.state, m.summary = StateCrit, "the disk reports that it is failing"
		}
		if d.Model != "" {
			m.summary += " · " + d.Model
		}
		out = append(out, m)
		if d.TempC != nil {
			temp.summary = fmt.Sprintf("%.0f °C", *d.TempC)
		}
		if temp.summary != "" {
			out = append(out, temp)
		}
	}
	for _, d := range snap.Databases {
		engine := map[string]string{agentapi.PostgreSQL: "PostgreSQL", agentapi.MySQL: "MySQL"}[d.Engine]
		if strings.Contains(d.Text, "MariaDB") {
			engine = "MariaDB"
		}
		m := measure{key: "db:" + d.Name, kind: "db", name: "Database " + d.Name, state: StateOK, summary: engine + " " + d.Text}
		if d.Lag == "denied" {
			m.summary += " · the user may not read the replication state"
		}
		if !d.Up {
			m.state, m.summary = StateCrit, d.Text
		}
		out = append(out, m)
		if d.Up && d.MaxConns > 0 {
			out = append(out, measure{key: "dbconn:" + d.Name, kind: "dbconn", name: "Connections of " + d.Name,
				value: ptr(round2(100 * float64(d.Conns) / float64(d.MaxConns))), summary: fmt.Sprintf("%d of %d", d.Conns, d.MaxConns)})
		}
		lag := measure{key: "dblag:" + d.Name, kind: "dblag", name: "Replication of " + d.Name}
		if n, err := strconv.ParseFloat(d.Lag, 64); err == nil {
			lag.value, lag.summary = &n, fmt.Sprintf("%.0f s behind", n)
			out = append(out, lag)
		} else if d.Lag == "stopped" {
			lag.state, lag.summary = StateCrit, "replication is stopped"
			out = append(out, lag)
		}
	}
	return out
}

// kindModule is the module of the agent that a kind of service comes from.
var kindModule = map[string]string{"unit": agentapi.Systemd, "units": agentapi.Systemd, "port": agentapi.Ports, "container": agentapi.Docker,
	"raid": agentapi.Raid, "smart": agentapi.Smart, "temp": agentapi.Smart}

// switchedOff tells whether a kind of service is missing because a person turned its module off.
func switchedOff(kind string, snap *Snapshot) bool {
	m := kindModule[kind]
	return m != "" && snap.Modules != nil && !slices.Contains(snap.Modules, m)
}

// databaseDown tells whether a service belongs to a database that does not answer: that is one problem, not three.
func databaseDown(key string, snap *Snapshot) bool {
	kind, name, _ := strings.Cut(key, ":")
	return (kind == "dbconn" || kind == "dblag") && slices.ContainsFunc(snap.Databases, func(d DatabaseStatus) bool { return d.Name == name && !d.Up })
}

// serviceValues is what the history keeps of a snapshot.
func serviceValues(snap *Snapshot) map[string]float64 {
	out := map[string]float64{}
	for _, m := range measures(snap) {
		if m.value != nil {
			out[m.key] = *m.value
		}
	}
	return out
}

func levelState(v float64, warn, crit *float64) string {
	switch {
	case crit != nil && v >= *crit:
		return StateCrit
	case warn != nil && v >= *warn:
		return StateWarn
	}
	return StateOK
}

// missing is the state of a monitored service that the snapshot no longer shows.
func missing(kind string, seen map[string]bool) (state, summary string) {
	if seen[kind] { // others of its kind are there: this one is really gone
		switch kind {
		case "disk":
			return StateCrit, "not mounted"
		case "net":
			return StateCrit, "the interface is gone"
		case "unit":
			return StateCrit, "the unit is not loaded"
		case "port":
			return StateCrit, "nothing is listening"
		case "container":
			return StateCrit, "the container is gone"
		case "raid", "smart":
			return StateCrit, "no longer found"
		}
	}
	if kind == "dblag" && seen["db"] {
		return StateWarn, "no longer a replica"
	}
	return StateUnknown, "no data in the last report"
}

// step moves a service to the state just seen, and tells whether to notify it: a problem only after enough reports in a
// row, a recovery at once and only if the problem was notified.
func (v *Service) step(raw string, now time.Time) (notify bool) {
	if raw != v.State {
		v.State, v.ChangedAt = raw, now
	}
	if raw == v.notified {
		v.attempt = 0
		return false
	}
	if v.attempt++; raw != StateOK && v.attempt < v.attempts {
		return false
	}
	notify = raw != StateOK || v.notified != StatePending
	v.notified, v.attempt = raw, 0
	return notify
}

const serviceSelect = `
SELECT target_id, target_name, key, kind, name, phase, vanished, monitored, override, warn, crit, disabled_rule, level_rule,
       state, value, summary, changed_at, attempt, attempts, notified
FROM monitor_service_view`

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func queryServices(ctx context.Context, q querier, where string, args ...any) ([]Service, error) {
	rows, err := q.Query(ctx, serviceSelect+where, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (v Service, err error) {
		err = row.Scan(&v.TargetID, &v.TargetName, &v.Key, &v.Kind, &v.Name, &v.Phase, &v.Vanished, &v.Monitored, &v.Override, &v.Warn, &v.Crit,
			&v.DisabledRule, &v.LevelRule, &v.State, &v.Value, &v.Summary, &v.ChangedAt, &v.attempt, &v.attempts, &v.notified)
		return
	})
	if list == nil {
		list = []Service{}
	}
	return list, err
}

// Problems lists the monitored services that are not well, the worst first.
func (s *Store) Problems(ctx context.Context) ([]Service, error) {
	return queryServices(ctx, s.db, ` WHERE target_enabled AND monitored AND state IN ('warn', 'crit', 'unknown')
		ORDER BY array_position(ARRAY['crit', 'warn', 'unknown'], state), changed_at DESC`)
}

// ListServices gives the services of a target, the new and the disabled ones included.
func (s *Store) ListServices(ctx context.Context, targetID int64) ([]Service, error) {
	return queryServices(ctx, s.db, ` WHERE target_id = $1 ORDER BY key`, targetID)
}

// UpdateServices brings the services of a target up to date with a snapshot and returns those whose new state is to be notified.
func (s *Store) UpdateServices(ctx context.Context, targetID int64, snap *Snapshot, errMsg string, now time.Time) ([]Service, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// The lock keeps two polls of the same target from counting the same change twice.
	var name string
	if err := tx.QueryRow(ctx, `SELECT name FROM monitor_targets WHERE id = $1 FOR UPDATE`, targetID).Scan(&name); err != nil {
		return nil, mapErr(err)
	}
	host := measure{key: "host", kind: "host", name: "Host", state: StateOK, summary: "reachable"}
	if !snap.Reachable {
		host.state, host.summary = StateCrit, clip(errMsg, 300)
	}
	all := append([]measure{host}, measures(snap)...)
	var keys, kindsFound, names []string
	for _, m := range all {
		if !m.skip {
			keys, kindsFound, names = append(keys, m.key), append(kindsFound, m.kind), append(names, m.name)
		}
	}
	// The databases are there because somebody added them: their replication needs no review.
	if _, err := tx.Exec(ctx, `INSERT INTO monitor_services (target_id, key, kind, name, phase, changed_at)
		SELECT $1, key, kind, name, CASE WHEN kind IN ('host', 'dblag') THEN 'monitored' ELSE 'new' END, $5
		FROM unnest($2::text[], $3::text[], $4::text[]) AS f (key, kind, name) ON CONFLICT DO NOTHING`, targetID, keys, kindsFound, names, now); err != nil {
		return nil, mapErr(err)
	}
	list, err := queryServices(ctx, tx, ` WHERE target_id = $1`, targetID)
	if err != nil {
		return nil, err
	}
	stored := map[string]*Service{}
	for i := range list {
		stored[list[i].Key] = &list[i]
	}

	found, kinds := map[string]bool{}, map[string]bool{}
	var changed []Service
	var batch pgx.Batch
	apply := func(v *Service, m measure) {
		raw := m.state
		if raw == "" && m.value != nil {
			raw = levelState(*m.value, v.Warn, v.Crit)
		}
		v.Value, v.Summary = m.value, m.summary
		switch {
		case v.Monitored:
			if v.step(raw, now) {
				changed = append(changed, *v)
			}
		case v.Phase == PhaseNew && v.DisabledRule == nil: // shown to whoever reviews it, never notified
			v.State, v.notified, v.attempt = raw, StatePending, 0
		default:
			v.State, v.notified, v.attempt = StatePending, StatePending, 0
		}
		batch.Queue(`UPDATE monitor_services SET vanished=$3, state=$4, attempt=$5, value=$6, summary=$7, changed_at=$8, notified=$9 WHERE target_id=$1 AND key=$2`,
			targetID, v.Key, v.Vanished, v.State, v.attempt, v.Value, v.Summary, v.ChangedAt, v.notified)
	}
	for _, m := range all {
		v := stored[m.key]
		if v != nil && v.Phase == PhaseNew && m.skip {
			continue // deleted below
		}
		found[m.key], kinds[m.kind] = true, true
		if v != nil {
			v.Vanished = false
			apply(v, m)
		}
	}
	if snap.Reachable { // while the host is down its services keep their last state
		for key, v := range stored {
			switch {
			case found[key]:
			case databaseDown(key, snap): // keeps its last state
			case v.Phase == PhaseNew:
				batch.Queue(`DELETE FROM monitor_services WHERE target_id = $1 AND key = $2`, targetID, key)
			case switchedOff(v.Kind, snap): // paused, and nobody needs to be told
				v.State, v.attempt, v.Value, v.Summary = StatePending, 0, nil, "its module is off on the agent"
				batch.Queue(`UPDATE monitor_services SET state=$3, notified=$3, attempt=0, value=NULL, summary=$4 WHERE target_id=$1 AND key=$2`,
					targetID, key, v.State, v.Summary)
			default:
				v.Vanished = kinds[v.Kind] || (v.Kind == "dblag" && kinds["db"]) // else that part of the report is missing, which proves nothing
				state, summary := missing(v.Kind, kinds)
				apply(v, measure{state: state, summary: summary})
			}
		}
	}
	if err := tx.SendBatch(ctx, &batch).Close(); err != nil {
		return nil, mapErr(err)
	}
	return changed, tx.Commit(ctx)
}

func validLevels(warn, crit *float64) error {
	if (warn != nil && *warn < 0) || (crit != nil && *crit < 0) {
		return invalid("levels cannot be negative")
	}
	if warn != nil && crit != nil && *warn > *crit {
		return invalid("the warning level must not be above the critical one")
	}
	return nil
}

// SetServices decides what is monitored on a target, and with which levels.
func (s *Store) SetServices(ctx context.Context, targetID int64, settings []ServiceSetting) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Same order as UpdateServices: the target first, so the two never wait for each other.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM monitor_targets WHERE id = $1 FOR UPDATE`, targetID); err != nil {
		return err
	}
	for _, in := range settings {
		if !in.Override {
			in.Warn, in.Crit = nil, nil
		}
		if err := validLevels(in.Warn, in.Crit); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE monitor_services SET phase=$3, override=$4, warn=$5, crit=$6, attempt=0,
				state = CASE WHEN phase = $3 THEN state ELSE 'pending' END,
				notified = CASE WHEN phase = $3 THEN notified ELSE 'pending' END,
				changed_at = CASE WHEN phase = $3 THEN changed_at ELSE now() END
			WHERE target_id=$1 AND key=$2`, targetID, in.Key, in.Phase, in.Override, in.Warn, in.Crit)
		if err != nil {
			return mapErr(err)
		}
		if tag.RowsAffected() == 0 {
			return invalid("unknown service %q", in.Key)
		}
	}
	return tx.Commit(ctx)
}

// AcceptServices monitors every new service of a target and, if asked, forgets the vanished ones.
func (s *Store) AcceptServices(ctx context.Context, targetID int64, forgetVanished bool) (added, removed int64, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM monitor_targets WHERE id = $1 FOR UPDATE`, targetID); err != nil {
		return 0, 0, err
	}
	if forgetVanished {
		tag, err := tx.Exec(ctx, `DELETE FROM monitor_services WHERE target_id = $1 AND phase = 'monitored' AND vanished`, targetID)
		if err != nil {
			return 0, 0, err
		}
		removed = tag.RowsAffected()
	}
	// Those that a rule disables stay new: they come up for review if the rule goes.
	tag, err := tx.Exec(ctx, `UPDATE monitor_services s SET phase = 'monitored', state = 'pending', notified = 'pending', attempt = 0, changed_at = now()
		FROM monitor_service_view v
		WHERE s.target_id = $1 AND v.target_id = s.target_id AND v.key = s.key AND v.phase = 'new' AND v.disabled_rule IS NULL`, targetID)
	if err != nil {
		return 0, 0, err
	}
	return tag.RowsAffected(), removed, tx.Commit(ctx)
}

func listThresholds(ctx context.Context, q querier) (map[string]Threshold, error) {
	rows, err := q.Query(ctx, `SELECT kind, warn, crit, attempts FROM monitor_thresholds`)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Threshold])
	out := map[string]Threshold{}
	for _, d := range list {
		out[d.Kind] = d
	}
	return out, err
}

func (s *Store) Thresholds(ctx context.Context) ([]Threshold, error) {
	m, err := listThresholds(ctx, s.db)
	return slices.SortedFunc(maps.Values(m), func(a, b Threshold) int { return strings.Compare(a.Kind, b.Kind) }), err
}

func (s *Store) SetThreshold(ctx context.Context, d Threshold) error {
	if err := validLevels(d.Warn, d.Crit); err != nil {
		return err
	}
	tag, err := s.db.Exec(ctx, `UPDATE monitor_thresholds SET warn=$2, crit=$3, attempts=$4 WHERE kind=$1`, d.Kind, d.Warn, d.Crit, d.Attempts)
	if err == nil && tag.RowsAffected() == 0 {
		return invalid("unknown kind of service")
	}
	return mapErr(err)
}

// ServiceHistory gives the values of one service, thinned out to about maxPoints; the highest value of each slot is kept.
func (s *Store) ServiceHistory(ctx context.Context, targetID int64, key string, since time.Time, maxPoints int) ([]ServicePoint, error) {
	slot := max(1, time.Since(since).Seconds()/float64(maxPoints))
	rows, err := s.db.Query(ctx, `SELECT max(collected_at), max((services->>$2)::float8) FROM metric_samples
		WHERE target_id = $1 AND collected_at >= $3 GROUP BY floor(extract(epoch FROM collected_at)::float8 / $4::float8) ORDER BY 1`,
		targetID, key, since, slot)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ServicePoint])
	if list == nil {
		list = []ServicePoint{}
	}
	return list, err
}
