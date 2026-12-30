package httpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/docker"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
	"github.com/FMDigitech/opsgate/internal/tokens"
	"github.com/coder/websocket"
)

// The containers of a host go through its agent once it is connected, with the same roles, approvals and audit, and
// over SSH again when it is gone or its token was replaced.
func TestContainersThroughTheAgent(t *testing.T) {
	e := setup(t)
	admin, reader := e.login(t, adminEmail, adminPass), e.login(t, readerEmail, readerPass)
	cred := e.addPasswordCredential(t, admin)
	host := e.addHost(t, admin, "web1", "restricted", cred, sshxtest.Start(t))

	add := func(name, url string, hostID any) string {
		t.Helper()
		var target monitor.Target
		_, b := e.do(t, "POST", "/api/monitoring/targets", map[string]any{"name": name, "kind": "agent", "host_id": hostID, "config": map[string]any{"url": url}}, admin)
		if json.Unmarshal(b, &target) != nil || target.ID == 0 {
			t.Fatalf("%s", b)
		}
		return fmt.Sprintf("/api/monitoring/targets/%d/agent", target.ID)
	}
	newToken := func(path string) string {
		t.Helper()
		var out struct{ Command string }
		r, b := e.do(t, "POST", path+"?containers=1", nil, admin)
		if json.Unmarshal(b, &out); r.StatusCode != 200 || !strings.HasSuffix(out.Command, "' containers") {
			t.Fatalf("%d %s", r.StatusCode, b)
		}
		f := strings.Fields(out.Command)
		return strings.Trim(f[len(f)-2], "'")
	}
	for _, path := range []string{add("clear", "http://203.0.113.5:8080", host), add("loose", "https://ops.example", nil)} {
		if r, b := e.do(t, "POST", path+"?containers=1", nil, admin); r.StatusCode != 400 {
			t.Errorf("command given: %d %s", r.StatusCode, b)
		}
	}
	path := add("web1", "http://10.8.0.25:8081", host) // a VPN: http is enough
	token := newToken(path)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	dial := func(token, path string) (*websocket.Conn, int) {
		ws, resp, err := websocket.Dial(ctx, e.ts.URL+path, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
		if resp == nil {
			t.Fatal(err)
		}
		return ws, resp.StatusCode
	}
	if _, status := dial("oga_1_x", "/api/agent/channel"); status != 401 {
		t.Fatalf("bad token: %d", status)
	}
	if _, status := dial(token, "/api/agent/terminal/guess"); status != 404 {
		t.Fatalf("terminal nobody asked for: %d", status)
	}
	ws, status := dial(token, "/api/agent/channel")
	if status != 101 {
		t.Fatalf("channel: %d", status)
	}
	defer ws.CloseNow()
	asked := make(chan string, 50)
	go func() {
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var req agentapi.Request
			json.Unmarshal(b, &req)
			asked <- strings.TrimSpace(req.Op + " " + req.Container)
			resp := agentapi.Response{ID: req.ID}
			switch req.Op {
			case "snapshot":
				resp.Snapshot = &docker.Snapshot{Containers: []docker.Container{{ID: "abc", Name: "from-agent", State: "running"}}, Images: []docker.Image{}, Volumes: []docker.Volume{}}
			case "kill":
				resp.Error = "container is not running"
			case "terminal":
				if shell, _ := dial(token, "/api/agent/terminal/"+req.ID); shell != nil {
					shell.Write(ctx, websocket.MessageBinary, []byte("agent shell"))
				}
			default:
				resp.Stdout = "agent " + req.Op
			}
			b, _ = json.Marshal(resp)
			ws.Write(ctx, websocket.MessageText, b)
		}
	}()
	got := func() string {
		select {
		case a := <-asked:
			return a
		case <-time.After(300 * time.Millisecond):
			return ""
		}
	}

	var list []dockerHost
	for range 50 { // the line is registered just after the handshake
		_, b := e.do(t, "GET", "/api/containers", nil, reader)
		json.Unmarshal(b, &list)
		if list[0].Containers[0].Name == "from-agent" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if list[0].Containers[0].Name != "from-agent" || got() != "snapshot" {
		t.Fatalf("%+v", list)
	}
	url := fmt.Sprintf("/api/hosts/%d/containers/web/", host)
	type result struct{ Status, Stdout, Stderr string }
	run := func(method, what string, c *http.Cookie) (r result) {
		_, b := e.do(t, method, url+what, nil, c)
		json.Unmarshal(b, &r)
		return r
	}
	if r := run("GET", "logs?tail=5", reader); r.Stdout != "agent logs" || got() != "logs web" {
		t.Errorf("logs: %+v", r)
	}
	if r := run("POST", "restart", admin); r.Status != "ok" || got() != "restart web" {
		t.Errorf("restart: %+v", r)
	}
	if r := run("POST", "kill", admin); r.Status != "failed" || !strings.Contains(r.Stderr, "not running") || got() != "kill web" {
		t.Errorf("kill: %+v", r)
	}

	// the rules are those of SSH: read only does nothing, an assistant waits for a person
	if resp, _ := e.do(t, "POST", url+"restart", nil, reader); resp.StatusCode != 403 || got() != "" {
		t.Errorf("reader: %d", resp.StatusCode)
	}
	text, _ := e.tool(t, e.newToken(t, admin, "pr", tokens.LevelPrivileged), "container_action", map[string]any{"host": "web1", "container": "web", "action": "restart"})
	if !strings.Contains(text, "pending_approval") || got() != "" {
		t.Errorf("mcp: %s", text)
	}
	id := e.id(t, `SELECT id FROM approvals ORDER BY id DESC LIMIT 1`)
	if resp, b := e.do(t, "POST", fmt.Sprintf("/api/approvals/%d/approve", id), map[string]any{}, admin); resp.StatusCode != 200 || got() != "restart web" {
		t.Errorf("approved: %d %s", resp.StatusCode, b)
	}
	if resp, _ := e.do(t, "GET", url+"terminal", nil, admin); resp.StatusCode != 403 || got() != "" {
		t.Errorf("terminal on a restricted host: %d", resp.StatusCode)
	}
	e.sql(t, `UPDATE hosts SET profile = 'trusted' WHERE id = $1`, host)
	terminalTest(t, e, url+"terminal", admin, "", "agent shell")
	if got() != "terminal web" {
		t.Error("terminal not through the agent")
	}

	// a new token cuts the old agent off at once
	newToken(path)
	if r := run("POST", "restart", admin); !strings.Contains(r.Stdout, "docker restart web") || got() != "" {
		t.Errorf("after a new token: %+v", r)
	}
}
