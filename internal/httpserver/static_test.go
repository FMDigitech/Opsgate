package httpserver

import (
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestStaticCacheHeaders(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"monitoring/index.html", "monitoring/index.txt", "_next/static/chunks/a.js"} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := staticHandler(dir, slog.Default())
	for url, want := range map[string]string{
		"/monitoring/":              "no-store",
		"/monitoring/index.txt":     "no-store",
		"/_next/static/chunks/a.js": "public, max-age=31536000, immutable",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
		if got := rec.Header().Get("Cache-Control"); rec.Code != 200 || got != want {
			t.Errorf("%s: status %d, Cache-Control %q, want %q", url, rec.Code, got, want)
		}
	}
}
