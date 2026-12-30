package httpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/users"
)

// Updates from the web UI. OpsGate never touches Docker: it writes the wanted version to DataDir/update-request
// and the separate updater container (docker/updater.sh) does the rest.

const latestReleaseURL = "https://api.github.com/repos/FMDigitech/Opsgate/releases/latest"

var semverRE = regexp.MustCompile(`^v?(\d{1,6})\.(\d{1,6})\.(\d{1,6})$`)

type release struct {
	mu      sync.Mutex
	until   time.Time
	version string
	url     string
	err     string
}

type updateStatus struct {
	Current     string `json:"current"`
	Latest      string `json:"latest,omitempty"`
	URL         string `json:"url,omitempty"`
	Available   bool   `json:"available"`
	CanApply    bool   `json:"can_apply"` // the updater container is running
	Error       string `json:"error,omitempty"`
	UpdateError string `json:"update_error,omitempty"` // the last update attempt failed
}

func parseVersion(v string) []int {
	m := semverRE.FindStringSubmatch(v)
	if m == nil {
		return nil
	}
	out := make([]int, 3)
	for i := range out {
		out[i], _ = strconv.Atoi(m[i+1])
	}
	return out
}

// latestRelease asks GitHub at most once an hour (5 minutes after a failure): the anonymous API is rate limited.
func (s *Server) latestRelease(ctx context.Context) (version, url, failure string) {
	c := &s.release
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.until) {
		return c.version, c.url, c.err
	}
	version, url, err := fetchRelease(ctx, cmp.Or(s.ReleaseURL, latestReleaseURL))
	c.version, c.url, c.err, c.until = version, url, "", time.Now().Add(time.Hour)
	if err != nil {
		c.err, c.until = "update check failed: "+err.Error(), time.Now().Add(5*time.Minute)
	}
	return c.version, c.url, c.err
}

func fetchRelease(ctx context.Context, endpoint string) (version, url string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "opsgate")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("GitHub answered %d", res.StatusCode)
	}
	var body struct {
		Tag string `json:"tag_name"`
		URL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body); err != nil {
		return "", "", err
	}
	if parseVersion(body.Tag) == nil {
		return "", "", fmt.Errorf("unexpected release tag %q", body.Tag)
	}
	if !strings.HasPrefix(body.URL, "https://github.com/") { // it becomes a link in the UI
		body.URL = ""
	}
	return strings.TrimPrefix(body.Tag, "v"), body.URL, nil
}

func (s *Server) updateStatus(ctx context.Context) updateStatus {
	out := updateStatus{Current: Version}
	if info, err := os.Stat(filepath.Join(s.DataDir, "updater.alive")); err == nil {
		out.CanApply = time.Since(info.ModTime()) < 30*time.Second
	}
	if msg, err := os.ReadFile(filepath.Join(s.DataDir, "update-error")); err == nil {
		out.UpdateError = strings.TrimSpace(string(msg[:min(len(msg), 300)]))
	}
	current := parseVersion(Version)
	if current == nil { // source build ("dev"): nothing to compare with, no outbound request
		return out
	}
	out.Latest, out.URL, out.Error = s.latestRelease(ctx)
	out.Available = out.Latest != "" && slices.Compare(parseVersion(out.Latest), current) > 0
	return out
}

func (s *Server) getUpdate(w http.ResponseWriter, r *http.Request, _ *users.User) {
	writeJSON(w, 200, s.updateStatus(r.Context()))
}

// applyUpdate takes no input: the version is the one the server itself read from GitHub.
func (s *Server) applyUpdate(w http.ResponseWriter, r *http.Request, u *users.User) {
	st := s.updateStatus(r.Context())
	if !st.Available || !st.CanApply {
		writeErr(w, 409, "no update can be applied")
		return
	}
	if err := s.record(r, u, "system.update", st.Latest, audit.OutcomeOK, map[string]any{"from": st.Current}); err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	_ = os.Remove(filepath.Join(s.DataDir, "update-error"))
	request := filepath.Join(s.DataDir, "update-request")
	err := os.WriteFile(request+".tmp", []byte(st.Latest+"\n"), 0o600)
	if err == nil {
		err = os.Rename(request+".tmp", request) // the updater never sees a half-written file
	}
	if err != nil {
		s.Log.Error("update request failed", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 202, map[string]string{"version": st.Latest})
}
