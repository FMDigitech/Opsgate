package httpserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/FMDigitech/opsgate/internal/sshx/sshxtest"
	"github.com/coder/websocket"
)

func TestFoldersAndDeferredCredential(t *testing.T) {
	e := setup(t)
	a := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	if r, _ := e.do(t, "POST", "/api/folders", map[string]string{"name": "test"}, reader); r.StatusCode != 403 {
		t.Fatal("reader created folder")
	}
	create := func(path string, data map[string]any) int64 {
		r, b := e.do(t, "POST", path, data, a)
		var item struct{ ID int64 }
		if r.StatusCode != 201 || json.Unmarshal(b, &item) != nil || item.ID == 0 {
			t.Fatalf("%s: %d %s", path, r.StatusCode, b)
		}
		return item.ID
	}
	parent := create("/api/folders", map[string]any{"name": "Europe"})
	child := create("/api/folders", map[string]any{"name": "DC", "parent_id": parent})
	input := map[string]any{"name": "server", "address": "server.invalid", "username": "ops", "folder_id": child}
	id := create("/api/hosts", input)
	path := fmt.Sprintf("/api/hosts/%d", id)
	if _, b := e.do(t, "GET", "/api/hosts", nil, reader); !strings.Contains(string(b), `"credential_id":0`) {
		t.Fatalf("missing host %s", b)
	}
	if _, b := e.do(t, "POST", path+"/test", nil, a); !strings.Contains(string(b), "assign an SSH credential") {
		t.Fatalf("test without credential %s", b)
	}
	input["credential_id"] = e.addPasswordCredential(t, a)
	if r, b := e.do(t, "PUT", path, input, a); r.StatusCode != 200 || !strings.Contains(string(b), fmt.Sprintf(`"folder_id":%d`, child)) {
		t.Fatalf("edit %s", b)
	}
	if r, _ := e.do(t, "DELETE", fmt.Sprintf("/api/folders/%d", parent), nil, a); r.StatusCode != 400 {
		t.Fatalf("parent deleted %d", r.StatusCode)
	}
	if r, _ := e.do(t, "DELETE", fmt.Sprintf("/api/folders/%d", child), nil, a); r.StatusCode != 204 {
		t.Fatal(r.StatusCode)
	}
	if _, b := e.do(t, "GET", "/api/hosts", nil, a); !strings.Contains(string(b), `"folder_id":null`) {
		t.Fatalf("host lost %s", b)
	}
}

func terminalTest(t *testing.T, e *env, path string, cookie *http.Cookie, send, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, e.ts.URL+path, &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie.String()}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if send != "" {
		if err = ws.Write(ctx, websocket.MessageBinary, []byte(send)); err != nil {
			t.Fatal(err)
		}
	}
	_, b, err := ws.Read(ctx)
	if err != nil || !strings.Contains(string(b), want) {
		t.Fatalf("terminal got %q %v", b, err)
	}
}

func TestDockerTerminal(t *testing.T) {
	e := setup(t)
	a := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	cred := e.addPasswordCredential(t, a)
	srv := sshxtest.Start(t)
	host := e.addHost(t, a, "edge", "trusted", cred, srv)
	other := e.addHost(t, a, "db", "restricted", cred, srv)
	base := func(id int64) string { return fmt.Sprintf("/api/hosts/%d/containers/app/terminal", id) }
	for _, item := range []struct {
		path   string
		user   *http.Cookie
		status int
	}{{base(host), reader, 403}, {base(other), a, 403}, {base(host) + "?shell=other", a, 400}} {
		if r, _ := e.do(t, "GET", item.path, nil, item.user); r.StatusCode != item.status {
			t.Fatalf("%s got %d", item.path, r.StatusCode)
		}
	}
	terminalTest(t, e, base(host), a, "", "docker exec -it app /bin/sh")
	stats := fmt.Sprintf("/api/hosts/%d/containers/abc123/stats", host)
	if r, b := e.do(t, "GET", stats, nil, reader); r.StatusCode != 200 || !strings.Contains(string(b), "25kB / 4kB") || !strings.Contains(string(b), "1MB / 2MB") || !strings.Contains(string(b), `"pids":"8"`) {
		t.Fatalf("metrics %d %s", r.StatusCode, b)
	}
}

