package httpserver_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
	"github.com/FMDigitech/opsgate/internal/tokens"
)

type dockerHost struct {
	HostName   string `json:"host_name"`
	Error      string `json:"error"`
	Containers []struct {
		Name, State, Stack, CPU string
	} `json:"containers"`
	Images  []struct{ Name string } `json:"images"`
	Volumes []struct{ Name string } `json:"volumes"`
}

// "Fatto quando" di M4: tutti i container di tutti gli host in una vista; stop e restart restano
// in attesa di approvazione, start parte subito solo sugli host trusted.
func TestContainersAcrossHostsAndActions(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	cred := e.addPasswordCredential(t, admin)
	trusted := e.addHost(t, admin, "web1", "trusted", cred, sshxtest.Start(t))
	restricted := e.addHost(t, admin, "db1", "restricted", cred, sshxtest.Start(t))

	// vista unica, aperta anche alla sola lettura
	for _, c := range []*http.Cookie{admin, reader} {
		resp, body := e.do(t, "GET", "/api/containers", nil, c)
		var hosts []dockerHost
		if resp.StatusCode != 200 || json.Unmarshal(body, &hosts) != nil || len(hosts) != 2 {
			t.Fatalf("containers: %d %s", resp.StatusCode, body)
		}
		for _, h := range hosts {
			if h.Error != "" || len(h.Containers) != 2 || len(h.Images) != 1 || len(h.Volumes) != 1 {
				t.Errorf("%s: %+v", h.HostName, h)
			}
			if h.Containers[0].Name != "web" || h.Containers[0].Stack != "shop" || h.Containers[0].CPU != "0.50%" {
				t.Errorf("%s first container: %+v", h.HostName, h.Containers[0])
			}
		}
	}

	// the page asks for the names of the hosts, then one host at a time
	for query, want := range map[string][2]int{"hosts=1": {2, 0}, fmt.Sprintf("host=%d", trusted): {1, 2}, fmt.Sprintf("host=%d&quick=1", trusted): {1, 2}, "host=999999": {0, 0}} {
		_, body := e.do(t, "GET", "/api/containers?"+query, nil, reader)
		var hosts []dockerHost
		if json.Unmarshal(body, &hosts); len(hosts) != want[0] || (len(hosts) > 0 && len(hosts[0].Containers) != want[1]) {
			t.Errorf("%s: %s", query, body)
		}
	}
	if resp, _ := e.do(t, "GET", "/api/containers?host=x", nil, reader); resp.StatusCode != 400 {
		t.Errorf("bad host: %d", resp.StatusCode)
	}

	post := func(c *http.Cookie, host int64, name, action string) (int, toolRunResult) {
		resp, body := e.do(t, "POST", fmt.Sprintf("/api/hosts/%d/containers/%s/%s", host, name, action), nil, c)
		var r toolRunResult
		json.Unmarshal(body, &r)
		return resp.StatusCode, r
	}
	// admin manual UI: start, stop and restart run immediately on both trusted and restricted hosts
	if status, r := post(admin, trusted, "web", "start"); status != 200 || r.Status != "ok" || !strings.Contains(r.Stdout, "docker start web") {
		t.Errorf("start trusted: %d %+v", status, r)
	}
	if status, r := post(admin, restricted, "web", "start"); status != 200 || r.Status != "ok" {
		t.Errorf("admin manual UI start restricted: %d %+v", status, r)
	}
	for _, action := range []string{"stop", "restart", "kill"} {
		if status, r := post(admin, trusted, "web", action); status != 200 || r.Status != "ok" {
			t.Errorf("admin manual UI %s trusted: %d %+v", action, status, r)
		}
	}

	// niente iniezione, niente azioni diverse, la sola lettura non agisce
	for _, name := range []string{"a;touch%20x", "%24%28id%29", "-f"} {
		if resp, _ := e.do(t, "POST", fmt.Sprintf("/api/hosts/%d/containers/%s/start", trusted, name), nil, admin); resp.StatusCode != 400 {
			t.Errorf("name %q: %d", name, resp.StatusCode)
		}
	}
	if status, _ := post(admin, trusted, "web", "rm"); status != 400 {
		t.Errorf("rm accepted: %d", status)
	}
	if status, _ := post(reader, trusted, "web", "start"); status != 403 {
		t.Errorf("readonly start: %d", status)
	}

	// i log si leggono (anche in sola lettura) senza approvazione
	resp, body := e.do(t, "GET", fmt.Sprintf("/api/hosts/%d/containers/web/logs?tail=5", restricted), nil, reader)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "docker logs --timestamps --tail 5 web") {
		t.Errorf("logs: %d %s", resp.StatusCode, body)
	}

	// MCP: stop with exec token is denied; privileged restart runs immediately on trusted, waits on restricted;
	// destructive docker commands (docker rm) always wait even on trusted hosts.
	readTok := e.newToken(t, admin, "ro", tokens.LevelRead)
	execTok := e.newToken(t, admin, "ex", tokens.LevelExec)
	privTok := e.newToken(t, admin, "pr", tokens.LevelPrivileged)
	if text, isErr := e.tool(t, readTok, "list_containers", map[string]any{"host": "web1"}); isErr || !strings.Contains(text, `"name":"web"`) || strings.Contains(text, "db1") {
		t.Errorf("list_containers: %v %s", isErr, text)
	}
	if text, isErr := e.tool(t, readTok, "container_logs", map[string]any{"host": "web1", "container": "web"}); isErr || !strings.Contains(text, "docker logs") {
		t.Errorf("container_logs: %v %s", isErr, text)
	}
	text, _ := e.tool(t, execTok, "container_action", map[string]any{"host": "web1", "container": "web", "action": "stop"})
	if !strings.Contains(text, `"status":"denied"`) {
		t.Errorf("exec token must not stop containers: %s", text)
	}
	text, _ = e.tool(t, privTok, "container_action", map[string]any{"host": "web1", "container": "web", "action": "restart"})
	if !strings.Contains(text, `"status":"ok"`) || !strings.Contains(text, "docker restart web") {
		t.Errorf("privileged restart on trusted must run immediately: %s", text)
	}
	text, _ = e.tool(t, privTok, "container_action", map[string]any{"host": "db1", "container": "web", "action": "restart"})
	if !strings.Contains(text, "pending_approval") {
		t.Errorf("privileged restart on restricted must wait: %s", text)
	}
	var queued toolRun
	json.Unmarshal([]byte(text), &queued)
	resp, body = e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", queued.Results[0].ApprovalID), nil, admin)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "docker restart web") || !strings.Contains(string(body), `"status":"ok"`) {
		t.Errorf("approve restart: %d %s", resp.StatusCode, body)
	}
	text, _ = e.tool(t, privTok, "container_action", map[string]any{"host": "web1", "container": "web", "action": "kill"})
	if !strings.Contains(text, "pending_approval") {
		t.Errorf("MCP kill must wait even on trusted: %s", text)
	}
	if v, _ := e.toolRun(t, privTok, "web1", "docker rm web"); v.Results[0].Status != "pending_approval" {
		t.Errorf("destructive docker rm on trusted must wait for approval: %+v", v.Results[0])
	}

	es := e.auditEntries(t)
	if !hasAudit(es, "docker.list", "ok", adminEmail) || !hasAudit(es, "approval.request", "pending", adminEmail) {
		t.Error("docker list and approval request must be in the audit log")
	}
}

