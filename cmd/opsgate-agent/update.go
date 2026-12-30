package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

// update replaces this program with a signed, newer one and starts it. It returns only if that did not work, with the
// old program still in place.
func (a *agent) update(ctx context.Context, version string) error {
	program, err := a.download(ctx, version)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	next := filepath.Join(filepath.Dir(exe), ".opsgate-agent.new") // same folder, so the rename is atomic
	defer os.Remove(next)
	if err := os.WriteFile(next, program, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(next, 0o755); err != nil {
		return err
	}
	// The new one takes over only after it has talked to OpsGate.
	tctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(tctx, next, "once").CombinedOutput(); err != nil {
		return fmt.Errorf("the new version does not work here: %w: %.200s", err, strings.TrimSpace(string(out)))
	}
	if err := os.Rename(next, exe); err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}

// download returns the program only if its signature is good for that version and this architecture.
func (a *agent) download(ctx context.Context, version string) ([]byte, error) {
	if !agentapi.Newer(version, agentapi.Version) {
		return nil, errors.New("not a newer version")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL+"/api/agent/binary/"+runtime.GOARCH, nil)
	if err != nil {
		return nil, err
	}
	client := *a.client
	client.Timeout = 0 // the context has its own
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: OpsGate answered %s", resp.Status)
	}
	const limit = 100 << 20
	program, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	if len(program) > limit {
		return nil, errors.New("download: too large")
	}
	return program, agentapi.Verify(agentapi.ReleaseKeys, version, runtime.GOARCH, program, resp.Header.Get("X-OpsGate-Signature"))
}
