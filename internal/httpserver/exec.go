package httpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/docker"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/runs"
	"github.com/FMDigitech/opsgate/internal/sshx"
	"github.com/FMDigitech/opsgate/internal/users"
	"golang.org/x/crypto/ssh"
)

const (
	maxExecHosts   = 100
	maxCommandLen  = 4096
	execParallel   = 16 // host contattati contemporaneamente
	defaultTimeout = 60
	maxTimeout     = 600
)

// connect apre la connessione SSH verso un host con la sua credenziale, fissando l'host key al primo uso.
func (s *Server) connect(ctx context.Context, r *http.Request, u *users.User, h *inventory.Host) (*ssh.Client, string, error) {
	if h.CredentialID == 0 {
		return nil, "", errors.New("assign an SSH credential to this host before connecting")
	}
	kind, secret, passphrase, credName, err := s.Creds.Material(ctx, h.CredentialID)
	if err != nil {
		return nil, "", err
	}
	t := sshx.Target{Addr: net.JoinHostPort(h.Address, strconv.Itoa(h.Port)), User: h.Username, Kind: kind, Secret: secret, Passphrase: passphrase}
	if h.HostKey != nil {
		t.KnownKey = *h.HostKey
	}
	t.Trust = func(fp string) error {
		pinned, err := s.Inventory.TrustHostKey(ctx, h.ID, fp)
		if err != nil {
			return err
		}
		if pinned {
			s.record(r, u, "host.hostkey_trusted", h.Name, audit.OutcomeOK, map[string]any{"fingerprint": fp})
			return nil
		}
		// un'altra richiesta l'ha fissata nel frattempo: deve coincidere
		cur, err := s.Inventory.GetHost(ctx, h.ID)
		if err != nil {
			return err
		}
		if cur.HostKey == nil || *cur.HostKey != fp {
			return sshx.ErrHostKeyChanged
		}
		return nil
	}
	c, err := sshx.Dial(ctx, t)
	return c, credName, err
}

type execResult struct {
	HostID     int64  `json:"host_id"`
	HostName   string `json:"host_name"`
	Status     string `json:"status"`
	ExitCode   *int   `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Truncated  bool   `json:"truncated"`
	Error      string `json:"error,omitempty"`
	DurationMS int    `json:"duration_ms"`
	// ApprovalID è valorizzato quando lo status è statusPending: il comando aspetta una persona.
	ApprovalID int64 `json:"approval_id,omitempty"`
}

// statusPending non è nel log dei comandi (command_runs): il comando non è ancora partito.
const statusPending = "pending_approval"

// isAdminManualUI reports whether an action was triggered manually in the web UI by an admin.
// AI chat ("chat") and MCP ("mcp:...") are never treated as manual UI.
func isAdminManualUI(u *users.User, via string) bool {
	return u != nil && u.Role == users.RoleAdmin && via == "ui"
}

// execOpts dice chi chiede l'esecuzione e con quali permessi.
type execOpts struct {
	via          string       // "ui" oppure "mcp:<nome token>", scritto nell'audit
	maxClass     policy.Class // classe più alta che il chiamante può eseguire o mettere in coda
	approvalID   int64        // != 0: una persona ha già approvato, si salta la coda
	approvedBy   string
	sudoPassword string // digitata da chi approva; mai salvata né scritta nei log
}

// canSupplySudoPassword verifies the command is a single, unchained `sudo <cmd>` invocation that
// will actually consume a password from stdin (no shell metacharacters, redirections, or flags that
// suppress password prompts like -n/-V/-h/-l). Prevents leaking the approver's sudo password to a
// chained command reading stdin (e.g. `sudo -n true; cat`).
func canSupplySudoPassword(command string) bool {
	trimmed := strings.TrimSpace(command)
	if !strings.HasPrefix(trimmed, "sudo ") {
		return false
	}
	if strings.ContainsAny(trimmed, ";&|<>`$\n\r(){}\x00") {
		return false
	}
	rest := strings.Fields(strings.TrimPrefix(trimmed, "sudo "))
	if len(rest) == 0 {
		return false
	}
	for _, tok := range rest {
		if tok == "--" {
			break
		}
		if !strings.HasPrefix(tok, "-") {
			break
		}
		switch tok {
		case "-n", "-V", "-h", "-l", "-k", "-K", "-v",
			"--non-interactive", "--version", "--help", "--list",
			"--reset-timestamp", "--remove-timestamp", "--validate":
			return false
		}
		// Combined short flags like -nE or -lS.
		if !strings.HasPrefix(tok, "--") && strings.ContainsAny(tok[1:], "nVhlkKv") {
			return false
		}
	}
	return true
}