func TestManagedPods(t *testing.T) {
	e := setup(t)
	a := e.login(t, adminEmail, adminPass)
	reader := e.login(t, readerEmail, readerPass)
	var evictions, kills atomic.Int32
	var changed, standalone, terminating atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			http.Error(w, "missing authorization", 403)
			return
		}
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, "{}")
		case "/api/v1/namespaces/dev/pods/web":
			if r.Method == "DELETE" {
				var body struct {
					GracePeriodSeconds *int
					Preconditions      struct{ UID string }
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || body.GracePeriodSeconds == nil || *body.GracePeriodSeconds != 0 || body.Preconditions.UID != "uid-one" {
					t.Error("wrong delete options")
				}
				kills.Add(1)
				fmt.Fprint(w, "{}")
				return
			}
			if terminating.Load() {
				fmt.Fprint(w, `{"metadata":{"uid":"uid-one","deletionTimestamp":"2026-01-01T00:00:00Z"}}`)
				return
			}
			uid := "uid-one"
			if changed.Load() {
				uid = "uid-two"
			}
			if standalone.Load() {
				fmt.Fprint(w, `{"metadata":{"uid":"uid-one"}}`)
				return
			}
			fmt.Fprintf(w, `{"metadata":{"uid":"%s","resourceVersion":"14","ownerReferences":[{"controller":true,"kind":"ReplicaSet","name":"rs"}]},"spec":{"containers":[{"name":"app"}]}}`, uid)
		case "/api/v1/namespaces/dev/pods/web/log":
			if r.URL.Query().Get("container") != "app" {
				t.Error("wrong container")
			}
			fmt.Fprint(w, "sample log")
		case "/apis/metrics.k8s.io/v1beta1/namespaces/dev/pods/web":
			fmt.Fprint(w, `{"containers":[{"name":"app","usage":{"cpu":"34m","memory":"32Mi"}}]}`)
		case "/api/v1/namespaces/dev/pods/web/eviction":
			var body struct {
				DeleteOptions struct {
					Preconditions struct{ UID, ResourceVersion string }
				}
			}
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body.DeleteOptions.Preconditions.UID != "uid-one" || body.DeleteOptions.Preconditions.ResourceVersion != "14" {
				t.Error("missing preconditions")
			}
			evictions.Add(1)
			fmt.Fprint(w, "{}")
		case "/api/v1/namespaces/dev/pods/web/exec":
			if r.URL.Query().Get("command") != "/bin/sh" || r.URL.Query().Get("container") != "app" {
				t.Error("wrong shell")
			}
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"v5.channel.k8s.io"}})
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.CloseNow()
			ctx := r.Context()
			_, size, err := ws.Read(ctx)
			if err != nil || len(size) < 2 || size[0] != 4 {
				t.Errorf("resize %v", err)
				return
			}
			_, input, err := ws.Read(ctx)
			if err != nil || string(input) != "\x00hello" {
				t.Errorf("input %q %v", input, err)
				return
			}
			ws.Write(ctx, websocket.MessageBinary, []byte("\x01response"))
			ws.Write(ctx, websocket.MessageBinary, []byte("\x03{\"status\":\"Success\"}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	cfg := fmt.Sprintf("contexts: [{name: prod, context: {cluster: c, user: u}}]\nclusters: [{name: c, cluster: {server: %s}}]\nusers: [{name: u, user: {token: test}}]", api.URL)
	_, b := e.do(t, "POST", "/api/k8s/clusters", map[string]string{"name": "cluster", "kubeconfig": cfg}, a)
	var cl struct{ ID int64 }
	if json.Unmarshal(b, &cl) != nil || cl.ID == 0 {
		t.Fatalf("%s", b)
	}
	base := fmt.Sprintf("/api/k8s/clusters/%d", cl.ID)
	path := func(op string) string { return base + "/namespaces/dev/pods/web/" + op + "?uid=uid-one&container=app" }
	for op, want := range map[string]string{"logs": "sample log", "stats": "34m"} {
		if r, b := e.do(t, "GET", path(op), nil, reader); r.StatusCode != 200 || !strings.Contains(string(b), want) {
			t.Fatalf("%s %s", op, b)
		}
	}
	if r, _ := e.do(t, "GET", path("terminal"), nil, a); r.StatusCode != 403 {
		t.Fatal("disabled terminal")
	}
	if r, _ := e.do(t, "POST", path("restart"), nil, a); r.StatusCode != 403 {
		t.Fatal("disabled restart")
	}
	for _, c := range []*http.Cookie{reader, a} {
		r, _ := e.do(t, "PUT", base+"/management", map[string]bool{"managed": true}, c)
		if (c == a && r.StatusCode != 204) || (c == reader && r.StatusCode != 403) {
			t.Fatal(r.StatusCode)
		}
	}
	if r, _ := e.do(t, "GET", path("terminal"), nil, reader); r.StatusCode != 403 {
		t.Fatal("reader terminal")
	}
	if r, _ := e.do(t, "POST", path("restart"), nil, reader); r.StatusCode != 403 {
		t.Fatal("reader restart")
	}
	terminalTest(t, e, path("terminal"), a, "hello", "response")
	standalone.Store(true)
	if _, b := e.do(t, "POST", path("restart"), nil, a); !strings.Contains(string(b), "no supported replica controller") {
		t.Fatalf("unmanaged pod %s", b)
	}
	if r, _ := e.do(t, "POST", path("kill"), nil, a); r.StatusCode != 502 || kills.Load() != 0 {
		t.Fatal("standalone pod killed")
	}
	standalone.Store(false)
	if r, _ := e.do(t, "POST", path("kill"), nil, reader); r.StatusCode != 403 || kills.Load() != 0 {
		t.Fatal("reader kill")
	}
	if r, b := e.do(t, "POST", path("kill"), nil, a); r.StatusCode != 200 || kills.Load() != 1 {
		t.Fatalf("kill %d %s", r.StatusCode, b)
	}
	terminating.Store(true) // stuck while terminating: no controller needed
	if r, b := e.do(t, "POST", path("kill"), nil, a); r.StatusCode != 200 || kills.Load() != 2 {
		t.Fatalf("kill terminating %d %s", r.StatusCode, b)
	}
	terminating.Store(false)
	// Admin manual UI restart evicts immediately without queuing an approval.
	if r, b := e.do(t, "POST", path("restart"), nil, a); r.StatusCode != 200 || evictions.Load() != 1 || !strings.Contains(string(b), `"status":"ok"`) {
		t.Fatalf("immediate restart %d %s", r.StatusCode, b)
	}
	if r, _ := e.do(t, "PUT", base+"/management", map[string]bool{"managed": false}, a); r.StatusCode != 204 {
		t.Fatal(r.StatusCode)
	}
	if r, b := e.do(t, "POST", path("restart"), nil, a); r.StatusCode != 403 || evictions.Load() != 1 || !strings.Contains(string(b), "pod actions are disabled") {
		t.Fatalf("management revoked %d %s", r.StatusCode, b)
	}
	if r, _ := e.do(t, "PUT", base+"/management", map[string]bool{"managed": true}, a); r.StatusCode != 204 {
		t.Fatal(r.StatusCode)
	}
	changed.Store(true)
	if _, b := e.do(t, "POST", path("kill"), nil, a); kills.Load() != 2 || !strings.Contains(string(b), "pod has changed") {
		t.Fatalf("stale kill %s", b)
	}
	if _, b := e.do(t, "POST", path("restart"), nil, a); evictions.Load() != 1 || !strings.Contains(string(b), "pod has changed") {
		t.Fatalf("stale restart %s", b)
	}
}
