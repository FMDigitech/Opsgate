package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/agentapi"
	"github.com/FMDigitech/opsgate/internal/docker"
)

func TestSmartLine(t *testing.T) {
	for in, want := range map[string]string{
		`{"model_name":"WD  Red","smart_status":{"passed":true},"temperature":{"current":34}}`: "sda\tpassed\t34\tWD Red",
		`{"smart_status":{"passed":false}}`:                                                    "sda\tfailed\t\t",
		`{"smartctl":{"messages":[{"string":"Device is in STANDBY mode, exit(2)"}]}}`:          "sda\tstandby\t\t",
		`{"model_name":"QEMU HARDDISK"}`:                                                       "",
		``:                                                                                     "",
	} {
		if got := smartLine("sda", in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

func TestContainers(t *testing.T) {
	dir, err := os.MkdirTemp("", "oga") // t.TempDir is too long for a socket on macOS
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"Names":["/web"],"State":"running","Status":"Up 2 hours (healthy)"},
			{"Names":["/x.1.abc"],"State":"running","Status":"Up","Labels":{"com.docker.swarm.task.id":"abc"}}]`)
	}))
	defer l.Close()
	if got := containers(context.Background(), engine(l.Addr().String())); got != "web\trunning\tUp 2 hours (healthy)\n" {
		t.Fatalf("%q", got)
	}
	if got := containers(context.Background(), engine(filepath.Join(dir, "none"))); got != "" {
		t.Fatalf("%q", got)
	}
}

// The configuration is taken from every answer, a bad one is refused, and the token never follows a redirect.
func TestConfigFromServer(t *testing.T) {
	leaked := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked = true }))
	defer other.Close()
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer secret":
			w.WriteHeader(401)
		case answer == "redirect":
			http.Redirect(w, r, other.URL, http.StatusFound)
		default:
			io.WriteString(w, answer)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, fmt.Appendf(nil, `{"url":%q,"token":"secret"}`, srv.URL), 0o600)
	a, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	call := func() error { return a.call(context.Background(), "GET", "/", nil) }
	answer = `{"interval_sec":30,"modules":["ports","future"]}`
	if err := call(); err != nil || a.config.IntervalSec != 30 {
		t.Fatalf("%v %+v", err, a.config)
	}
	for _, answer = range []string{"60\n", `{"interval_sec":1}`, "redirect", "<html>"} {
		if err := call(); err == nil || a.config.IntervalSec != 30 {
			t.Errorf("%q: %v %+v", answer, err, a.config)
		}
	}
	if leaked {
		t.Error("redirect followed")
	}
	if got := string(a.report(context.Background())); !strings.HasPrefix(got, "===AGENT===\n"+agentapi.Version+"\nmodules ports\n") ||
		!strings.Contains(got, "===PORTS===") || strings.Contains(got, "===SYSTEMD===") {
		t.Errorf("report: %.200s", got)
	}
}

func fakeEngine(t *testing.T, h http.HandlerFunc) engine {
	t.Helper()
	dir, err := os.MkdirTemp("", "oga") // see TestContainers
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(l, h)
	t.Cleanup(func() { l.Close(); os.RemoveAll(dir) })
	return engine(l.Addr().String())
}

// Only the known operations reach Docker, and only with the name of a container.
func TestAnswer(t *testing.T) {
	var asked []string
	e := fakeEngine(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/containers/web/json":
			io.WriteString(w, `{"Config":{"Tty":false}}`)
		case "/containers/web/logs":
			w.Write([]byte("\x01\x00\x00\x00\x00\x00\x00\x04out\n\x02\x00\x00\x00\x00\x00\x00\x05e\x00rr\n"))
		case "/containers/web/kill":
			w.WriteHeader(409)
			io.WriteString(w, `{"message":"container web is not running"}`)
		default:
			w.WriteHeader(204)
		}
	})
	a := &agent{}
	do := func(req agentapi.Request) agentapi.Response { return a.answer(context.Background(), e, req) }
	for _, req := range []agentapi.Request{{Op: "restart", Container: "../images"}, {Op: "restart"}, {Op: "rm", Container: "web"}, {Op: "", Container: "web"},
		{Op: "terminal", Container: "web", Shell: "python"}} {
		if resp := do(req); resp.Error == "" || len(asked) > 0 {
			t.Errorf("%+v: %+v %v", req, resp, asked)
		}
	}
	if resp := do(agentapi.Request{Op: "restart", Container: "web"}); resp.Error != "" || strings.Join(asked, " ") != "POST /containers/web/restart" {
		t.Errorf("restart: %+v %v", resp, asked)
	}
	if resp := do(agentapi.Request{Op: "kill", Container: "web"}); resp.Error != "container web is not running" {
		t.Errorf("kill: %+v", resp)
	}
	if resp := do(agentapi.Request{Op: "logs", Container: "web", Tail: 5}); resp.Stdout != "out\n" || resp.Stderr != "err\n" || resp.Error != "" {
		t.Errorf("logs: %+v", resp)
	}
}

func TestStats(t *testing.T) {
	var a, b engineStats
	json.Unmarshal([]byte(`{"cpu_stats":{"cpu_usage":{"total_usage":100},"system_cpu_usage":1000,"online_cpus":4}}`), &a)
	json.Unmarshal([]byte(`{"cpu_stats":{"cpu_usage":{"total_usage":150},"system_cpu_usage":2000,"online_cpus":4},
		"memory_stats":{"usage":3145728,"limit":2147483648,"stats":{"inactive_file":1048576}},"networks":{"eth0":{"rx_bytes":25000,"tx_bytes":900}},
		"blkio_stats":{"io_service_bytes_recursive":[{"op":"Read","value":1000000},{"op":"write","value":2500000}]},"pids_stats":{"current":8}}`), &b)
	var row docker.Container
	fillStats(&row, a, b)
	if row.CPU != "20.00%" || row.Memory != "2MiB / 2GiB" || row.Network != "25kB / 900B" || row.Disk != "1MB / 2.5MB" || row.PIDs != "8" {
		t.Fatalf("%+v", row)
	}
}

func TestTailBufferKeepsTheEnd(t *testing.T) {
	var b tailBuffer
	b.Write([]byte(strings.Repeat("a", maxLogs)))
	b.Write([]byte("end"))
	if len(b.b) != maxLogs || !b.cut || !strings.HasSuffix(string(b.b), "aend") {
		t.Fatalf("%d %v", len(b.b), b.cut)
	}
}
