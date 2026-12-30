package monitor

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

const agentTokenPrefix = "oga_"

// ErrAgentToken: the token of a report is not that of an agent target.
var ErrAgentToken = errors.New("invalid agent token")

// AgentConfig holds the address the agent uses to reach OpsGate: local, or the public HTTPS one.
type AgentConfig struct {
	URL     string   `json:"url"`
	Modules []string `json:"modules"` // nil: all
}

// reAgentURL keeps out everything a shell would interpret: the address ends up in the install command.
var reAgentURL = regexp.MustCompile(`^https?://([A-Za-z0-9.-]+|\[[0-9A-Fa-f:]+\])(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`)

// AgentInstallScript is public and the same for everyone; address and token are arguments of the command.
//
//go:embed agent_install.sh
var AgentInstallScript string

// A token made for a safe address says so: one that has travelled in clear may be known to others, and does not get
// the passwords of the databases even if the agent later calls over HTTPS.
const secureToken = "https."

// SecureAgent tells whether the agent installed on a target may be given passwords; before the first install command,
// whether the next one will be.
func (s *Store) SecureAgent(ctx context.Context, t *Target) (bool, error) {
	if !t.SecretSet {
		var cfg AgentConfig
		err := json.Unmarshal(t.Config, &cfg)
		return agentapi.SafeURL(cfg.URL), err
	}
	secret, err := s.TargetSecret(ctx, t.ID)
	return strings.HasPrefix(secret, secureToken), err
}

// AgentSettings is what the agent of a target must do.
func (s *Store) AgentSettings(ctx context.Context, t *Target) (agentapi.Config, error) {
	var cfg AgentConfig
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return agentapi.Config{}, err
	}
	if cfg.Modules == nil {
		cfg.Modules = agentapi.Modules
	}
	out := agentapi.Config{IntervalSec: t.IntervalSec, Modules: cfg.Modules}
	secure, err := s.SecureAgent(ctx, t)
	if err != nil {
		return out, err
	}
	if t.AgentUpdate {
		out.Update = agentapi.Version
	}
	out.Databases, err = s.agentDatabases(ctx, t.ID, secure)
	return out, err
}

// AgentCommand gives an agent target a new token, which replaces the previous one, and the command that installs it.
// With containers, whoever runs the command lets OpsGate manage the Docker containers of that host.
func (s *Store) AgentCommand(ctx context.Context, id int64, containers bool) (string, error) {
	t, err := s.GetTarget(ctx, id)
	if err != nil {
		return "", err
	}
	if t.Kind != KindAgent {
		return "", invalid("this target does not use the agent")
	}
	var cfg AgentConfig
	if err := json.Unmarshal(t.Config, &cfg); err != nil {
		return "", err
	}
	if cfg.URL == "" { // a host that was monitored over SSH
		return "", invalid("set the OpsGate address of this host first")
	}
	extra := ""
	if containers {
		if t.HostID == nil {
			return "", invalid("link %q to a host of the inventory first: its containers are shown and allowed under that host", t.Name)
		}
		if !agentapi.ContainersURL(cfg.URL) {
			return "", invalid("managing containers needs an https address of OpsGate, or its private IP address over http (local network or VPN)")
		}
		extra = " containers"
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	if agentapi.SafeURL(cfg.URL) {
		secret = secureToken + secret
	}
	sealed, err := s.sealSecret(secret)
	if err != nil {
		return "", err
	}
	if _, err := s.db.Exec(ctx, `UPDATE monitor_targets SET secret = $2 WHERE id = $1`, id, sealed); err != nil {
		return "", mapErr(err)
	}
	return fmt.Sprintf("curl -fsSL '%s/api/agent/install.sh' | sudo sh -s -- '%s' '%s%d_%s'%s", cfg.URL, cfg.URL, agentTokenPrefix, id, secret, extra), nil
}

// AgentTarget finds the target a report token belongs to.
func (s *Store) AgentTarget(ctx context.Context, token string) (*Target, error) {
	rest, ok := strings.CutPrefix(token, agentTokenPrefix)
	idText, secret, ok2 := strings.Cut(rest, "_")
	id, err := strconv.ParseInt(idText, 10, 64)
	if !ok || !ok2 || err != nil {
		return nil, ErrAgentToken
	}
	t, err := s.GetTarget(ctx, id)
	if errors.Is(err, ErrNotFound) || (err == nil && (t.Kind != KindAgent || !t.SecretSet)) {
		return nil, ErrAgentToken
	}
	if err != nil {
		return nil, err
	}
	want, err := s.TargetSecret(ctx, id)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(want), []byte(secret)) != 1 {
		return nil, ErrAgentToken
	}
	return t, nil
}

