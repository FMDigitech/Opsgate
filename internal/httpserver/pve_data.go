package httpserver

// Proxmox, sola lettura con il token di monitoraggio: ISO e template disponibili, storico di nodi e VM.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/users"
)

type pveMedia struct {
	Media     []pve.Media `json:"media"`
	Truncated bool        `json:"truncated,omitempty"`
}

// pveMediaFor elenca ISO e template, o i file di backup; usata da UI e MCP (via = chi chiama, per l'audit).
func (s *Server) pveMediaFor(r *http.Request, u *users.User, via string, id int64, backups bool) (*pveMedia, error) {
	cfg, name, err := s.PVE.Config(r.Context(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	what, read := "pve.media", cfg.Media
	if backups {
		what, read = "pve.backups", cfg.Backups
	}
	list, truncated, err := read(ctx)
	if err != nil {
		s.record(r, u, what, name, audit.OutcomeError, map[string]any{"via": via, "error": errText(err)})
		return nil, err
	}
	s.record(r, u, what, name, audit.OutcomeOK, map[string]any{"via": via, "items": len(list)})
	return &pveMedia{list, truncated}, nil
}

// pveReadFor legge qualcosa da Proxmox con il token di monitoraggio e lo registra nell'audit (what = nome dell'azione).
func pveReadFor[T any](s *Server, r *http.Request, u *users.User, via, what string, id int64, target string, read func(context.Context, *pve.Config) (T, error)) (T, error) {
	var zero T
	cfg, name, err := s.PVE.Config(r.Context(), id)
	if err != nil {
		return zero, err
	}
	if target != "" {
		name += "/" + target
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	v, err := read(ctx, cfg)
	if err != nil {
		s.record(r, u, what, name, audit.OutcomeError, map[string]any{"via": via, "error": errText(err)})
		return zero, err
	}
	s.record(r, u, what, name, audit.OutcomeOK, map[string]any{"via": via})
	return v, nil
}

func (s *Server) pveNetworksFor(r *http.Request, u *users.User, via string, id int64) (any, error) {
	return pveReadFor(s, r, u, via, "pve.networks", id, "", func(ctx context.Context, c *pve.Config) (any, error) {
		b, err := c.Networks(ctx)
		return map[string]any{"networks": b}, err
	})
}

func (s *Server) pveGuestConfigFor(r *http.Request, u *users.User, via string, id int64, vmid int) (*pve.GuestConfig, error) {
	return pveReadFor(s, r, u, via, "pve.guest_config", id, strconv.Itoa(vmid), func(ctx context.Context, c *pve.Config) (*pve.GuestConfig, error) {
		return c.GuestConfigOf(ctx, vmid)
	})
}

func (s *Server) pveTaskStatusFor(r *http.Request, u *users.User, via string, id int64, upid string) (*pve.TaskStatus, error) {
	if _, err := pve.ParseUPIDNode(upid); err != nil {
		return nil, err
	}
	return pveReadFor(s, r, u, via, "pve.task_status", id, upid, func(ctx context.Context, c *pve.Config) (*pve.TaskStatus, error) {
		return c.TaskStatus(ctx, upid)
	})
}

func (s *Server) pveSnapshotsFor(r *http.Request, u *users.User, via string, id int64, vmid int) ([]pve.Snapshot, error) {
	return pveReadFor(s, r, u, via, "pve.snapshots", id, strconv.Itoa(vmid), func(ctx context.Context, c *pve.Config) ([]pve.Snapshot, error) {
		return c.Snapshots(ctx, vmid)
	})
}

func (s *Server) pveTaskStatusHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	upid := r.PathValue("upid")
	if _, err := pve.ParseUPIDNode(upid); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	pveReply(w, func() (any, error) { return s.pveTaskStatusFor(r, u, "ui", id, upid) })
}

func (s *Server) pveSnapshotsHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	vmid, err := strconv.Atoi(r.PathValue("vmid"))
	if err != nil || vmid < 100 || vmid > 999999999 {
		writeErr(w, 400, "invalid vmid")
		return
	}
	pveReply(w, func() (any, error) { return s.pveSnapshotsFor(r, u, "ui", id, vmid) })
}

func (s *Server) pveNetworksHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	pveReply(w, func() (any, error) { return s.pveNetworksFor(r, u, "ui", id) })
}

