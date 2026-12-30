package httpserver

// "Aggiorna permessi": un server collegato prima che il ruolo OpsGateOps ottenesse nuovi privilegi (crea, clone, backup)
// riceve gli stessi privilegi senza essere ricollegato. OpsGate entra via SSH una volta, con una password digitata ora e
// subito dimenticata, e riesegue lo script fisso del ruolo. Nessun token nuovo: il token esistente eredita i privilegi.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/sshx"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) refreshPVEPermissions(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		SSHPort  int    `json:"ssh_port"`
		SSHUser  string `json:"ssh_user"`
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	cfg, name, err := s.PVE.Config(r.Context(), id)
	if errors.Is(err, pve.ErrNotFound) {
		writeErr(w, 404, "server not found")
		return
	} else if err != nil {
		s.Log.Error("pve config", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	req.SSHUser = strings.TrimSpace(req.SSHUser)
	if req.SSHUser == "" {
		req.SSHUser = "root"
	}
	if req.SSHPort == 0 {
		req.SSHPort = 22
	}
	fail := func(status int, msg string) {
		s.record(r, u, "pve.permissions", name, audit.OutcomeError, map[string]any{"error": msg})
		writeErr(w, status, msg)
	}
	switch {
	case !strings.HasPrefix(cfg.OpsToken, pve.OpsTokenPrefix):
		fail(400, "this server has no operations token created by OpsGate: change the rights of your own token in Proxmox, or connect the server again")
		return
	case req.Password == "" || len(req.Password) > 32<<10:
		fail(400, "enter the SSH password")
		return
	case len(req.SSHUser) > 64 || strings.ContainsAny(req.SSHUser, " \t\r\n/'\"\\"):
		fail(400, "invalid ssh_user")
		return
	case req.SSHPort < 1 || req.SSHPort > 65535:
		fail(400, "invalid port")
		return
	}
	pu, err := url.Parse(cfg.URL) // the node is the one registered, never an address typed now
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	var sshFP string
	target := sshx.Target{
		Addr: net.JoinHostPort(pu.Hostname(), strconv.Itoa(req.SSHPort)), User: req.SSHUser, Kind: "password", Secret: []byte(req.Password),
		KnownKey: cfg.SSHHostKey,
	}
	if cfg.SSHHostKey == "" {
		// Legacy servers onboarded before SSH host-key pinning: trust on first refresh and persist immediately.
		target.Trust = func(fp string) error {
			sshFP = fp
			return s.PVE.SetSSHHostKey(ctx, id, fp)
		}
	} else {
		sshFP = cfg.SSHHostKey
	}
	client, err := sshx.Dial(ctx, target)
	if err != nil {
		fail(400, "cannot log in over SSH: "+errText(err))
		return
	}
	defer client.Close()
	res, err := sshx.Run(ctx, client, pve.RefreshScript())
	if err != nil {
		fail(502, "connection lost while updating Proxmox: "+errText(err))
		return
	}
	if res.ExitCode != 0 {
		fail(400, "Proxmox refused the update (is the user root?): "+clip(strings.TrimSpace(res.Stderr), 300))
		return
	}
	s.record(r, u, "pve.permissions", name, audit.OutcomeOK, map[string]any{"ssh_host_key": sshFP, "ssh_user": req.SSHUser})
	w.WriteHeader(http.StatusNoContent)
}
