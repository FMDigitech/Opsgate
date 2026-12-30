package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) notifyApprovalPending(approvalID int64, actor, via, target, summary string) {
	if s.Monitor == nil {
		return
	}
	title := fmt.Sprintf("Approval #%d pending (%s)", approvalID, target)
	msg := fmt.Sprintf("Requested by %s via %s on %s: %s\nReview and approve in OpsGate → Approvals.", actor, via, target, clip(summary, 300))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		s.Monitor.NotifyEvent(ctx, monitor.EventApprovalPending, title, "warning", msg)
	}()
}

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request, u *users.User) {
	list, err := s.Approvals.List(r.Context(), 50)
	if err != nil {
		s.Log.Error("approvals list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	if u.Role != users.RoleAdmin { // an operator sees what they asked for, not other people's requests
		mine := []approvals.Approval{}
		for _, a := range list {
			if a.UserID == u.ID {
				mine = append(mine, a)
			}
		}
		list = mine
	}
	writeJSON(w, 200, list)
}

// approve esegue il comando in coda. La password sudo (facoltativa) arriva nel corpo, vale solo per
// questa esecuzione e non viene salvata né scritta in audit.
func (s *Server) approve(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct{ Password string }
	if r.ContentLength != 0 && !decode(w, r, &req) {
		return
	}
	a, err := s.Approvals.Get(r.Context(), id)
	if errors.Is(err, approvals.ErrNotFound) {
		writeErr(w, 404, "approval not found")
		return
	} else if err != nil {
		s.Log.Error("approval get", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	// shortcut: la password sudo si passa solo con `sudo -k -S`, quindi il comando deve essere un singolo `sudo ...` senza operatori shell; altrimenti serve NOPASSWD.
	if req.Password != "" && !canSupplySudoPassword(a.Command) {
		writeErr(w, 400, "a password can only be used for a single sudo command without shell operators or non-interactive flags")
		return
	}
	requester, err := s.Users.GetByID(r.Context(), a.UserID)
	if err != nil || !requester.Active || (requester.RealmID != nil && !requester.RealmEnabled) {
		writeErr(w, 409, "the user who requested this command no longer exists or is inactive")
		return
	}
	// the limits of who asked may have changed since; hosts are checked again by execOne and approvedFileOp
	if (a.ClusterID != 0 && !requester.CanUse("kubernetes")) || (a.PVEID != 0 && !requester.CanUse("proxmox")) {
		writeErr(w, 409, "the user who requested this no longer has access to that section")
		return
	}
	// il contenuto di un file in attesa va letto prima di Decide, che lo azzera
	var content []byte
	sealed, err := s.Approvals.Payload(r.Context(), id)
	if err != nil {
		s.Log.Error("load staged payload", "approval", id, "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	if sealed != "" {
		if content, err = s.Box.Open(sealed); err != nil {
			s.Log.Error("open staged file", "approval", id, "error", err)
			writeErr(w, 500, "internal error")
			return
		}
	} else if a.Op != nil && a.ClusterID == 0 && a.PVEID == 0 {
		var fop fileOp
		if json.Unmarshal(a.Op, &fop) == nil && fop.Op == "write" && fop.Size > 0 {
			writeErr(w, 409, "staged file content is no longer available")
			return
		}
	}
	done, err := s.Approvals.Decide(r.Context(), id, u.ID, true)
	if err != nil {
		s.Log.Error("approval decide", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	if !done {
		writeErr(w, 409, "this request was already decided or has expired")
		return
	}
	s.record(r, u, "approval.approve", a.HostName, audit.OutcomeOK, map[string]any{"approval_id": id, "command": clip(a.Command, 500), "class": a.Class})

	// L'esecuzione deve finire e registrarsi anche se chi approva chiude la pagina.
	r = r.WithContext(context.WithoutCancel(r.Context()))
	timeout := time.Duration(a.TimeoutSeconds) * time.Second
	extendWriteDeadline(w, timeout)
	var res execResult
	if a.ClusterID != 0 {
		res = s.approvedRestart(r, requester, a, u.Email)
	} else if a.PVEID != 0 {
		res = s.approvedPVE(r, requester, a, u.Email)
	} else if a.Op != nil {
		res = s.approvedFileOp(r.Context(), r, requester, a, u.Email, content)
	} else {
		res = s.execOne(r, requester, randomID(), a.HostID, a.Command, policy.Classify(a.Command), timeout,
			execOpts{via: a.Via, maxClass: uiClass(requester), approvalID: id, approvedBy: u.Email, sudoPassword: req.Password})
	}
	if err := s.Approvals.SetResult(r.Context(), id, res); err != nil {
		s.Log.Error("approval result", "approval", id, "error", err)
	}
	writeJSON(w, 200, res)
}

func (s *Server) deny(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	a, err := s.Approvals.Get(r.Context(), id)
	if errors.Is(err, approvals.ErrNotFound) {
		writeErr(w, 404, "approval not found")
		return
	} else if err != nil {
		s.Log.Error("approval get", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	done, err := s.Approvals.Decide(r.Context(), id, u.ID, false)
	switch {
	case err != nil:
		s.Log.Error("approval decide", "error", err)
		writeErr(w, 500, "internal error")
	case !done:
		writeErr(w, 409, "this request was already decided or has expired")
	default:
		s.record(r, u, "approval.deny", a.HostName, audit.OutcomeOK, map[string]any{"approval_id": id, "command": clip(a.Command, 500)})
		w.WriteHeader(http.StatusNoContent)
	}
}