type toolRunResult struct {
	Status     string `json:"status"`
	Stdout     string `json:"stdout"`
	ApprovalID int64  `json:"approval_id"`
}

// Kubernetes: kubeconfig cifrato e mai restituito, collegamento verificato prima di salvare,
// il client fa solo GET.
func TestKubernetesReadOnly(t *testing.T) {
	e := setup(t)
	admin := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)

	var mu sync.Mutex
	var methods []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer sa-token-123" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"gitVersion":"v1.30.0"}`)
		case "/api/v1/nodes":
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"n1","labels":{"node-role.kubernetes.io/control-plane":""}},"status":{"conditions":[{"type":"Ready","status":"True"}],"capacity":{"cpu":"4","memory":"8Gi"},"nodeInfo":{"kubeletVersion":"v1.30.0"}}}]}`)
		case "/api/v1/namespaces":
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"default"},"status":{"phase":"Active"}}]}`)
		case "/api/v1/pods":
			fmt.Fprint(w, `{"metadata":{"continue":""},"items":[{"metadata":{"name":"web-1","namespace":"default","deletionTimestamp":"2026-01-01T00:00:00Z"},"spec":{"nodeName":"n1","containers":[{},{}]},"status":{"phase":"Running","containerStatuses":[{"ready":true,"restartCount":2},{"ready":false,"restartCount":1}]}}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(api.Close)

	kubeconfig := func(user string) string {
		return fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: prod
contexts: [{name: prod, context: {cluster: c1, user: u1}}]
clusters: [{name: c1, cluster: {server: %s}}]
users: [{name: u1, user: {%s}}]
`, api.URL, user)
	}
	create := func(c *http.Cookie, name, cfg string) (int, string) {
		resp, body := e.do(t, "POST", "/api/k8s/clusters", map[string]string{"name": name, "kubeconfig": cfg}, c)
		return resp.StatusCode, string(body)
	}

	if status, _ := create(reader, "x", kubeconfig("token: sa-token-123")); status != 403 {
		t.Errorf("readonly create: %d", status)
	}
	if status, body := create(admin, "bad", kubeconfig("exec: {command: aws}")); status != 400 || !strings.Contains(body, "plugins are not supported") {
		t.Errorf("exec plugin: %d %s", status, body)
	}
	if status, body := create(admin, "wrong-token", kubeconfig("token: nope")); status != 400 || !strings.Contains(body, "cannot reach") {
		t.Errorf("wrong token must be refused: %d %s", status, body)
	}
	status, body := create(admin, "prod", kubeconfig("token: sa-token-123"))
	if status != 201 || strings.Contains(body, "sa-token-123") {
		t.Fatalf("create: %d %s", status, body)
	}
	if status, _ := create(admin, "prod", kubeconfig("token: sa-token-123")); status != 409 {
		t.Errorf("duplicate name: %d", status)
	}
	var cl struct{ ID int64 }
	json.Unmarshal([]byte(body), &cl)

	// il kubeconfig è cifrato a riposo e non esce mai dall'API
	var stored string
	if err := e.pool.QueryRow(t.Context(), `SELECT kubeconfig FROM k8s_clusters WHERE id = $1`, cl.ID).Scan(&stored); err != nil || strings.Contains(stored, "sa-token-123") {
		t.Errorf("kubeconfig stored in clear: %v", err)
	}
	if _, list := e.do(t, "GET", "/api/k8s/clusters", nil, reader); strings.Contains(string(list), "sa-token-123") || !strings.Contains(string(list), `"prod"`) {
		t.Errorf("list: %s", list)
	}

	resp, ov := e.do(t, "GET", fmt.Sprintf("/api/k8s/clusters/%d/overview", cl.ID), nil, reader)
	var o struct {
		Nodes []struct {
			Name  string
			Ready bool
			Roles []string
		}
		Namespaces []struct{ Name string }
		Pods       []struct {
			Name, Ready, Phase string
			Restarts           int
		}
	}
	json.Unmarshal(ov, &o)
	if resp.StatusCode != 200 || len(o.Nodes) != 1 || !o.Nodes[0].Ready || o.Nodes[0].Roles[0] != "control-plane" ||
		len(o.Namespaces) != 1 || len(o.Pods) != 1 || o.Pods[0].Ready != "1/2" || o.Pods[0].Restarts != 3 || o.Pods[0].Phase != "Terminating" {
		t.Errorf("overview: %d %s", resp.StatusCode, ov)
	}

	// MCP: senza argomenti elenca i cluster, con il nome mostra i pod
	tok := e.newToken(t, admin, "ro", tokens.LevelRead)
	if text, isErr := e.tool(t, tok, "k8s_overview", nil); isErr || !strings.Contains(text, `"prod"`) {
		t.Errorf("k8s_overview list: %v %s", isErr, text)
	}
	if text, isErr := e.tool(t, tok, "k8s_overview", map[string]any{"cluster": "prod"}); isErr || !strings.Contains(text, `"web-1"`) {
		t.Errorf("k8s_overview: %v %s", isErr, text)
	}

	mu.Lock()
	for _, m := range methods {
		if m != "GET" {
			t.Errorf("the Kubernetes client sent a %s", m)
		}
	}
	mu.Unlock()

	if resp, _ := e.do(t, "DELETE", fmt.Sprintf("/api/k8s/clusters/%d", cl.ID), nil, reader); resp.StatusCode != 403 {
		t.Errorf("readonly delete: %d", resp.StatusCode)
	}
	if resp, _ := e.do(t, "DELETE", fmt.Sprintf("/api/k8s/clusters/%d", cl.ID), nil, admin); resp.StatusCode != 204 {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	es := e.auditEntries(t)
	if !hasAudit(es, "k8s.cluster_create", "ok", adminEmail) || !hasAudit(es, "k8s.overview", "ok", readerEmail) || !hasAudit(es, "k8s.cluster_delete", "ok", adminEmail) {
		t.Error("kubernetes actions must be in the audit log")
	}
}
