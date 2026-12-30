package httpserver

// Kubernetes: il kubeconfig sta cifrato nel DB e non torna mai al browser.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/k8s"
	"github.com/FMDigitech/opsgate/internal/users"
)

func (s *Server) listClusters(w http.ResponseWriter, r *http.Request, _ *users.User) {
	list, err := s.K8s.List(r.Context())
	if err != nil {
		s.Log.Error("k8s list", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createCluster(w http.ResponseWriter, r *http.Request, u *users.User) {
	var req struct {
		Name, Kubeconfig string
		Managed          bool
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	// si prova il collegamento prima di salvare: un kubeconfig sbagliato si scopre subito
	if cfg, err := k8s.ParseKubeconfig([]byte(req.Kubeconfig)); err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if err := cfg.Check(ctx); err != nil {
			s.record(r, u, "k8s.cluster_create", req.Name, audit.OutcomeError, map[string]any{"error": errText(err)})
			writeErr(w, 400, "cannot reach the cluster: "+errText(err))
			return
		}
	}
	c, err := s.K8s.Create(r.Context(), req.Name, req.Kubeconfig, u.ID, req.Managed)
	switch {
	case errors.Is(err, k8s.ErrInvalid):
		writeErr(w, 400, strings.TrimPrefix(strings.ReplaceAll(err.Error(), "\n", ": "), k8s.ErrInvalid.Error()+": "))
	case errors.Is(err, k8s.ErrNameTaken):
		writeErr(w, 409, "name already in use")
	case err != nil:
		s.Log.Error("k8s create", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "k8s.cluster_create", c.Name, audit.OutcomeOK, map[string]any{"server": c.Server, "managed": req.Managed})
		writeJSON(w, 201, c)
	}
}

func (s *Server) deleteCluster(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	name, err := s.K8s.Delete(r.Context(), id)
	switch {
	case errors.Is(err, k8s.ErrNotFound):
		writeErr(w, 404, "cluster not found")
	case err != nil:
		s.Log.Error("k8s delete", "error", err)
		writeErr(w, 500, "internal error")
	default:
		s.record(r, u, "k8s.cluster_delete", name, audit.OutcomeOK, nil)
		w.WriteHeader(http.StatusNoContent)
	}
}

// k8sOverview legge nodi, namespace e pod; usata da UI e MCP (via = chi chiama, per l'audit).
func (s *Server) k8sOverview(r *http.Request, u *users.User, via string, id int64) (*k8s.Overview, error) {
	cfg, name, err := s.K8s.Config(r.Context(), id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ov, err := cfg.Overview(ctx)
	if err != nil {
		s.record(r, u, "k8s.overview", name, audit.OutcomeError, map[string]any{"via": via, "error": errText(err)})
		return nil, err
	}
	s.record(r, u, "k8s.overview", name, audit.OutcomeOK, map[string]any{"via": via, "pods": len(ov.Pods)})
	return ov, nil
}

func (s *Server) clusterOverview(w http.ResponseWriter, r *http.Request, u *users.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ov, err := s.k8sOverview(r, u, "ui", id)
	switch {
	case errors.Is(err, k8s.ErrNotFound):
		writeErr(w, 404, "cluster not found")
	case err != nil:
		writeErr(w, 502, errText(err))
	default:
		writeJSON(w, 200, ov)
	}
}