// firstUpdater is the first version of the agent that can replace itself.
const firstUpdater = "3"

// RequestAgentUpdate has the agent of a target move to the version that comes with this OpsGate. The agent itself
// checks the signature.
func (s *Store) RequestAgentUpdate(ctx context.Context, t *Target) error {
	if t.Kind != KindAgent || t.LastSnapshot == nil {
		return invalid("%q has no agent yet", t.Name)
	}
	v := t.LastSnapshot.AgentVersion
	if agentapi.Newer(firstUpdater, v) {
		return invalid("the agent of %q is too old to update itself: run a new install command on it", t.Name)
	}
	if !agentapi.Newer(agentapi.Version, v) {
		return invalid("the agent of %q is up to date", t.Name)
	}
	_, err := s.db.Exec(ctx, `UPDATE monitor_targets SET agent_update = TRUE, agent_update_error = '' WHERE id = $1`, t.ID)
	return err
}

// agentUpdateResult closes a requested update once the agent runs the new version or says what went wrong.
func (s *Store) agentUpdateResult(ctx context.Context, t *Target, report string) error {
	about := splitSections(report)["AGENT"]
	version, _ := parseAgent(about)
	_, failure, _ := strings.Cut(about, "\nupdate-error ")
	if !t.AgentUpdate || (failure == "" && agentapi.Newer(agentapi.Version, version)) {
		return nil
	}
	t.AgentUpdate = false
	_, err := s.db.Exec(ctx, `UPDATE monitor_targets SET agent_update = FALSE, agent_update_error = $2 WHERE id = $1`, t.ID, clip(strings.TrimSpace(failure), 300))
	return err
}

// Ingest stores one report of an agent.
func (r *Runner) Ingest(ctx context.Context, t *Target, report string) error {
	now := time.Now().UTC()
	if err := r.Store.agentUpdateResult(ctx, t, report); err != nil {
		return err
	}
	// A report right after another adds nothing, and a looping agent must not fill the database.
	// One that has just been updated is let in, so that its new version shows at once.
	version, _ := parseAgent(splitSections(report)["AGENT"])
	updated := t.LastSnapshot != nil && t.LastSnapshot.AgentVersion != version
	if !t.Enabled || (!updated && t.LastStatus == "ok" && t.LastCollectedAt != nil && now.Sub(*t.LastCollectedAt) < 10*time.Second) {
		return nil
	}
	if !strings.Contains(report, "===CPU2===") {
		return invalid("this is not an agent report")
	}
	key := fmt.Sprintf("target:%d", t.ID)
	if !r.tryLock(key) {
		return nil
	}
	defer r.unlock(key)
	prev, _ := r.Store.LatestSample(ctx, t.ID)
	_, err := r.record(ctx, t.ID, parseReport(report, prev, now), "", now)
	return err
}

// silent tells whether an agent has missed three reports; then it counts as one failed poll per interval.
func (r *Runner) silent(t *Target, now time.Time) bool {
	if t.LastCollectedAt == nil { // not installed yet
		return false
	}
	limit := time.Duration(t.IntervalSec) * time.Second
	if t.LastStatus == "ok" {
		limit *= 3
	}
	// After a restart of OpsGate the agents get the time to report again.
	return now.Sub(*t.LastCollectedAt) >= limit && now.Sub(r.started) >= limit
}

func (r *Runner) recordSilence(ctx context.Context, id int64) error {
	now := time.Now().UTC()
	t, err := r.Store.GetTarget(ctx, id)
	if err != nil || !r.silent(t, now) {
		return err
	}
	msg := "no report from the agent"
	if t.LastSnapshot != nil {
		msg += " since " + t.LastSnapshot.CollectedAt.Format("2006-01-02 15:04 MST")
	}
	_, err = r.record(ctx, id, &Snapshot{CollectedAt: now}, msg, now)
	return err
}
