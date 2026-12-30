package httpserver

import (
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"
)

// staticHandler serve l'export statico di Next.js (pagine come login.html o login/index.html).
// Restituisce nil se la cartella non esiste: in quel caso il server espone solo l'API.
func staticHandler(dir string, log *slog.Logger) http.Handler {
	if dir == "" {
		return nil
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		log.Warn("web directory not found, serving API only", "dir", dir)
		return nil
	}
	fsys := os.DirFS(dir)
	isFile := func(name string) bool {
		info, err := fs.Stat(fsys, name)
		return err == nil && !info.IsDir()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		for _, c := range []string{name, name + ".html", path.Join(name, "index.html")} {
			if c != "" && c != ".html" && isFile(c) {
				if strings.HasPrefix(name, "_next/static/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					// Pages name the chunks of one build: a cached page mixes two builds after an update or a rollback.
					w.Header().Set("Cache-Control", "no-store")
				}
				http.ServeFileFS(w, r, fsys, c)
				return
			}
		}
		if isFile("404.html") {
			if f, err := fs.ReadFile(fsys, "404.html"); err == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusNotFound)
				w.Write(f)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		http.NotFound(w, r)
	})
}
