package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// No database needed: status is what decides whether an update is offered and applied.
func TestUpdateStatus(t *testing.T) {
	calls, tag := 0, "v0.2.0"
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Write([]byte(`{"tag_name":"` + tag + `","html_url":"javascript:alert(1)"}`))
	}))
	defer github.Close()
	defer func(v string) { Version = v }(Version)

	dir := t.TempDir()
	newServer := func() *Server { return &Server{Deps: Deps{DataDir: dir, ReleaseURL: github.URL}} }
	ctx := context.Background()

	Version = "dev"
	if st := newServer().updateStatus(ctx); st.Available || calls != 0 {
		t.Fatalf("dev build must not check: %+v, %d calls", st, calls)
	}

	Version = "0.1.0"
	s := newServer()
	st := s.updateStatus(ctx)
	if !st.Available || st.Latest != "0.2.0" || st.URL != "" || st.CanApply {
		t.Fatalf("unexpected status: %+v", st)
	}
	if s.updateStatus(ctx); calls != 1 {
		t.Fatalf("release not cached: %d calls", calls)
	}

	alive := filepath.Join(dir, "updater.alive")
	if err := os.WriteFile(alive, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !s.updateStatus(ctx).CanApply {
		t.Fatal("fresh heartbeat must allow applying")
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(alive, old, old); err != nil {
		t.Fatal(err)
	}
	if s.updateStatus(ctx).CanApply {
		t.Fatal("stale heartbeat must not allow applying")
	}

	for _, v := range []string{"0.2.0", "0.10.0"} {
		Version = v
		if newServer().updateStatus(ctx).Available {
			t.Fatalf("%s must not be offered 0.2.0", v)
		}
	}
	tag = "0.2.0; rm -rf /"
	Version = "0.1.0"
	if st := newServer().updateStatus(ctx); st.Available || st.Latest != "" || st.Error == "" {
		t.Fatalf("bad tag accepted: %+v", st)
	}
}