func (s *Server) exec(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct {
		HostIDs        []int64 `json:"host_ids"`
		Command        string  `json:"command"`
		TimeoutSeconds int     `json:"timeout_seconds"`
	}
	if !decode(w, r, &req) {
		return
	}
	switch {
	case len(req.HostIDs) == 0 || len(req.HostIDs) > maxExecHosts:
		writeErr(w, 400, "host_ids must contain 1-"+strconv.Itoa(maxExecHosts)+" hosts")
		return
	case req.Command == "" || len(req.Command) > maxCommandLen:
		writeErr(w, 400, "command must be 1-"+strconv.Itoa(maxCommandLen)+" characters")
		return
	}
	if req.TimeoutSeconds == 0 {
		req.TimeoutSeconds = defaultTimeout
	}
	if req.TimeoutSeconds < 1 || req.TimeoutSeconds > maxTimeout {
		writeErr(w, 400, "timeout_seconds must be 1-"+strconv.Itoa(maxTimeout))
		return
	}

	timeout := time.Duration(req.TimeoutSeconds) * time.Second
	extendWriteDeadline(w, timeout)
	batch, class, results := s.execBatch(r, u, req.HostIDs, req.Command, timeout, execOpts{via: "ui", maxClass: uiClass(u)})
	writeJSON(w, 200, map[string]any{"batch_id": batch, "class": class.String(), "results": results})
}

// extendWriteDeadline: il WriteTimeout globale (60s) taglierebbe i comandi lunghi.
func extendWriteDeadline(w http.ResponseWriter, timeout time.Duration) {
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + 30*time.Second))
}

// execBatch esegue lo stesso comando su più host in parallelo (UI e MCP condividono questo percorso).
func (s *Server) execBatch(r *http.Request, u *users.User, hostIDs []int64, command string, timeout time.Duration, opt execOpts) (string, policy.Class, []execResult) {
	class := policy.Classify(command)
	batch := randomID()
	ids := dedupe(hostIDs)

	results := make([]execResult, len(ids))
	sem := make(chan struct{}, execParallel)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			results[i] = s.execOne(r, u, batch, id, command, class, timeout, opt)
		}()
	}
	wg.Wait()
	return batch, class, results
}

