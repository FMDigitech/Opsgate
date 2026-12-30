package httpserver

// Proxmox VE: i token API stanno cifrati nel DB e non tornano mai al browser. Ogni azione su una VM passa
// dalla coda di approvazione, sia dalla UI sia da MCP.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) listPVE(w http.ResponseWriter, r *http.Request, _ *users.User) {
	list, err := s.PVE.List(r.Context())
	if err != nil {
		s.Log.Error("pve list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func pveInvalid(err error) string {
	return strings.TrimPrefix(strings.ReplaceAll(err.Error(), "\n", ": "), pve.ErrInvalid.Error()+": ")
}

func (s *Server) createPVE(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct {
		Name            string `json:"name"`
		URL             string `json:"url"`
		Fingerprint     string `json:"fingerprint"`
		MonitorToken    string `json:"monitor_token"`
		OperationsToken string `json:"operations_token"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	fail := func(msg string) {
		s.record(r, u, "pve.server_create", req.Name, audit.OutcomeError, map[string]any{"error": msg})
		writeErr(w, 400, msg)
	}
	cfg := pve.Config{MonitorToken: strings.TrimSpace(req.MonitorToken), OpsToken: strings.TrimSpace(req.OperationsToken)}
	var err error
	if cfg.URL, err = pve.NormalizeURL(req.URL); err != nil {
		fail(pveInvalid(err))
		return
	}
	if err := pve.ValidToken(cfg.MonitorToken); err != nil {
		fail(pveInvalid(err))
		return
	}
	if cfg.OpsToken != "" {
		if err := pve.ValidToken(cfg.OpsToken); err != nil {
			fail(pveInvalid(err))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	seen, err := pve.Probe(ctx, cfg.URL)
	if err != nil {
		fail("cannot reach the server: " + errText(err))
		return
	}
	// con un'impronta data a mano il collegamento è verificato; senza, si fissa quella vista ora (come l'host key SSH)
	cfg.Fingerprint = seen
	if strings.TrimSpace(req.Fingerprint) != "" {
		want, err := pve.NormalizeFingerprint(req.Fingerprint)
		if err != nil {
			fail(pveInvalid(err))
			return
		}
		if want != seen {
			fail("the certificate fingerprint does not match the one you entered")
			return
		}
	}
	if err := cfg.Check(ctx); err != nil {
		fail("cannot read Proxmox: " + errText(err))
		return
	}
	v, err := s.PVE.Create(r.Context(), req.Name, cfg, u.ID)
	switch {
	case errors.Is(err, pve.ErrInvalid):
		writeErr(w, 400, pveInvalid(err))
	case errors.Is(err, pve.ErrNameTaken):
		writeErr(w, 409, "name already in use")
	case err != nil:
		s.Log.Error("pve create", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "pve.server_create", v.Name, audit.OutcomeOK, map[string]any{"url": v.URL, "fingerprint": v.Fingerprint, "can_operate": v.CanOperate, "fingerprint_confirmed": req.Fingerprint != ""})
		writeJSON(w, 201, v)
	}
}

// putPVEOpsToken sostituisce (o con token vuoto toglie) il token delle operazioni, indipendente da quello di monitoraggio.
func (s *Server) putPVEOpsToken(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Token = strings.TrimSpace(req.Token)
	if req.Token != "" {
		if err := pve.ValidToken(req.Token); err != nil {
			writeErr(w, 400, pveInvalid(err))
			return
		}
		cfg, _, err := s.PVE.Config(r.Context(), id)
		if err != nil {
			writeErr(w, 404, "server not found")
			return
		}
		cfg.OpsToken = req.Token
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if err := cfg.Check(ctx); err != nil {
			writeErr(w, 400, errText(err))
			return
		}
	}
	name, err := s.PVE.SetOpsToken(r.Context(), id, req.Token)
	switch {
	case errors.Is(err, pve.ErrNotFound):
		writeErr(w, 404, "server not found")
	case err != nil:
		s.Log.Error("pve ops token", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "pve.ops_token", name, audit.OutcomeOK, map[string]any{"enabled": req.Token != ""})
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) deletePVE(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.PVE.Delete(r.Context(), id)
	switch {
	case errors.Is(err, pve.ErrNotFound):
		writeErr(w, 404, "server not found")
	case err != nil:
		s.Log.Error("pve delete", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "pve.server_delete", name, audit.OutcomeOK, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}

// pveOverview legge nodi, VM, container e storage; usata da UI e MCP (via = chi chiama, per l'audit).
func (s *Server) pveOverview(r *http.Request, u *users.User, via string, id int64) (*pve.Overview, error) {
	cfg, name, err := s.PVE.Config(r.Context(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ov, err := cfg.Overview(ctx)
	if err != nil {
		s.record(r, u, "pve.overview", name, audit.OutcomeError, map[string]any{"via": via, "error": errText(err)})
		return nil, err
	}
	s.record(r, u, "pve.overview", name, audit.OutcomeOK, map[string]any{"via": via, "guests": len(ov.Guests)})
	return ov, nil
}

func (s *Server) pveOverviewHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ov, err := s.pveOverview(r, u, "ui", id)
	switch {
	case errors.Is(err, pve.ErrNotFound):
		writeErr(w, 404, "server not found")
	case err != nil:
		writeErr(w, 502, errText(err))
	default:
		writeJSON(w, 200, ov)
	}
}

type pveQueued struct {
	Status     string      `json:"status"`
	ApprovalID int64       `json:"approval_id,omitempty"`
	Message    string      `json:"message"`
	UPID       string      `json:"upid,omitempty"`
	Config     [][2]string `json:"config,omitempty"` // preview only: what would be sent to Proxmox
}

// pveQueue runs a Proxmox guest action immediately for an admin acting manually in the UI,
// and queues it for human approval for operators, MCP clients and AI chat.
// maxClass is the caller's level (MCP token or role): stop, snapshot, clone, config, move_disk,
// delete and create require privileged level.
func (s *Server) pveQueue(r *http.Request, u *users.User, via string, maxClass policy.Class, serverID int64, req pve.Request) (*pveQueued, error) {
	action := req.Action
	class, err := pve.ActionClass(action)
	if err != nil {
		return nil, err
	}
	cfg, name, err := s.PVE.Config(r.Context(), serverID)
	if err != nil {
		return nil, err
	}
	target := fmt.Sprintf("%s/%d", name, req.VMID)
	if action == "create" {
		req.VMID, target = 0, name+"/"+req.Name
	}
	detail := map[string]any{"via": via, "action": action, "class": class.String()}
	if class > maxClass {
		s.record(r, u, "pve.action", target, audit.OutcomeDenied, detail)
		return nil, fmt.Errorf("%s needs %s level", action, map[policy.Class]string{policy.Write: "exec", policy.Root: "privileged"}[class])
	}
	if cfg.OpsToken == "" {
		return nil, errors.New("no operations token configured for this server: add one in the Proxmox page")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ov, err := cfg.Overview(ctx)
	if err != nil {
		return nil, err
	}
	var g pve.Guest
	if action != "create" {
		var ok bool
		g, ok = ov.Find(req.VMID)
		switch {
		case !ok:
			return nil, fmt.Errorf("guest %d not found", req.VMID)
		case g.Template && action != "clone" && action != "backup":
			return nil, errors.New("templates cannot be changed")
		case action == "delete" && req.Confirm != g.Name:
			return nil, errors.New("the confirmation does not match the guest's name: type it exactly")
		}
		req.Kind, req.Name = g.Kind, g.Name
	}
	if err := ov.Check(req, g.Node); err != nil {
		return nil, err
	}
	if req.DryRun { // the last step of the create form: everything is checked, nothing is queued or logged
		return &pveQueued{Status: "preview", Message: req.Describe(name), Config: req.Preview()}, nil
	}
	if isAdminManualUI(u, via) {
		doCtx, doCancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer doCancel()
		upid, err := cfg.Do(doCtx, req)
		auditDetail := map[string]any{"via": via, "action": action, "vmid": req.VMID, "guest": req.Name}
		if upid != "" {
			auditDetail["upid"] = upid
		}
		if err != nil {
			auditDetail["error"] = errText(err)
			s.record(r, u, "pve.action", name+"/"+req.Name, audit.OutcomeError, auditDetail)
			return nil, err
		}
		msg := "Applied by Proxmox."
		if upid != "" {
			msg = "Accepted by Proxmox. Task: " + upid
		}
		s.record(r, u, "pve.action", name+"/"+req.Name, audit.OutcomeOK, auditDetail)
		return &pveQueued{Status: "ok", Message: msg, UPID: upid}, nil
	}
	raw, _ := json.Marshal(req)
	id, err := s.Approvals.CreatePVE(r.Context(), u.ID, via, serverID, req.Describe(name), class.String(), raw)
	if err != nil {
		s.Log.Error("approval create", "error", err)
		return nil, errors.New("could not queue the approval request")
	}
	detail["approval_id"], detail["guest"] = id, req.Name
	s.record(r, u, "approval.request", target, audit.OutcomePending, detail)
	s.notifyApprovalPending(id, u.Email, via, target, req.Describe(name))
	return &pveQueued{Status: statusPending, ApprovalID: id,
		Message: "approval required (" + req.Describe(name) + "): a person must approve request " + strconv.FormatInt(id, 10) + " in OpsGate. Do not retry; check it with get_job"}, nil
}

func (s *Server) pveActionHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	vmid, err := strconv.Atoi(r.PathValue("vmid"))
	if err != nil || vmid < 100 || vmid > 999999999 {
		writeErr(w, 400, "invalid vmid")
		return
	}
	var req pve.Request // clone and backup bring options in a JSON body; the other actions have none
	if r.ContentLength > 0 && !decode(w, r, &req) {
		return
	}
	req.VMID, req.Action = vmid, r.PathValue("action")
	s.queueUI(w, r, u, id, req)
}

func (s *Server) pveCreateHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req pve.Request
	if !decode(w, r, &req) {
		return
	}
	req.Action, req.DryRun = "create", r.URL.Query().Get("preview") == "1"
	s.queueUI(w, r, u, id, req)
}

func (s *Server) queueUI(w http.ResponseWriter, r *http.Request, u *users.User, id int64, req pve.Request) {
	q, err := s.pveQueue(r, u, "ui", uiClass(u), id, req)
	switch {
	case errors.Is(err, pve.ErrNotFound):
		writeErr(w, 404, "server not found")
	case err != nil:
		writeErr(w, 400, errText(err))
	case q.Status == statusPending:
		writeJSON(w, 202, q)
	default:
		writeJSON(w, 200, q)
	}
}

// approvedPVE esegue l'azione dopo l'approvazione; solo se chi l'ha chiesta è ancora amministratore.
func (s *Server) approvedPVE(r *http.Request, requester *users.User, a *approvals.Approval, by string) execResult {
	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	res := execResult{HostName: a.HostName, Status: "error"}
	var req pve.Request
	cfg, _, err := s.PVE.Config(ctx, a.PVEID)
	if err == nil {
		// the person who asked must still have the right for this action (an operator can ask for start/shutdown/reboot/backup)
		var class policy.Class
		ok := json.Unmarshal(a.Op, &req) == nil
		if ok {
			class, err = pve.ActionClass(req.Action)
			ok = err == nil && uiClass(requester) >= class
		}
		if !ok {
			err = errors.New("invalid request or permissions")
		} else {
			res.HostName += "/" + req.Name
			var upid string
			if upid, err = cfg.Do(ctx, req); err == nil {
				res.Stdout = "Accepted by Proxmox. Task: " + upid
				if upid == "" { // changing the configuration is synchronous: there is no task to follow
					res.Stdout = "Applied by Proxmox."
				}
			}
		}
	}
	outcome := audit.OutcomeError
	if err != nil {
		res.Error = errText(err)
	} else {
		res.Status, outcome = "ok", audit.OutcomeOK
	}
	res.DurationMS = int(time.Since(started).Milliseconds())
	s.record(r, requester, "pve.action", res.HostName, outcome, map[string]any{"approval_id": a.ID, "approved_by": by, "action": req.Action, "vmid": req.VMID})
	return res
}

// pveServerArg trova un server Proxmox per nome o id (per gli strumenti MCP).
func (s *Server) pveServerArg(ctx context.Context, arg string) (int64, error) {
	list, err := s.PVE.List(ctx)
	if err != nil {
		return 0, errors.New("could not list Proxmox servers")
	}
	for _, v := range list {
		if strings.EqualFold(v.Name, arg) || strconv.FormatInt(v.ID, 10) == arg {
			return v.ID, nil
		}
	}
	return 0, fmt.Errorf("unknown Proxmox server %q (call pve_overview without arguments to list them)", arg)
}