func (s *Server) pveGuestConfigHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	vmid, err := strconv.Atoi(r.PathValue("vmid"))
	if err != nil || vmid < 100 || vmid > 999999999 {
		writeErr(w, 400, "invalid vmid")
		return
	}
	pveReply(w, func() (any, error) { return s.pveGuestConfigFor(r, u, "ui", id, vmid) })
}

func pveReply(w http.ResponseWriter, read func() (any, error)) {
	v, err := read()
	switch {
	case errors.Is(err, pve.ErrNotFound):
		writeErr(w, 404, "server not found")
	case err != nil:
		writeErr(w, 502, errText(err))
	default:
		writeJSON(w, 200, v)
	}
}

// pveCluster è un server Proxmox nella vista multi-cluster: o la panoramica o l'errore, mai tutta la vista in errore.
type pveCluster struct {
	ID         int64         `json:"id"`
	Name       string        `json:"name"`
	CanOperate bool          `json:"can_operate"`
	Overview   *pve.Overview `json:"overview,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// pveAll legge tutti i server registrati in parallelo; un server che non risponde compare con il suo errore.
func (s *Server) pveAll(r *http.Request, u *users.User, via string) ([]pveCluster, error) {
	list, err := s.PVE.List(r.Context())
	if err != nil {
		return nil, errors.New("could not list Proxmox servers")
	}
	out := make([]pveCluster, len(list))
	var wg sync.WaitGroup
	for i, v := range list {
		out[i] = pveCluster{ID: v.ID, Name: v.Name, CanOperate: v.CanOperate}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ov, err := s.pveOverview(r, u, via, v.ID); err != nil {
				out[i].Error = errText(err)
			} else {
				out[i].Overview = ov
			}
		}()
	}
	wg.Wait()
	return out, nil
}

func (s *Server) pveAllHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	all, err := s.pveAll(r, u, "ui")
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, all)
}

// pveStatsFor legge lo storico di una VM (vmid > 0) o di un nodo.
func (s *Server) pveStatsFor(r *http.Request, u *users.User, via string, id int64, vmid int, node, timeframe string) ([]pve.Point, error) {
	cfg, name, err := s.PVE.Config(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if timeframe == "" {
		timeframe = "hour"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	pts, err := cfg.Stats(ctx, vmid, node, timeframe)
	target := name + "/" + node
	if vmid > 0 {
		target = name + "/" + strconv.Itoa(vmid)
	}
	if err != nil {
		s.record(r, u, "pve.stats", target, audit.OutcomeError, map[string]any{"via": via, "error": errText(err)})
		return nil, err
	}
	s.record(r, u, "pve.stats", target, audit.OutcomeOK, map[string]any{"via": via, "timeframe": timeframe, "points": len(pts)})
	return pts, nil
}

func (s *Server) pveMediaHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	m, err := s.pveMediaFor(r, u, "ui", id, strings.HasSuffix(r.URL.Path, "/backups"))
	switch {
	case errors.Is(err, pve.ErrNotFound):
		writeErr(w, 404, "server not found")
	case err != nil:
		writeErr(w, 502, errText(err))
	default:
		writeJSON(w, 200, m)
	}
}

func (s *Server) pveStatsHandler(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	vmid := 0
	if v := q.Get("vmid"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 100 || n > 999999999 {
			writeErr(w, 400, "invalid vmid")
			return
		}
		vmid = n
	}
	if vmid == 0 && q.Get("node") == "" {
		writeErr(w, 400, "give vmid or node")
		return
	}
	pts, err := s.pveStatsFor(r, u, "ui", id, vmid, q.Get("node"), q.Get("timeframe"))
	switch {
	case errors.Is(err, pve.ErrNotFound):
		writeErr(w, 404, "server not found")
	case err != nil:
		writeErr(w, 502, errText(err))
	default:
		writeJSON(w, 200, pts)
	}
}
