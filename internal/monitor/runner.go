package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
)

const defaultSampleRetention = 30 * 24 * time.Hour

type Runner struct {
	Store *Store
	Audit *audit.Log
	Log   *slog.Logger

	mu         sync.Mutex
	inProgress map[string]bool
	lastPrune  time.Time
	started    time.Time
}

func NewRunner(store *Store, aud *audit.Log, log *slog.Logger) *Runner {
	return &Runner{
		Store:      store,
		Audit:      aud,
		Log:        log,
		inProgress: make(map[string]bool),
		started:    time.Now(),
	}
}

func (r *Runner) tryLock(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inProgress[key] {
		return false
	}
	r.inProgress[key] = true
	return true
}

func (r *Runner) unlock(key string) {
	r.mu.Lock()
	delete(r.inProgress, key)
	r.mu.Unlock()
}

// StartScheduler polls enabled targets and service checks according to their intervals
// and prunes old metric samples daily. Stops cleanly when ctx is cancelled.
func (r *Runner) StartScheduler(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				r.tick(ctx, now)
			}
		}
	}()
}

func (r *Runner) tick(ctx context.Context, now time.Time) {
	if r.lastPrune.IsZero() || now.Sub(r.lastPrune) >= 6*time.Hour {
		r.lastPrune = now
		if err := r.Store.PruneOldSamples(ctx, now.Add(-defaultSampleRetention)); err != nil && r.Log != nil {
			r.Log.Warn("monitor prune failed", "error", err)
		}
	}

	sem := make(chan struct{}, 6)
	targets, err := r.Store.ListTargets(ctx)
	if err == nil {
		for _, t := range targets {
			if !t.Enabled {
				continue
			}
			if t.Kind == KindAgent {
				if !r.silent(&t, now) {
					continue
				}
			} else if t.LastCollectedAt != nil && now.Sub(*t.LastCollectedAt) < time.Duration(t.IntervalSec)*time.Second {
				continue
			}
			tid := t.ID
			key := fmt.Sprintf("target:%d", tid)
			if !r.tryLock(key) {
				continue
			}
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; r.unlock(key) }()
				pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				poll := func() error { _, _, err := r.PollTarget(pctx, tid); return err }
				if t.Kind == KindAgent {
					poll = func() error { return r.recordSilence(pctx, tid) }
				}
				if err := poll(); err != nil && r.Log != nil {
					r.Log.Debug("monitor poll error", "target_id", tid, "error", err)
				}
			}()
		}
	}

	checks, err := r.Store.ListChecks(ctx)
	if err == nil {
		for _, chk := range checks {
			if !chk.Enabled {
				continue
			}
			if chk.LastCheckedAt != nil && now.Sub(*chk.LastCheckedAt) < time.Duration(chk.IntervalSec)*time.Second {
				continue
			}
			cid := chk.ID
			key := fmt.Sprintf("check:%d", cid)
			if !r.tryLock(key) {
				continue
			}
			sem <- struct{}{}
			go func() {
				defer func() { <-sem; r.unlock(key) }()
				pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				if _, err := r.RunCheck(pctx, cid); err != nil && r.Log != nil {
					r.Log.Debug("monitor check error", "check_id", cid, "error", err)
				}
			}()
		}
	}
}

// PollTarget collects one sample from targetID, persists it, and evaluates matching alert rules.
func (r *Runner) PollTarget(ctx context.Context, targetID int64) (*Target, *Snapshot, error) {
	t, err := r.Store.GetTarget(ctx, targetID)
	if err != nil {
		return nil, nil, err
	}
	if t.Kind == KindAgent {
		return nil, nil, invalid("the agent sends its own data: there is nothing to poll")
	}
	prev, _ := r.Store.LatestSample(ctx, targetID)
	now := time.Now().UTC()

	var snap *Snapshot
	var collectErr error

	switch t.Kind {
	case KindSNMP:
		var cfg SNMPTargetConfig
		_ = json.Unmarshal(t.Config, &cfg)
		comm, serr := r.Store.TargetSecret(ctx, targetID)
		if serr != nil {
			collectErr = serr
		} else {
			snap, collectErr = collectSNMP(ctx, t.Address, t.Port, cfg, comm, prev, now)
		}

	case KindNodeExporter:
		var cfg NodeExporterConfig
		_ = json.Unmarshal(t.Config, &cfg)
		sec, serr := r.Store.TargetSecret(ctx, targetID)
		if serr != nil {
			collectErr = serr
		} else {
			snap, collectErr = collectNodeExporter(ctx, cfg, sec, prev, now)
		}

	default:
		collectErr = fmt.Errorf("unsupported target kind %q", t.Kind)
	}

	errMsg := ""
	if collectErr != nil {
		errMsg = collectErr.Error()
		snap = &Snapshot{CollectedAt: now, Reachable: false}
	}

	updated, err := r.record(ctx, targetID, snap, errMsg, now)
	return updated, snap, err
}

