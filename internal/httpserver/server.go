// Package httpserver espone l'API JSON (/api/...) e serve la UI statica.
package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/ai"
	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/auth"
	"github.com/FMDigitech/opsgate/internal/backup"
	"github.com/FMDigitech/opsgate/internal/credentials"
	"github.com/FMDigitech/opsgate/internal/crypto"
	"github.com/FMDigitech/opsgate/internal/directory"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/k8s"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/ratelimit"
	"github.com/FMDigitech/opsgate/internal/runs"
	"github.com/FMDigitech/opsgate/internal/tokens"
	"github.com/FMDigitech/opsgate/internal/users"
)

// Version is the application version, set at build time via -ldflags for releases.
var Version = "dev"

const (
	cookieName = "opsgate_session"
	maxBody    = 64 << 10
)

type Deps struct {
	Log        *slog.Logger
	Auth       *auth.Service
	Users      *users.Repository
	Audit      *audit.Log
	Creds      *credentials.Store
	Inventory  *inventory.Store
	Runs       *runs.Log
	Tokens     *tokens.Store
	Approvals  *approvals.Store
	AI         *ai.Store
	K8s        *k8s.Store
	PVE        *pve.Store
	Backups    *backup.Runner
	Monitor    *monitor.Runner
	Realms     *directory.Store // accesso con Active Directory / LDAP
	Box        *crypto.Box      // cifra il contenuto dei file in attesa di approvazione
	AgentDir   string           // the agent programs offered to the hosts
	WebDir     string           // vuota o inesistente = solo API
	TrustProxy bool

	LoginPerMinute int // tentativi di login per IP al minuto; 0 = 10 (i test ne usano di più)

	InitialAdminFile string // generated credentials, removed once the password is changed
	DataDir          string // update request/status files shared with the updater container
	ReleaseURL       string // latest-release API; empty = GitHub (tests use a fake one)
}

type Server struct {
	Deps
	loginLimit *ratelimit.Limiter
	oauthLimit *ratelimit.Limiter // registrazione client e token endpoint (pubblici, senza sessione)
	release    release            // cached latest GitHub release
	agents     agentHub           // open lines to the agents that manage containers
	fleet      fleetCache         // last answers of Proxmox and Kubernetes for the map of the overview
}

