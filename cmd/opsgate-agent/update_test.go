package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

// The server is not trusted for the program: only a good signature for the version asked is.
func TestDownload(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	defer func(old string) { agentapi.ReleaseKeys = old }(agentapi.ReleaseKeys)
	agentapi.ReleaseKeys = base64.StdEncoding.EncodeToString(pub)
	n, _ := strconv.Atoi(agentapi.Version)
	next := strconv.Itoa(n + 1)
	body, sig := "program", agentapi.Sign(key, next, runtime.GOARCH, []byte("program"))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agent/binary/"+runtime.GOARCH {
			t.Errorf("path %s", r.URL.Path)
		}
		w.Header().Set("X-OpsGate-Signature", sig)
		w.Write([]byte(body))
	}))
	defer ts.Close()
	a := &agent{URL: ts.URL, client: &http.Client{}}
	if b, err := a.download(context.Background(), next); err != nil || string(b) != body {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := a.download(context.Background(), agentapi.Version); err == nil {
		t.Fatal("the same version was downloaded again")
	}
	if _, err := a.download(context.Background(), strconv.Itoa(n+2)); err == nil {
		t.Fatal("a signature for another version was accepted")
	}
	body = "tampered"
	if _, err := a.download(context.Background(), next); err == nil {
		t.Fatal("a changed program was accepted")
	}
}

func TestDatabases(t *testing.T) {
	list := []agentapi.Database{
		{Name: "off", Engine: agentapi.PostgreSQL, Host: "127.0.0.1", Port: 1, User: "u", Password: `it's a \secret`, DBName: "d"},
		{Name: "off2", Engine: agentapi.MySQL, Host: "127.0.0.1", Port: 1, User: "u", Password: "hidden-pw"},
		{Name: "odd", Engine: "oracle"},
	}
	if url := os.Getenv("DATABASE_URL"); url != "" {
		c, err := pgx.ParseConfig(url)
		if err != nil {
			t.Fatal(err)
		}
		list = append(list, agentapi.Database{Name: "real", Engine: agentapi.PostgreSQL, Host: c.Host, Port: int(c.Port), User: c.User, Password: c.Password, DBName: c.Database})
	}
	out := databases(context.Background(), list)
	lines := strings.Split(out, "\n")
	if len(lines) != len(list) || strings.Contains(out, "secret") || strings.Contains(out, "hidden-pw") {
		t.Fatalf("%s", out)
	}
	for i, line := range lines {
		f := strings.Split(line, "\t")
		if want := map[bool]string{true: "up", false: "down"}[list[i].Name == "real"]; len(f) != 7 || f[0] != list[i].Name || f[2] != want || f[3] == "" {
			t.Errorf("%q", f)
		}
		if list[i].Name == "real" && (f[4] == "0" || f[5] == "0" || f[6] != "") {
			t.Errorf("%q", f)
		}
	}
}