// record stores a snapshot, updates the services of the target and sends the alerts.
func (r *Runner) record(ctx context.Context, targetID int64, snap *Snapshot, errMsg string, now time.Time) (*Target, error) {
	if _, err := r.Store.RecordSample(ctx, targetID, snap, errMsg); err != nil {
		return nil, err
	}
	changed, err := r.Store.UpdateServices(ctx, targetID, snap, errMsg, now)
	if err != nil {
		return nil, err
	}
	r.notifyServices(ctx, changed, now)
	updated, err := r.Store.GetTarget(ctx, targetID)
	if err != nil {
		return nil, err
	}
	r.evaluateTargetRules(ctx, updated, snap, errMsg, now)
	return updated, nil
}

// Reevaluate applies new choices and levels to the last snapshot, without waiting for the next one.
func (r *Runner) Reevaluate(ctx context.Context, t *Target) error {
	if t.LastSnapshot == nil || t.LastStatus != "ok" {
		return nil
	}
	now := time.Now().UTC()
	changed, err := r.Store.UpdateServices(ctx, t.ID, t.LastSnapshot, "", now)
	r.notifyServices(ctx, changed, now)
	return err
}

// notifyServices records the state changes and tells the channels subscribed to alerts, in the background: an agent
// must not wait for a slow mail server.
// shortcut: a notification still on its way is lost if OpsGate stops; keep a queue in the database if that matters.
func (r *Runner) notifyServices(ctx context.Context, changed []Service, now time.Time) {
	if len(changed) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	go func() {
		defer cancel()
		for _, v := range changed {
			ev := AlertEvent{RuleName: v.Name, TargetID: &v.TargetID, TargetName: v.TargetName, Metric: v.Kind, Severity: "warning",
				Status: "firing", Value: v.Value, Threshold: v.Warn, Message: fmt.Sprintf("%s · %s: %s", v.TargetName, v.Name, v.Summary)}
			switch v.State {
			case StateCrit:
				ev.Severity, ev.Threshold = "critical", v.Crit
			case StateOK:
				ev.Severity, ev.Status = "info", "resolved"
			}
			r.sendAlert(ctx, ev, now)
		}
	}()
}

func (r *Runner) sendAlert(ctx context.Context, ev AlertEvent, now time.Time) {
	title := ev.RuleName
	if ev.TargetName != "" {
		title = ev.TargetName + " · " + title
	}
	ev.Deliveries = r.deliver(ctx, notificationPayload{
		Event: "alert." + ev.Status, RuleName: title, Severity: ev.Severity, Status: ev.Status, Metric: ev.Metric,
		TargetName: ev.TargetName, CheckName: ev.CheckName, Value: ev.Value, Threshold: ev.Threshold, Message: ev.Message, Timestamp: now,
	}, func(ch *AlertChannel) bool { return slices.Contains(ch.Events, EventAlert) })
	if _, err := r.Store.RecordAlertEvent(ctx, ev); err != nil && r.Log != nil {
		r.Log.Warn("alert event not recorded", "error", err)
	}
	if r.Audit != nil {
		action := "alert.fired"
		if ev.Status == "resolved" {
			action = "alert.resolved"
		}
		_ = r.Audit.Write(ctx, audit.Entry{Actor: "monitor", Action: action, Target: title, Outcome: audit.OutcomeOK,
			Detail: map[string]any{"metric": ev.Metric, "severity": ev.Severity, "message": ev.Message}})
	}
}