func New(d Deps) http.Handler {
	if d.LoginPerMinute == 0 {
		d.LoginPerMinute = 10
	}
	s := &Server{Deps: d, loginLimit: ratelimit.New(d.LoginPerMinute, time.Minute), oauthLimit: ratelimit.New(30, time.Minute),
		agents: agentHub{conns: map[int64]*agentConn{}, terminals: map[string]*agentTerminal{}}}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok", "version": Version})
	})
	mux.HandleFunc("GET /api/auth/setup", s.setupStatus)
	mux.HandleFunc("POST /api/auth/setup", s.setupAdmin)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.Handle("GET /api/auth/me", s.authed(s.me))
	mux.Handle("POST /api/auth/password", s.authed(s.changeOwnPassword))
	mux.Handle("GET /api/dashboard", s.authed(s.dashboard))
	mux.Handle("GET /api/dashboard/fleet", s.authed(s.dashboardFleet))
	mux.Handle("GET /api/audit", s.authed(s.listAudit))
	mux.Handle("GET /api/credentials", s.authed(s.listCredentials))
	mux.Handle("POST /api/credentials", s.admin("credential.create", s.createCredential))
	mux.Handle("DELETE /api/credentials/{id}", s.admin("credential.delete", s.deleteCredential))
	mux.Handle("GET /api/users", s.admin("user.list", s.listUsers))
	mux.Handle("POST /api/users", s.admin("user.create", s.createUser))
	mux.Handle("PATCH /api/users/{id}", s.admin("user.update", s.updateUser))
	mux.Handle("POST /api/users/{id}/password", s.admin("user.password_reset", s.setUserPassword))
	mux.Handle("GET /api/realms", s.admin("realm.list", s.listRealms))
	mux.Handle("POST /api/realms", s.admin("realm.create", s.createRealm))
	mux.Handle("POST /api/realms/detect", s.admin("realm.detect", s.detectRealm))
	mux.Handle("PATCH /api/realms/{id}", s.admin("realm.update", s.patchRealm))
	mux.Handle("DELETE /api/realms/{id}", s.admin("realm.delete", s.deleteRealm))
	mux.Handle("PUT /api/realms/{id}/mappings", s.admin("realm.mappings", s.putRealmMappings))
	mux.Handle("GET /api/realms/{id}/groups", s.admin("realm.groups", s.realmGroups))
	mux.Handle("POST /api/realms/{id}/lookup", s.admin("realm.lookup", s.realmLookup))
	mux.Handle("GET /api/folders", s.authed(s.listFolders))
	mux.Handle("POST /api/folders", s.admin("folder.create", s.createFolder))
	mux.Handle("DELETE /api/folders/{id}", s.admin("folder.delete", s.deleteFolder))
	mux.Handle("GET /api/groups", s.authed(s.listGroups))
	mux.Handle("POST /api/groups", s.admin("group.create", s.createGroup))
	mux.Handle("DELETE /api/groups/{id}", s.admin("group.delete", s.deleteGroup))
	mux.Handle("GET /api/tags", s.authed(s.listTags))
	mux.Handle("POST /api/tags", s.admin("tag.create", s.createTag))
	mux.Handle("DELETE /api/tags/{id}", s.admin("tag.delete", s.deleteTag))
	mux.Handle("GET /api/hosts", s.authed(s.listHosts))
	mux.Handle("POST /api/hosts", s.admin("host.create", s.createHost))
	mux.Handle("PUT /api/hosts/{id}", s.admin("host.update", s.updateHost))
	mux.Handle("DELETE /api/hosts/{id}", s.admin("host.delete", s.deleteHost))
	mux.Handle("POST /api/hosts/{id}/test", s.admin("host.test", s.testHost))
	mux.Handle("POST /api/hosts/{id}/reset-hostkey", s.admin("host.reset_hostkey", s.resetHostKey))
	mux.Handle("GET /api/hosts/{id}/runs", s.authed(s.hostRuns))
	mux.Handle("GET /api/hosts/{id}/terminal", s.admin("terminal.open", s.terminal))
	mux.Handle("GET /api/hosts/{id}/files", s.authed(s.fileJSON("list")))
	mux.Handle("GET /api/hosts/{id}/files/content", s.authed(s.fileJSON("read")))
	mux.Handle("GET /api/hosts/{id}/files/download", s.authed(s.download))
	mux.Handle("PUT /api/hosts/{id}/files/upload", s.operator("file.write", s.upload))
	mux.Handle("POST /api/hosts/{id}/files/mkdir", s.operator("file.mkdir", s.fileJSON("mkdir")))
	mux.Handle("POST /api/hosts/{id}/files/rename", s.operator("file.rename", s.fileJSON("rename")))
	mux.Handle("POST /api/hosts/{id}/files/delete", s.operator("file.delete", s.fileJSON("delete")))
	mux.Handle("GET /api/containers", s.authed(s.listContainers))
	mux.Handle("GET /api/hosts/{id}/containers/{name}/terminal", s.admin("docker.terminal.open", s.terminal))
	mux.Handle("GET /api/hosts/{id}/containers/{name}/logs", s.authed(s.containerLogs))
	mux.Handle("GET /api/hosts/{id}/containers/{name}/stats", s.authed(s.containerStats))
	mux.Handle("POST /api/hosts/{id}/containers/{name}/{action}", s.operator("container.action", s.containerAction))
	mux.Handle("GET /api/k8s/clusters", s.authed(s.listClusters))
	mux.Handle("POST /api/k8s/clusters", s.admin("k8s.cluster_create", s.createCluster))
	mux.Handle("DELETE /api/k8s/clusters/{id}", s.admin("k8s.cluster_delete", s.deleteCluster))
	mux.Handle("GET /api/k8s/clusters/{id}/overview", s.authed(s.clusterOverview))
	mux.Handle("PUT /api/k8s/clusters/{id}/management", s.admin("k8s.management", s.clusterManagement))
	const podPath = "/api/k8s/clusters/{id}/namespaces/{namespace}/pods/{pod}/"
	mux.Handle("GET "+podPath+"logs", s.authed(s.podAction("logs")))
	mux.Handle("GET "+podPath+"stats", s.authed(s.podAction("stats")))
	mux.Handle("GET "+podPath+"terminal", s.admin("k8s.terminal.open", s.podAction("terminal")))
	mux.Handle("POST "+podPath+"restart", s.admin("k8s.restart", s.podAction("restart")))
	mux.Handle("POST "+podPath+"kill", s.admin("k8s.kill", s.podAction("kill")))
	mux.Handle("GET /api/pve/servers", s.authed(s.listPVE))
	mux.Handle("POST /api/pve/servers", s.admin("pve.server_create", s.createPVE))
	mux.Handle("POST /api/pve/servers/onboard", s.admin("pve.onboard", s.onboardPVE))
	mux.Handle("DELETE /api/pve/servers/{id}", s.admin("pve.server_delete", s.deletePVE))
	mux.Handle("PUT /api/pve/servers/{id}/operations-token", s.admin("pve.ops_token", s.putPVEOpsToken))
	mux.Handle("GET /api/pve/servers/{id}/overview", s.authed(s.pveOverviewHandler))
	mux.Handle("POST /api/pve/servers/{id}/permissions", s.admin("pve.permissions", s.refreshPVEPermissions))
	mux.Handle("GET /api/pve/overview", s.authed(s.pveAllHandler))
	mux.Handle("GET /api/pve/servers/{id}/media", s.authed(s.pveMediaHandler))
	mux.Handle("GET /api/pve/servers/{id}/networks", s.authed(s.pveNetworksHandler))
	mux.Handle("GET /api/pve/servers/{id}/guests/{vmid}/config", s.authed(s.pveGuestConfigHandler))
	mux.Handle("GET /api/pve/servers/{id}/guests/{vmid}/snapshots", s.authed(s.pveSnapshotsHandler))
	mux.Handle("GET /api/pve/servers/{id}/tasks/{upid}", s.authed(s.pveTaskStatusHandler))
	mux.Handle("GET /api/pve/servers/{id}/backups", s.authed(s.pveMediaHandler))
	mux.Handle("POST /api/pve/servers/{id}/guests", s.operator("pve.action", s.pveCreateHandler))
	mux.Handle("GET /api/pve/servers/{id}/stats", s.authed(s.pveStatsHandler))
	mux.Handle("POST /api/pve/servers/{id}/guests/{vmid}/console", s.admin("pve.console.request", s.pveConsoleOpen))
	mux.Handle("GET /api/pve/console/{session}", s.admin("pve.console.open", s.pveConsole))
	mux.Handle("POST /api/pve/servers/{id}/guests/{vmid}/{action}", s.operator("pve.action", s.pveActionHandler))
	mux.Handle("GET /api/backups/targets", s.authed(s.listBackupTargets))
	mux.Handle("POST /api/backups/targets", s.admin("backup.target_create", s.createBackupTarget))
	mux.Handle("PUT /api/backups/targets/{id}", s.admin("backup.target_update", s.updateBackupTarget))
	mux.Handle("DELETE /api/backups/targets/{id}", s.admin("backup.target_delete", s.deleteBackupTarget))
	mux.Handle("POST /api/backups/targets/{id}/test", s.admin("backup.target_test", s.testBackupTarget))
	mux.Handle("GET /api/backups/jobs", s.authed(s.listBackupJobs))
	mux.Handle("POST /api/backups/jobs", s.admin("backup.job_create", s.createBackupJob))
	mux.Handle("PUT /api/backups/jobs/{id}", s.admin("backup.job_update", s.updateBackupJob))
	mux.Handle("DELETE /api/backups/jobs/{id}", s.admin("backup.job_delete", s.deleteBackupJob))
	mux.Handle("POST /api/backups/jobs/{id}/run", s.operator("backup.run", s.runBackupJob))
	mux.Handle("POST /api/backups/jobs/{id}/verify", s.operator("backup.verify", s.verifyBackupJob))
	mux.Handle("GET /api/backups/runs", s.authed(s.listBackupRuns))
	mux.Handle("GET /api/backups/runs/{id}/download", s.admin("backup.download", s.downloadBackupRun))
	mux.Handle("POST /api/backups/runs/{id}/verify", s.operator("backup.verify", s.verifyBackupRun))
	mux.Handle("GET /api/backups/verifications", s.authed(s.listBackupVerifications))
	mux.Handle("GET /api/monitoring/overview", s.authed(s.monitoringOverview))
	mux.Handle("GET /api/monitoring/targets", s.authed(s.listMonitorTargets))
	mux.Handle("POST /api/monitoring/targets", s.admin("monitor.target_create", s.createMonitorTarget))
	mux.Handle("PUT /api/monitoring/targets/{id}", s.admin("monitor.target_update", s.updateMonitorTarget))
	mux.Handle("DELETE /api/monitoring/targets/{id}", s.admin("monitor.target_delete", s.deleteMonitorTarget))
	mux.Handle("POST /api/monitoring/targets/{id}/poll", s.operator("monitor.poll", s.pollMonitorTarget))
	mux.Handle("GET /api/monitoring/targets/{id}/metrics", s.authed(s.monitorTargetMetrics))
	mux.Handle("POST /api/monitoring/targets/{id}/agent", s.admin("monitor.agent_token", s.agentCommand))
	mux.Handle("GET /api/monitoring/agent", s.authed(s.agentRelease))
	mux.Handle("POST /api/monitoring/agent/update", s.admin("monitor.agent_update", s.updateAgents))
	mux.Handle("GET /api/monitoring/targets/{id}/databases", s.admin("monitor.database_list", s.listDatabases))
	mux.Handle("POST /api/monitoring/targets/{id}/databases", s.admin("monitor.database_save", s.saveDatabase))
	mux.Handle("PUT /api/monitoring/targets/{id}/databases/{db}", s.admin("monitor.database_save", s.saveDatabase))
	mux.Handle("DELETE /api/monitoring/targets/{id}/databases/{db}", s.admin("monitor.database_delete", s.deleteDatabase))
	mux.Handle("GET /api/monitoring/targets/{id}/services", s.authed(s.listTargetServices))
	mux.Handle("PUT /api/monitoring/targets/{id}/services", s.admin("monitor.services_update", s.updateTargetServices))
	mux.Handle("GET /api/monitoring/targets/{id}/services/history", s.authed(s.serviceHistory))
	mux.Handle("POST /api/monitoring/services/accept", s.admin("monitor.services_accept", s.acceptServices))
	mux.Handle("GET /api/monitoring/service-rules", s.authed(s.listServiceRules))
	mux.Handle("POST /api/monitoring/service-rules", s.admin("monitor.service_rule_save", s.saveServiceRule))
	mux.Handle("PUT /api/monitoring/service-rules/{id}", s.admin("monitor.service_rule_save", s.saveServiceRule))
	mux.Handle("DELETE /api/monitoring/service-rules/{id}", s.admin("monitor.service_rule_delete", s.deleteServiceRule))
	mux.Handle("GET /api/monitoring/problems", s.authed(s.listProblems))
	mux.Handle("GET /api/monitoring/thresholds", s.authed(s.listThresholds))
	mux.Handle("PUT /api/monitoring/thresholds", s.admin("monitor.thresholds_update", s.updateThresholds))
	mux.HandleFunc("GET /api/agent/install.sh", s.agentInstall) // public: no secret in it
	mux.HandleFunc("GET /api/agent/binary/{arch}", s.agentBinary)
	mux.HandleFunc("GET /api/agent/config", s.agentConfig) // from here on: token of the agent, not a session
	mux.HandleFunc("POST /api/agent/report", s.agentReport)
	mux.HandleFunc("GET /api/agent/channel", s.agentChannel)
	mux.HandleFunc("GET /api/agent/terminal/{id}", s.agentTerminalStream)
	mux.Handle("GET /api/monitoring/checks", s.authed(s.listServiceChecks))
	mux.Handle("POST /api/monitoring/checks", s.admin("monitor.check_create", s.createServiceCheck))
	mux.Handle("PUT /api/monitoring/checks/{id}", s.admin("monitor.check_update", s.updateServiceCheck))
	mux.Handle("DELETE /api/monitoring/checks/{id}", s.admin("monitor.check_delete", s.deleteServiceCheck))
	mux.Handle("POST /api/monitoring/checks/{id}/run", s.operator("monitor.check_run", s.runServiceCheck))
	mux.Handle("GET /api/monitoring/channels", s.authed(s.listAlertChannels))
	mux.Handle("POST /api/monitoring/channels", s.admin("monitor.channel_create", s.createAlertChannel))
	mux.Handle("PUT /api/monitoring/channels/{id}", s.admin("monitor.channel_update", s.updateAlertChannel))
	mux.Handle("DELETE /api/monitoring/channels/{id}", s.admin("monitor.channel_delete", s.deleteAlertChannel))
	mux.Handle("POST /api/monitoring/channels/{id}/test", s.admin("monitor.channel_test", s.testAlertChannel))
	mux.Handle("GET /api/monitoring/rules", s.authed(s.listAlertRules))
	mux.Handle("POST /api/monitoring/rules", s.admin("monitor.rule_create", s.createAlertRule))
	mux.Handle("PUT /api/monitoring/rules/{id}", s.admin("monitor.rule_update", s.updateAlertRule))
	mux.Handle("DELETE /api/monitoring/rules/{id}", s.admin("monitor.rule_delete", s.deleteAlertRule))
	mux.Handle("GET /api/monitoring/events", s.authed(s.listAlertEvents))
	mux.Handle("GET /api/ai/settings", s.authed(s.getAI))
	mux.Handle("PUT /api/ai/settings", s.admin("ai.settings", s.putAI))
	mux.Handle("GET /api/update", s.admin("system.update_check", s.getUpdate))
	mux.Handle("POST /api/update", s.admin("system.update", s.applyUpdate))
	mux.Handle("POST /api/ai/test", s.admin("ai.test", s.testAI))
	mux.Handle("POST /api/chat", s.authed(s.chat))
	mux.Handle("GET /api/chat/sessions", s.authed(s.listChats))
	mux.Handle("GET /api/chat/sessions/{id}", s.authed(s.getChat))
	mux.Handle("DELETE /api/chat/sessions/{id}", s.authed(s.deleteChat))
	mux.Handle("POST /api/exec", s.operator("command.exec", s.exec))
	mux.Handle("GET /api/tokens", s.admin("token.list", s.listTokens))
	mux.Handle("POST /api/tokens", s.admin("token.create", s.createToken))
	mux.Handle("DELETE /api/tokens/{id}", s.admin("token.revoke", s.revokeToken))
	mux.Handle("GET /api/approvals", s.operator("approval.list", s.listApprovals))
	mux.Handle("POST /api/approvals/{id}/approve", s.admin("approval.approve", s.approve))
	mux.Handle("POST /api/approvals/{id}/deny", s.admin("approval.deny", s.deny))
	mux.HandleFunc("/mcp", s.mcp) // autenticazione a token Bearer, non a sessione
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.oauthResourceMeta)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.oauthResourceMeta)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.oauthServerMeta)
	mux.HandleFunc("POST /oauth/register", s.oauthRegister)
	mux.HandleFunc("GET /oauth/authorize", s.oauthAuthorize)
	mux.HandleFunc("POST /oauth/authorize", s.oauthAuthorize)
	mux.HandleFunc("POST /oauth/token", s.oauthToken)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) { writeErr(w, 404, "not found") })
	if h := staticHandler(d.WebDir, d.Log); h != nil {
		mux.Handle("/", h)
	}

	return s.recoverer(s.securityHeaders(s.sameOrigin(limitBody(mux))))
}

