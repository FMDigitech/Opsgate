package httpserver

import (
	"net/http"

	"github.com/FMDigitech/opsgate/internal/approvals"
	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/backup"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/policy"
	"github.com/FMDigitech/opsgate/internal/users"
)

type dashboardSummary struct {
	Version string `json:"version"`
	Hosts   struct {
		Total        int `json:"total"`
		Trusted      int `json:"trusted"`
		Restricted   int `json:"restricted"`
		NoCredential int `json:"no_credential"`
	} `json:"hosts"`
	Approvals struct {
		PendingCount int                  `json:"pending_count"`
		Pending      []approvals.Approval `json:"pending"`
	} `json:"approvals"`
	Monitoring struct {
		TargetsTotal int                 `json:"targets_total"`
		TargetsOK    int                 `json:"targets_ok"`
		TargetsError int                 `json:"targets_error"`
		ChecksTotal  int                 `json:"checks_total"`
		ChecksUp     int                 `json:"checks_up"`
		ChecksDown   int                 `json:"checks_down"`
		AlertsFiring int                 `json:"alerts_firing"`
		FiringRules  []monitor.AlertRule `json:"firing_rules"`
		Problems     []monitor.Service   `json:"problems"`
	} `json:"monitoring"`
	Backups struct {
		JobsTotal      int `json:"jobs_total"`
		LastOK         int `json:"last_ok"`
		LastFailed     int `json:"last_failed"`
		VerifiedOK     int `json:"verified_ok"`
		VerifiedFailed int `json:"verified_failed"`
	} `json:"backups"`
	ProxmoxServers int           `json:"proxmox_servers"`
	K8sClusters    int           `json:"k8s_clusters"`
	RecentAudit    []audit.Entry `json:"recent_audit"`
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request, u *users.User) {
	ctx := r.Context()
	var out dashboardSummary
	out.Version = Version
	out.Approvals.Pending = []approvals.Approval{}
	out.Monitoring.FiringRules = []monitor.AlertRule{}
	out.Monitoring.Problems = []monitor.Service{}
	out.RecentAudit = []audit.Entry{}

	if hosts, err := s.hostsFor(ctx, u); err == nil && u.CanUse("hosts") {
		out.Hosts.Total = len(hosts)
		for _, h := range hosts {
			if h.Profile == policy.ProfileTrusted {
				out.Hosts.Trusted++
			} else {
				out.Hosts.Restricted++
			}
			if h.CredentialID == 0 {
				out.Hosts.NoCredential++
			}
		}
	}

	if u.Role != users.RoleReadonly {
		if list, err := s.Approvals.List(ctx, 50); err == nil {
			for _, a := range list {
				if a.Status != approvals.StatusPending {
					continue
				}
				if u.Role != users.RoleAdmin && a.UserID != u.ID {
					continue
				}
				out.Approvals.PendingCount++
				if len(out.Approvals.Pending) < 5 {
					out.Approvals.Pending = append(out.Approvals.Pending, a)
				}
			}
		}
	}

	if s.Monitor != nil && u.CanUse("monitoring") {
		if targets, err := s.monitorTargets(ctx, u); err == nil {
			out.Monitoring.TargetsTotal = len(targets)
			for _, t := range targets {
				switch t.LastStatus {
				case "ok":
					out.Monitoring.TargetsOK++
				case "error":
					out.Monitoring.TargetsError++
				}
			}
		}
		if checks, err := s.monitorChecks(ctx, u); err == nil {
			out.Monitoring.ChecksTotal = len(checks)
			for _, c := range checks {
				switch c.LastStatus {
				case "up":
					out.Monitoring.ChecksUp++
				case "down":
					out.Monitoring.ChecksDown++
				}
			}
		}
		if problems, err := s.monitorProblems(ctx, u); err == nil {
			for _, p := range problems {
				if p.Kind == "host" { // already among the targets in error
					continue
				}
				out.Monitoring.AlertsFiring++
				if len(out.Monitoring.Problems) < 5 {
					out.Monitoring.Problems = append(out.Monitoring.Problems, p)
				}
			}
		}
		if rules, err := s.alertRules(ctx, u); err == nil {
			for _, rl := range rules {
				if rl.Enabled && rl.State == "firing" {
					out.Monitoring.AlertsFiring += len(rl.Firing)
					if len(out.Monitoring.FiringRules) < 5 {
						out.Monitoring.FiringRules = append(out.Monitoring.FiringRules, rl)
					}
				}
			}
		}
	}

	if s.Backups != nil && u.CanUse("backups") {
		if jobs, err := s.backupJobs(ctx, u); err == nil {
			out.Backups.JobsTotal = len(jobs)
			for _, j := range jobs {
				switch j.LastBackupStatus {
				case backup.RunOK:
					out.Backups.LastOK++
				case backup.RunFailed:
					out.Backups.LastFailed++
				}
				switch j.LastVerifyStatus {
				case backup.VerifyVerified:
					out.Backups.VerifiedOK++
				case backup.VerifyFailed:
					out.Backups.VerifiedFailed++
				}
			}
		}
	}

	if s.PVE != nil && u.CanUse("proxmox") {
		if servers, err := s.PVE.List(ctx); err == nil {
			out.ProxmoxServers = len(servers)
		}
	}
	if s.K8s != nil && u.CanUse("kubernetes") {
		if clusters, err := s.K8s.List(ctx); err == nil {
			out.K8sClusters = len(clusters)
		}
	}
	if u.CanUse("audit") {
		if entries, err := s.auditFor(ctx, u, audit.Filter{Limit: 8}); err == nil {
			out.RecentAudit = entries
		}
	}

	writeJSON(w, 200, out)
}
