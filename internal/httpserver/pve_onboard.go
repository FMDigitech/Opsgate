package httpserver

// Collegamento automatico di Proxmox: OpsGate entra una volta via SSH come root, crea gli utenti, il ruolo e i due
// token API con comandi fissi (pve.OnboardScript), li cifra e dimentica la password. Da quel momento parla solo con l'API.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/sshx"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) onboardPVE(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct {
		Name       string `json:"name"`
		Address    string `json:"address"`
		SSHPort    int    `json:"ssh_port"`
		APIPort    int    `json:"api_port"` // 8006 se omessa
		SSHUser    string `json:"ssh_user"`
		Password   string `json:"password"`
		PrivateKey string `json:"private_key"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name, req.Address, req.SSHUser = strings.TrimSpace(req.Name), strings.TrimSpace(req.Address), strings.TrimSpace(req.SSHUser)
	if req.SSHUser == "" {
		req.SSHUser = "root"
	}
	if req.SSHPort == 0 {
		req.SSHPort = 22
	}
	if req.APIPort == 0 {
		req.APIPort = 8006
	}
	secret, kind := req.Password, "password"
	if strings.TrimSpace(req.PrivateKey) != "" {
		secret, kind = req.PrivateKey, "ssh_key"
	}
	fail := func(status int, msg string) {
		s.record(r, u, "pve.onboard", req.Name, audit.OutcomeError, map[string]any{"error": msg, "address": req.Address})
		writeErr(w, status, msg)
	}
	switch {
	case req.Name == "" || len(req.Name) > 100:
		fail(400, "name must be 1-100 characters")
		return
	case !inventory.ValidAddress(req.Address):
		fail(400, "address must be a hostname or IP")
		return
	case len(req.SSHUser) > 64 || strings.ContainsAny(req.SSHUser, " \t\r\n/'\"\\"):
		fail(400, "invalid ssh_user")
		return
	case req.SSHPort < 1 || req.SSHPort > 65535 || req.APIPort < 1 || req.APIPort > 65535:
		fail(400, "invalid port")
		return
	case secret == "" || len(secret) > 32<<10:
		fail(400, "enter the SSH password (or a private key)")
		return
	}
	// il nome si controlla prima di toccare Proxmox: i token creati e poi scartati resterebbero sul server
	list, err := s.PVE.List(r.Context())
	if err != nil {
		s.Log.Error("pve list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	for _, v := range list {
		if strings.EqualFold(v.Name, req.Name) {
			writeErr(w, 409, "name already in use")
			return
		}
	}
	script, err := pve.OnboardScript()
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	var sshFP string
	client, err := sshx.Dial(ctx, sshx.Target{
		Addr: net.JoinHostPort(req.Address, strconv.Itoa(req.SSHPort)), User: req.SSHUser, Kind: kind, Secret: []byte(secret),
		Trust: func(fp string) error { sshFP = fp; return nil }, // la sicurezza del TLS poggia su questo canale: l'impronta va nell'audit
	})
	if err != nil {
		fail(400, "cannot log in over SSH: "+errText(err))
		return
	}
	defer client.Close()
	res, err := sshx.Run(ctx, client, script)
	if err != nil {
		fail(502, "connection lost while setting up Proxmox: "+errText(err))
		return
	}
	if res.ExitCode != 0 {
		// solo stderr: lo stdout può già contenere un segreto
		fail(400, "Proxmox refused the setup (is this a Proxmox node and is the user root?): "+clip(strings.TrimSpace(res.Stderr), 300))
		return
	}
	onb, err := pve.ParseOnboarding(res.Stdout)
	if err != nil {
		fail(502, errText(err))
		return
	}

	cfg := pve.Config{MonitorToken: onb.MonitorToken, OpsToken: onb.OpsToken, SSHHostKey: sshFP}
	if cfg.URL, err = pve.NormalizeURL(net.JoinHostPort(req.Address, strconv.Itoa(req.APIPort))); err != nil {
		fail(400, pveInvalid(err))
		return
	}
	if cfg.Fingerprint, err = pve.Probe(ctx, cfg.URL); err != nil {
		fail(400, "cannot reach the Proxmox API on port 8006: "+errText(err))
		return
	}
	// il certificato visto sulla porta 8006 deve essere uno di quelli del nodo, letti dal canale SSH già verificato
	if !onb.HasCert(cfg.Fingerprint) {
		fail(400, "the certificate on port 8006 is not one of the node's certificates (reverse proxy?): use manual setup with the API tokens")
		return
	}
	if err := cfg.Check(ctx); err != nil {
		fail(502, "the new tokens do not work: "+errText(err))
		return
	}
	v, err := s.PVE.Create(r.Context(), req.Name, cfg, u.ID)
	switch {
	case err == nil:
		s.record(r, u, "pve.onboard", v.Name, audit.OutcomeOK, map[string]any{"url": v.URL, "fingerprint": v.Fingerprint, "ssh_host_key": sshFP, "ssh_user": req.SSHUser, "ssh_auth": kind})
		writeJSON(w, 201, v)
	case errors.Is(err, pve.ErrNameTaken):
		writeErr(w, 409, "name already in use")
	default:
		s.Log.Error("pve create", "error", err)
		writeErr(w, 500, "internal error")
	}
}