// authed richiede una sessione valida; il ruolo viene riletto dal DB a ogni richiesta.
func (s *Server) authed(h func(http.ResponseWriter, *http.Request, *users.User)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil {
			writeErr(w, 401, "unauthorized")
			return
		}
		u, err := s.Auth.UserFromToken(r.Context(), c.Value)
		if err != nil {
			writeErr(w, 401, "unauthorized")
			return
		}
		if u.MustChangePassword && r.URL.Path != "/api/auth/me" && r.URL.Path != "/api/auth/password" {
			writeErr(w, 403, "change your password first")
			return
		}
		if u.Limited() && !canUseRoute(u, r.Pattern) {
			s.record(r, u, "access.denied", r.URL.Path, audit.OutcomeDenied, map[string]any{"reason": "section not allowed for the directory groups of this person"})
			writeErr(w, 403, "your group has no access to this section")
			return
		}
		h(w, r, u)
	})
}

// admin è authed + ruolo admin; un rifiuto finisce nell'audit.
func (s *Server) admin(action string, h func(http.ResponseWriter, *http.Request, *users.User)) http.Handler {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u *users.User) {
		if u.Role != users.RoleAdmin {
			s.record(r, u, action, "", audit.OutcomeDenied, map[string]any{"reason": "admin role required"})
			writeErr(w, 403, "forbidden")
			return
		}
		h(w, r, u)
	})
}

