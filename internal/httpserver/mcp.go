package httpserver

// Server MCP (Model Context Protocol) su HTTP: JSON-RPC 2.0, trasporto "Streamable HTTP" senza stato.
// Ogni POST riceve una risposta JSON; non c'è stream SSE né sessione.
// shortcut: niente batch JSON-RPC (tolti dalla specifica 2025-06-18) né notifiche server→client;
// da aggiungere se un client lo richiede.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/tokens"
	"github.com/FMDigitech/opsgate/internal/users"
)

const mcpInstructions = `OpsGate gives controlled SSH access to the user's servers.
Read-only commands run immediately everywhere. On trusted hosts, changes and routine privileged commands (sudo <command>, docker stop/restart, file overwrite) run immediately with the required token level; sensitive and destructive commands (rm, dd, mkfs, shutdown, reboot, su, sudo -i, account/password/sudoers/shadow/SSH key/firewall changes, docker rm/rmi/prune/down/kill/--privileged, delete_path) return status "pending_approval" with an approval_id. On restricted hosts, any change, privileged or destructive command returns "pending_approval". When you get "pending_approval", do NOT retry: a person must approve it in OpsGate, then poll get_job.
For root use 'sudo <command>' (not 'sudo su', 'sudo -i' or interactive shells). Prefer simple read-only commands; avoid $(), backticks, variables and heredocs. Use check_command to see how a command would be handled.`

var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// mcpCaller è chi sta chiamando uno strumento: l'utente, fin dove può spingersi e da dove arriva
// ("mcp:<nome token>" oppure "chat"), scritto nell'audit.
type mcpCaller struct {
	user     *users.User
	source   string
	maxClass policy.Class
}

func (c mcpCaller) via() string { return c.source }

func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, 405, "this MCP server only accepts POST")
		return
	}
	caller, ok := s.mcpAuth(w, r)
	if !ok {
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		rpcFail(w, nil, -32700, "invalid JSON")
		return
	}
	if len(req.ID) == 0 { // notifica (es. notifications/initialized): nessuna risposta
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &p)
		version := mcpVersions[0]
		if slices.Contains(mcpVersions, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		rpcOK(w, req.ID, map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "opsgate", "version": Version},
			"instructions":    mcpInstructions,
		})
	case "ping":
		rpcOK(w, req.ID, map[string]any{})
	case "tools/list":
		rpcOK(w, req.ID, map[string]any{"tools": toolsFor(caller.user)})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			rpcFail(w, req.ID, -32602, "invalid params")
			return
		}
		rpcOK(w, req.ID, s.callTool(w, r, caller, p.Name, p.Arguments))
	default:
		rpcFail(w, req.ID, -32601, "method not found")
	}
}

// mcpAuth accetta solo "Authorization: Bearer ogt_…" (token manuale o OAuth). Il livello effettivo è il minore tra quello
// del token e quello del ruolo dell'utente (un utente sola lettura non può eseguire nulla, qualunque sia il token).
func (s *Server) mcpAuth(w http.ResponseWriter, r *http.Request) (mcpCaller, bool) {
	deny := func() (mcpCaller, bool) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="opsgate", resource_metadata="`+s.resourceMetadataURL(r)+`"`)
		writeErr(w, 401, "unauthorized")
		return mcpCaller{}, false
	}
	plain, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		return deny()
	}
	t, err := s.Tokens.Lookup(r.Context(), strings.TrimSpace(plain))
	if err != nil {
		return deny()
	}
	u, err := s.Users.GetByID(r.Context(), t.UserID)
	if err != nil || !u.Active || (u.RealmID != nil && !u.RealmEnabled) {
		return deny()
	}
	c := mcpCaller{user: u, source: "mcp:" + t.Name, maxClass: tokens.MaxClass(t.Level)}
	if u.Role != users.RoleAdmin {
		c.maxClass = policy.Read
	}
	return c, true
}

func rpcOK(w http.ResponseWriter, id json.RawMessage, result any) {
	writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func rpcFail(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": id, "error": rpcError{code, msg}})
}