// RunCheck executes one service check, updates its status, and evaluates service_down alert rules.
func (r *Runner) RunCheck(ctx context.Context, checkID int64) (*ServiceCheck, error) {
	chk, err := r.Store.GetCheck(ctx, checkID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	status, latencyMs, msg := runCheckProbe(ctx, chk)
	updated, err := r.Store.UpdateCheckResult(ctx, checkID, status, latencyMs, msg, now)
	if err != nil {
		return nil, err
	}
	if !r.evaluateCheckRules(ctx, updated, now) && status != chk.LastStatus && !(chk.LastStatus == "" && status == "up") {
		ev := AlertEvent{RuleName: chk.Name, TargetID: chk.TargetID, TargetName: chk.TargetName, CheckID: &chk.ID, CheckName: chk.Name,
			Metric: MetricServiceDown, Severity: "critical", Status: "firing", Message: fmt.Sprintf("%s is down: %s", chk.Name, msg)}
		if status == "up" {
			ev.Severity, ev.Status, ev.Message = "info", "resolved", fmt.Sprintf("%s is up again: %s", chk.Name, msg)
		}
		r.sendAlert(context.WithoutCancel(ctx), ev, now)
	}
	return updated, nil
}

// TestChannel delivers a test notification to verify webhook/email settings.
func (r *Runner) TestChannel(ctx context.Context, channelID int64) error {
	ch, err := r.Store.GetChannel(ctx, channelID)
	if err != nil {
		return err
	}
	secret, err := r.Store.ChannelSecret(ctx, channelID)
	if err != nil {
		return err
	}
	return deliverNotification(ctx, ch, secret, notificationPayload{
		Event:     "test",
		RuleName:  "OpsGate test notification",
		Severity:  "info",
		Status:    "firing",
		Metric:    "test",
		Message:   fmt.Sprintf("Test notification from OpsGate to channel %q.", ch.Name),
		Timestamp: time.Now().UTC(),
	})
}

// --- Alert evaluation ---

func (r *Runner) evaluateTargetRules(ctx context.Context, t *Target, snap *Snapshot, errMsg string, now time.Time) {
	rules, err := r.Store.ListRules(ctx)
	if err != nil {
		return
	}
	states, err := r.Store.RuleStates(ctx, &t.ID, nil)
	if err != nil {
		return
	}
	for i := range rules {
		rule := &rules[i]
		if !rule.Enabled || rule.Metric == MetricServiceDown {
			continue
		}
		if rule.TargetID != nil && *rule.TargetID != t.ID {
			continue
		}
		var (
			breached bool
			hasVal   bool
			val      float64
			msg      string
		)
		if rule.Metric == MetricTargetDown {
			hasVal = true
			if !snap.Reachable {
				breached = true
				val = 1
				msg = fmt.Sprintf("Target %q (%s) is unreachable: %s", t.Name, t.Kind, errMsg)
			} else {
				val = 0
				msg = fmt.Sprintf("Target %q (%s) is reachable again", t.Name, t.Kind)
			}
		} else {
			if !snap.Reachable {
				continue
			}
			vPtr := extractMetric(snap, rule.Metric)
			if vPtr == nil {
				continue
			}
			hasVal = true
			val = *vPtr
			breached = compareThreshold(val, rule.Operator, rule.Threshold)
			if breached {
				msg = fmt.Sprintf("Target %q %s is %.2f (%s %.2f)", t.Name, rule.Metric, val, opSymbol(rule.Operator), rule.Threshold)
			} else {
				msg = fmt.Sprintf("Target %q %s recovered to %.2f (threshold %s %.2f)", t.Name, rule.Metric, val, opSymbol(rule.Operator), rule.Threshold)
			}
		}
		if hasVal {
			r.applyRuleTransition(ctx, rule, states[rule.ID], &t.ID, t.Name, nil, "", breached, &val, msg, now)
		}
	}
}

// evaluateCheckRules tells whether a custom rule covers the check, and so takes care of its alerts.
func (r *Runner) evaluateCheckRules(ctx context.Context, chk *ServiceCheck, now time.Time) (covered bool) {
	rules, err := r.Store.ListRules(ctx)
	if err != nil {
		return false
	}
	states, err := r.Store.RuleStates(ctx, nil, &chk.ID)
	if err != nil {
		return false
	}
	for i := range rules {
		rule := &rules[i]
		if !rule.Enabled || rule.Metric != MetricServiceDown {
			continue
		}
		if rule.CheckID != nil && *rule.CheckID != chk.ID {
			continue
		}
		covered = true
		breached := chk.LastStatus != "up"
		v := 0.0
		msg := fmt.Sprintf("Service check %q (%s) recovered: %s", chk.Name, chk.Kind, chk.LastMessage)
		if breached {
			v = 1.0
			msg = fmt.Sprintf("Service check %q (%s) is DOWN: %s", chk.Name, chk.Kind, chk.LastMessage)
		}
		r.applyRuleTransition(ctx, rule, states[rule.ID], chk.TargetID, chk.TargetName, &chk.ID, chk.Name, breached, &v, msg, now)
	}
	return covered
}

func (r *Runner) applyRuleTransition(
	ctx context.Context,
	rule *AlertRule, st RuleState,
	targetID *int64, targetName string,
	checkID *int64, checkName string,
	breached bool, val *float64, msg string, now time.Time,
) {
	save := func(state string, breaches int, firedAt, resolvedAt *time.Time) {
		about := targetID
		if checkID != nil {
			about = nil // the state is of the check, not of its host
		}
		if err := r.Store.UpdateRuleState(ctx, rule.ID, about, checkID, state, breaches, firedAt, resolvedAt); err != nil && r.Log != nil {
			r.Log.Warn("state of an alert rule not saved", "rule", rule.Name, "error", err)
		}
	}
	if breached {
		newCount := st.BreachCount + 1
		if !st.Firing && newCount < rule.Consecutive {
			save("ok", newCount, nil, nil)
			return
		}
		// Fire if transitioning from ok -> firing, OR if cooldown elapsed while still firing.
		shouldNotify := !st.Firing
		if !shouldNotify && rule.CooldownSec > 0 && st.LastFiredAt != nil && now.Sub(*st.LastFiredAt) >= time.Duration(rule.CooldownSec)*time.Second {
			shouldNotify = true
		}
		if !shouldNotify {
			save("firing", newCount, nil, nil)
			return
		}
		deliveries := r.dispatchAlert(ctx, rule, targetName, checkName, "firing", val, msg, now)
		save("firing", newCount, &now, nil)
		rid := rule.ID
		thr := rule.Threshold
		_, _ = r.Store.RecordAlertEvent(ctx, AlertEvent{
			RuleID:     &rid,
			RuleName:   rule.Name,
			TargetID:   targetID,
			TargetName: targetName,
			CheckID:    checkID,
			CheckName:  checkName,
			Metric:     rule.Metric,
			Severity:   rule.Severity,
			Status:     "firing",
			Value:      val,
			Threshold:  &thr,
			Message:    msg,
			Deliveries: deliveries,
		})
		if r.Audit != nil {
			_ = r.Audit.Write(ctx, audit.Entry{
				Actor:   "monitor",
				Action:  "alert.fired",
				Target:  rule.Name,
				Outcome: audit.OutcomeOK,
				Detail:  map[string]any{"metric": rule.Metric, "severity": rule.Severity, "message": msg},
			})
		}
		return
	}

	// Not breached: reset breach_count; if previously firing, emit resolved event.
	if st.Firing {
		deliveries := r.dispatchAlert(ctx, rule, targetName, checkName, "resolved", val, msg, now)
		save("ok", 0, nil, &now)
		rid := rule.ID
		thr := rule.Threshold
		_, _ = r.Store.RecordAlertEvent(ctx, AlertEvent{
			RuleID:     &rid,
			RuleName:   rule.Name,
			TargetID:   targetID,
			TargetName: targetName,
			CheckID:    checkID,
			CheckName:  checkName,
			Metric:     rule.Metric,
			Severity:   rule.Severity,
			Status:     "resolved",
			Value:      val,
			Threshold:  &thr,
			Message:    msg,
			Deliveries: deliveries,
		})
		if r.Audit != nil {
			_ = r.Audit.Write(ctx, audit.Entry{
				Actor:   "monitor",
				Action:  "alert.resolved",
				Target:  rule.Name,
				Outcome: audit.OutcomeOK,
				Detail:  map[string]any{"metric": rule.Metric, "message": msg},
			})
		}
	} else if st.BreachCount != 0 {
		save("ok", 0, nil, nil)
	}
}

func (r *Runner) dispatchAlert(
	ctx context.Context,
	rule *AlertRule,
	targetName, checkName, status string,
	val *float64, msg string, now time.Time,
) []DeliveryResult {
	allow := make(map[int64]bool, len(rule.ChannelIDs))
	for _, id := range rule.ChannelIDs {
		allow[id] = true
	}
	thr := rule.Threshold
	payload := notificationPayload{
		Event:      "alert." + status,
		RuleName:   rule.Name,
		Severity:   rule.Severity,
		Status:     status,
		Metric:     rule.Metric,
		TargetName: targetName,
		CheckName:  checkName,
		Value:      val,
		Threshold:  &thr,
		Message:    msg,
		Timestamp:  now,
	}

	return r.deliver(ctx, payload, func(ch *AlertChannel) bool { return len(allow) == 0 || allow[ch.ID] })
}

// deliver sends a notification to every enabled channel that wants it.
func (r *Runner) deliver(ctx context.Context, payload notificationPayload, want func(*AlertChannel) bool) []DeliveryResult {
	channels, err := r.Store.ListChannels(ctx)
	if err != nil {
		if r.Log != nil {
			r.Log.Warn("notification channels not read", "event", payload.Event, "error", err)
		}
		return nil
	}
	var results []DeliveryResult
	for i := range channels {
		ch := &channels[i]
		if !ch.Enabled || !want(ch) {
			continue
		}
		res := DeliveryResult{ChannelID: ch.ID, ChannelName: ch.Name, Kind: ch.Kind}
		secret, err := r.Store.ChannelSecret(ctx, ch.ID)
		if err == nil {
			dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err = deliverNotification(dctx, ch, secret, payload)
			cancel()
		}
		if err != nil {
			res.Error = err.Error()
			if r.Log != nil {
				r.Log.Warn("notification not delivered", "event", payload.Event, "channel", ch.Name, "error", err)
			}
		} else {
			res.OK = true
		}
		results = append(results, res)
	}
	return results
}

func extractMetric(snap *Snapshot, metric string) *float64 {
	switch metric {
	case MetricCPU:
		return snap.CPUPct
	case MetricMem:
		return snap.MemPct
	case MetricDisk:
		return snap.DiskPct
	case MetricLoad1:
		return snap.Load1
	case MetricNetRx:
		return snap.NetRxBps
	case MetricNetTx:
		return snap.NetTxBps
	default:
		return nil
	}
}

func compareThreshold(val float64, op string, thr float64) bool {
	switch op {
	case "gt":
		return val > thr
	case "gte":
		return val >= thr
	case "lt":
		return val < thr
	case "lte":
		return val <= thr
	case "eq":
		return val == thr
	default:
		return false
	}
}

func opSymbol(op string) string {
	switch op {
	case "gt":
		return ">"
	case "gte":
		return ">="
	case "lt":
		return "<"
	case "lte":
		return "<="
	case "eq":
		return "="
	default:
		return op
	}
}

// NotifyEvent dispatches a non-metric platform event (such as backup_failed or approval_pending)
// to every enabled notification channel subscribed to eventType.
func (r *Runner) NotifyEvent(ctx context.Context, eventType, title, severity, message string) {
	r.deliver(ctx, notificationPayload{
		Event:     eventType,
		RuleName:  title,
		Severity:  severity,
		Status:    eventType,
		Message:   message,
		Timestamp: time.Now().UTC(),
	}, func(ch *AlertChannel) bool { return slices.Contains(ch.Events, eventType) })
}