// operator è authed + ruolo admin o operator: chi può chiedere modifiche. Il tetto di cosa possono fare
// (classe del comando) lo applica poi l'handler con uiClass; un rifiuto qui finisce nell'audit.
func (s *Server) operator(action string, h func(http.ResponseWriter, *http.Request, *users.User)) http.Handler {
	return s.authed(func(w http.ResponseWriter, r *http.Request, u *users.User) {
		if u.Role != users.RoleAdmin && u.Role != users.RoleOperator {
			s.record(r, u, action, "", audit.OutcomeDenied, map[string]any{"reason": "operator role required"})
			writeErr(w, 403, "forbidden")
			return
		}
		h(w, r, u)
	})
}

// record scrive nell'audit log con un context staccato (5 s) così la disconnessione del client o il timeout
// della richiesta non fanno perdere la traccia di audit.
// shortcut: per le azioni su host remoti l'audit è scritto dopo l'esecuzione (SSH non è transazionale con PG).
func (s *Server) record(r *http.Request, u *users.User, action, target, outcome string, detail map[string]any) error {
	e := audit.Entry{Actor: "anonymous", Action: action, Target: target, IP: s.clientIP(r), Outcome: outcome, Detail: detail}
	if u != nil {
		e.Actor, e.ActorID = u.Email, &u.ID
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	err := s.Audit.Write(ctx, e)
	if err != nil {
		s.Log.Error("audit write failed", "action", action, "error", err)
	}
	return err
}

func (s *Server) clientIP(r *http.Request) string {
	if s.TrustProxy {
		// L'ultimo valore è quello aggiunto dal nostro proxy; i precedenti li controlla il client.
		if parts := strings.Split(r.Header.Get("X-Forwarded-For"), ","); len(parts) > 0 {
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) isHTTPS(r *http.Request) bool {
	return r.TLS != nil || (s.TrustProxy && r.Header.Get("X-Forwarded-Proto") == "https")
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.Log.Error("panic", "path", r.URL.Path, "panic", v)
				writeErr(w, 500, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if s.isHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		// shortcut: 'unsafe-inline' per gli script dell'export statico Next.js; passare a hash/nonce se si passa a SSR.
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin rifiuta le richieste che modificano dati e arrivano da un'altra origine (difesa CSRF
// in aggiunta a SameSite=Lax). Controlla sia host sia schema, più Sec-Fetch-Site quando Origin manca.
func (s *Server) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if o := r.Header.Get("Origin"); o != "" {
				wantScheme := "http"
				if s.isHTTPS(r) {
					wantScheme = "https"
				}
				if u, err := url.Parse(o); err != nil || u.Host != r.Host || u.Scheme != wantScheme {
					writeErr(w, 403, "cross-origin request refused")
					return
				}
			} else if r.URL.Path != "/mcp" && r.URL.Path != "/oauth/register" && r.URL.Path != "/oauth/token" {
				if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
					writeErr(w, 403, "cross-origin request refused")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, 400, "invalid request body")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeErr(w, 400, "invalid request body")
		return false
	}
	return true
}