// execOne applica la policy, esegue il comando su un host (o lo mette in coda di approvazione) e registra log e audit.
func (s *Server) execOne(r *http.Request, u *users.User, batch string, hostID int64, command string, class policy.Class, timeout time.Duration, opt execOpts) execResult {
	ctx := r.Context()
	h, err := s.hostFor(ctx, u, hostID)
	if err != nil {
		return execResult{HostID: hostID, Status: runs.StatusError, Error: "host not found"}
	}
	res := execResult{HostID: h.ID, HostName: h.Name}
	started := time.Now()
	detail := map[string]any{"command": clip(command, 500), "class": class.String(), "batch": batch, "via": opt.via}
	if opt.approvalID != 0 {
		detail["approval_id"], detail["approved_by"] = opt.approvalID, opt.approvedBy
	}

	finish := func(status, errMsg string, outcome string) execResult {
		res.Status, res.Error = status, errMsg
		res.DurationMS = int(time.Since(started).Milliseconds())
		if errMsg != "" {
			detail["error"] = errMsg
		}
		if res.ExitCode != nil {
			detail["exit_code"] = *res.ExitCode
		}
		if err := s.Runs.Add(ctx, runs.Run{BatchID: batch, HostID: h.ID, UserID: &u.ID, Command: command, Status: status,
			ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, Truncated: res.Truncated, Error: errMsg,
			StartedAt: started, DurationMS: res.DurationMS}); err != nil {
			s.Log.Error("run log write failed", "host", h.Name, "error", err)
		}
		s.record(r, u, "command.exec", h.Name, outcome, detail)
		return res
	}

	// The commands on containers go through the agent of the host, when it is there and may do them.
	var agent *agentConn
	action, container, tail, isDocker := docker.ParseCommand(command)
	if isDocker {
		agent = s.agentFor(ctx, h.ID)
	}
	if h.CredentialID == 0 && agent == nil {
		return finish(runs.StatusError, "assign an SSH credential to this host before connecting", audit.OutcomeError)
	}
	decision := policy.Decide(h.Profile, class)
	switch {
	case decision == policy.Deny:
		return finish(runs.StatusDenied, "command is forbidden by policy", audit.OutcomeDenied)
	case class > opt.maxClass:
		return finish(runs.StatusDenied, "this access level does not allow "+class.String()+" commands; use a token with a higher level", audit.OutcomeDenied)
	case decision == policy.NeedsApproval && opt.approvalID == 0 && !isAdminManualUI(u, opt.via):
		id, err := s.Approvals.Create(ctx, u.ID, opt.via, h.ID, command, class.String(), int(timeout/time.Second))
		if err != nil {
			s.Log.Error("approval create", "error", err)
			return finish(runs.StatusError, "could not queue the approval request", audit.OutcomeError)
		}
		res.ApprovalID, res.Status = id, statusPending
		res.Error = "approval required (" + class.String() + " command on a " + h.Profile + " host): a person must approve request " + strconv.FormatInt(id, 10) + " in OpsGate. Do not retry; check it with get_job"
		detail["approval_id"] = id
		s.record(r, u, "approval.request", h.Name, audit.OutcomePending, detail)
		s.notifyApprovalPending(id, u.Email, opt.via, h.Name, command)
		return res
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if agent != nil {
		detail["channel"] = "agent"
		resp, err := agent.ask(cctx, agentapi.Request{Op: action, Container: container, Tail: tail})
		if err != nil {
			return finish(runs.StatusError, errText(err), audit.OutcomeError)
		}
		code := 0
		res.Stdout, res.Stderr, res.Truncated, res.ExitCode = resp.Stdout, resp.Stderr, resp.Truncated, &code
		if resp.Error != "" {
			code, res.Stderr = 1, resp.Stderr+resp.Error
			return finish(runs.StatusFailed, "", audit.OutcomeError)
		}
		return finish(runs.StatusOK, "", audit.OutcomeOK)
	}
	client, credName, err := s.connect(cctx, r, u, h)
	if err != nil {
		return finish(runs.StatusError, errText(err), audit.OutcomeError)
	}
	defer client.Close()
	detail["credential"] = credName

	execCmd, stdin := command, ""
	if opt.sudoPassword != "" {
		if !canSupplySudoPassword(command) {
			return finish(runs.StatusDenied, "sudo password can only be supplied to a single sudo command without shell operators", audit.OutcomeDenied)
		}
		// -k forces sudo to ignore cached credentials so it always consumes the password from stdin.
		execCmd, stdin = "sudo -k -S -p '' "+strings.TrimPrefix(strings.TrimSpace(command), "sudo "), opt.sudoPassword+"\n"
	}
	out, err := sshx.RunStdin(cctx, client, execCmd, stdin)
	if err != nil {
		return finish(runs.StatusError, errText(err), audit.OutcomeError)
	}
	res.Stdout, res.Stderr, res.Truncated, res.ExitCode = out.Stdout, out.Stderr, out.Truncated, &out.ExitCode
	if out.ExitCode != 0 {
		return finish(runs.StatusFailed, "", audit.OutcomeError)
	}
	return finish(runs.StatusOK, "", audit.OutcomeOK)
}

// testHost verifica che l'host sia raggiungibile e che le credenziali funzionino.
func (s *Server) testHost(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	h, err := s.hostFor(r.Context(), u, id)
	if err != nil {
		s.inventoryErr(w, "host get", err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	start := time.Now()
	client, credName, err := s.connect(ctx, r, u, h)
	latency := int(time.Since(start).Milliseconds())
	if err != nil {
		s.record(r, u, "host.test", h.Name, audit.OutcomeError, map[string]any{"error": errText(err)})
		writeJSON(w, 200, map[string]any{"ok": false, "latency_ms": latency, "error": errText(err)})
		return
	}
	client.Close()
	s.record(r, u, "host.test", h.Name, audit.OutcomeOK, map[string]any{"credential": credName, "latency_ms": latency})
	writeJSON(w, 200, map[string]any{"ok": true, "latency_ms": latency})
}

func errText(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return err.Error()
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func dedupe(ids []int64) []int64 {
	seen := map[int64]bool{}
	out := ids[:0:0]
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func randomID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
