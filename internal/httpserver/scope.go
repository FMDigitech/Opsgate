package httpserver

// Limits given by the directory groups (users.Access): sections are checked once per request on the route pattern and
// once per AI/MCP tool; hosts are checked wherever data of a host is read or used, through the helpers below.
// What is out of reach answers "not found", like something that does not exist.

import (
	"context"
	"slices"
	"strings"

	"github.com/FMDigitech/opsgate/internal/audit"
	"github.com/FMDigitech/opsgate/internal/backup"
	"github.com/FMDigitech/opsgate/internal/credentials"
	"github.com/FMDigitech/opsgate/internal/inventory"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/runs"
	"github.com/FMDigitech/opsgate/internal/users"
)

// routeSections maps the API to the sections, most specific prefix first; "" = open to every signed-in person.
var routeSections = []struct{ prefix, section string }{
	{"/api/auth/", ""}, {"/api/dashboard", ""}, {"/api/approvals", ""},
	{"/api/hosts/{id}/containers/", "containers"}, {"/api/containers", "containers"},
	{"/api/hosts", "hosts"}, {"/api/folders", "hosts"}, {"/api/groups", "hosts"}, {"/api/tags", "hosts"}, {"/api/exec", "hosts"},
	{"/api/k8s/", "kubernetes"}, {"/api/pve/", "proxmox"}, {"/api/backups/", "backups"}, {"/api/monitoring/", "monitoring"},
	{"/api/audit", "audit"}, {"/api/ai/", "ai"}, {"/api/chat", "ai"}, {"/api/credentials", "credentials"},
	{"/api/users", adminOnly}, {"/api/realms", adminOnly}, {"/api/tokens", adminOnly}, {"/api/update", adminOnly},
}

// adminOnly is in no one's section list: only administrators, who have no limits, get through.
const adminOnly = "admin"

// routeSection gives the section of a registered pattern ("GET /api/hosts/{id}/files"). A route missing from the
// table is closed to limited people; TestEveryRouteHasASection fails when one is forgotten.
func routeSection(pattern string) (section string, known bool) {
	_, path, _ := strings.Cut(pattern, " ")
	for _, rs := range routeSections {
		if strings.HasPrefix(path, rs.prefix) {
			return rs.section, true
		}
	}
	return adminOnly, false
}

func canUseRoute(u *users.User, pattern string) bool {
	section, _ := routeSection(pattern)
	return section == "" || u.CanUse(section)
}

// toolSections maps the AI/MCP tools to the sections; a missing one is closed to limited people.
var toolSections = map[string]string{
	"check_command": "", "get_job": "", "list_pending_approvals": "",
	"list_hosts": "hosts", "run_command": "hosts", "run_on_hosts": "hosts", "host_stats": "hosts", "get_logs": "hosts",
	"list_dir": "hosts", "read_file": "hosts", "write_file": "hosts", "make_dir": "hosts", "rename_path": "hosts", "delete_path": "hosts",
	"list_containers": "containers", "container_logs": "containers", "container_action": "containers",
	"k8s_overview": "kubernetes",
	"pve_overview": "proxmox", "pve_media": "proxmox", "pve_networks": "proxmox", "pve_guest_config": "proxmox", "pve_stats": "proxmox",
	"pve_backups": "proxmox", "pve_task_status": "proxmox", "pve_snapshots": "proxmox", "pve_action": "proxmox", "pve_create": "proxmox",
	"list_backup_jobs": "backups", "list_backups": "backups", "get_backup_verifications": "backups", "run_backup": "backups", "verify_backup": "backups",
	"fleet_overview": "monitoring", "metric_history": "monitoring", "recent_errors": "monitoring", "list_services": "monitoring", "list_alerts": "monitoring",
	"audit_recent": "audit",
}

func canUseTool(u *users.User, name string) bool {
	section, known := toolSections[name]
	if !known {
		section = adminOnly
	}
	return section == "" || u.CanUse(section)
}

// toolsFor lists the tools a person can call.
func toolsFor(u *users.User) []mcpTool {
	return filtered(slices.Clone(mcpTools), func(t mcpTool) bool { return canUseTool(u, t.Name) })
}

func filtered[T any](list []T, keep func(T) bool) []T {
	return slices.DeleteFunc(list, func(v T) bool { return !keep(v) })
}

// --- Hosts ---

// scopedFolders gives the folders a person sees, those below included; nil = no limit.
func (s *Server) scopedFolders(ctx context.Context, u *users.User) (map[int64]bool, error) {
	if !u.FolderLimited() {
		return nil, nil
	}
	folders, err := s.Inventory.ListFolders(ctx)
	if err != nil {
		return nil, err
	}
	in := map[int64]bool{}
	for grew := true; grew; { // one level deeper at each turn
		grew = false
		for _, f := range folders {
			if !in[f.ID] && (slices.Contains(u.FolderIDs, f.ID) || (f.ParentID != nil && in[*f.ParentID])) {
				in[f.ID], grew = true, true
			}
		}
	}
	return in, nil
}

func hostInFolders(h *inventory.Host, folders map[int64]bool) bool {
	return folders == nil || (h.FolderID != nil && folders[*h.FolderID])
}

// hostFor is Inventory.GetHost within the limits of the person.
func (s *Server) hostFor(ctx context.Context, u *users.User, id int64) (*inventory.Host, error) {
	folders, err := s.scopedFolders(ctx, u)
	if err != nil {
		return nil, err
	}
	h, err := s.Inventory.GetHost(ctx, id)
	if err == nil && !hostInFolders(h, folders) {
		return nil, inventory.ErrNotFound
	}
	return h, err
}

// hostsFor is Inventory.ListHosts within the limits of the person.
func (s *Server) hostsFor(ctx context.Context, u *users.User) ([]inventory.Host, error) {
	folders, err := s.scopedFolders(ctx, u)
	if err != nil {
		return nil, err
	}
	hosts, err := s.Inventory.ListHosts(ctx)
	return filtered(hosts, func(h inventory.Host) bool { return hostInFolders(&h, folders) }), err
}

// idSet is a set of visible ids; nil = everything is visible.
type idSet map[int64]bool

func (v idSet) has(id int64) bool { return v == nil || v[id] }

func (s *Server) hostIDs(ctx context.Context, u *users.User) (idSet, error) {
	if !u.FolderLimited() {
		return nil, nil
	}
	hosts, err := s.hostsFor(ctx, u)
	set := idSet{}
	for _, h := range hosts {
		set[h.ID] = true
	}
	return set, err
}

func (s *Server) foldersFor(ctx context.Context, u *users.User) ([]inventory.Folder, error) {
	in, err := s.scopedFolders(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.Inventory.ListFolders(ctx)
	if in == nil || err != nil {
		return list, err
	}
	list = filtered(list, func(f inventory.Folder) bool { return in[f.ID] })
	for i := range list {
		if p := list[i].ParentID; p != nil && !in[*p] {
			list[i].ParentID = nil // the folder given to the group is the top of what they see
		}
	}
	return list, nil
}

// groupsFor and tagsFor: a folder-limited person sees only those of their own hosts.
func (s *Server) groupsFor(ctx context.Context, u *users.User) ([]inventory.Group, error) {
	list, err := s.Inventory.ListGroups(ctx)
	if err != nil || !u.FolderLimited() {
		return list, err
	}
	hosts, err := s.hostsFor(ctx, u)
	return filtered(list, func(g inventory.Group) bool {
		return slices.ContainsFunc(hosts, func(h inventory.Host) bool { return h.GroupID != nil && *h.GroupID == g.ID })
	}), err
}

func (s *Server) tagsFor(ctx context.Context, u *users.User) ([]inventory.Tag, error) {
	list, err := s.Inventory.ListTags(ctx)
	if err != nil || !u.FolderLimited() {
		return list, err
	}
	hosts, err := s.hostsFor(ctx, u)
	return filtered(list, func(t inventory.Tag) bool {
		return slices.ContainsFunc(hosts, func(h inventory.Host) bool {
			return slices.ContainsFunc(h.Tags, func(x inventory.Tag) bool { return x.ID == t.ID })
		})
	}), err
}

func (s *Server) credentialsFor(ctx context.Context, u *users.User) ([]credentials.Credential, error) {
	list, err := s.Creds.List(ctx)
	if err != nil || !u.FolderLimited() {
		return list, err
	}
	hosts, err := s.hostsFor(ctx, u)
	used := map[int64]int{}
	for _, h := range hosts {
		used[h.CredentialID]++
	}
	for i := range list {
		list[i].HostCount = used[list[i].ID]
	}
	return filtered(list, func(c credentials.Credential) bool { return used[c.ID] > 0 }), err
}

// auditFor: the entries name hosts and people as free text, so a folder-limited person sees only their own.
func (s *Server) auditFor(ctx context.Context, u *users.User, f audit.Filter) ([]audit.Entry, error) {
	if u.FolderLimited() {
		f.ActorID = u.ID
	}
	return s.Audit.Query(ctx, f)
}

func (s *Server) failedRunsFor(ctx context.Context, u *users.User, limit int) ([]runs.Run, error) {
	hosts, err := s.hostIDs(ctx, u)
	if err != nil || !u.CanUse("hosts") {
		return []runs.Run{}, err
	}
	list, err := s.Runs.ListRecentFailures(ctx, fetchLimit(hosts, limit, 50))
	return clipList(filtered(list, func(r runs.Run) bool { return hosts.has(r.HostID) }), limit), err
}

// fetchLimit reads as many rows as the store allows when they are filtered afterwards.
// shortcut: only the latest `most` rows are looked at, so a folder-limited person can miss older ones on a busy
// fleet; filter in SQL if that happens.
func fetchLimit(set idSet, limit, most int) int {
	if set == nil {
		return limit
	}
	return most
}

func clipList[T any](list []T, limit int) []T {
	if limit > 0 && len(list) > limit {
		return list[:limit]
	}
	return list
}

// --- Monitoring ---

func (s *Server) monitorTargets(ctx context.Context, u *users.User) ([]monitor.Target, error) {
	hosts, err := s.hostIDs(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.Monitor.Store.ListTargets(ctx)
	return filtered(list, func(t monitor.Target) bool {
		// a target without a host cannot be placed in a folder
		return hosts == nil || (t.HostID != nil && hosts[*t.HostID])
	}), err
}

func (s *Server) monitorProblems(ctx context.Context, u *users.User) ([]monitor.Service, error) {
	_, targets, err := s.monitorScope(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.Monitor.Store.Problems(ctx)
	return filtered(list, func(v monitor.Service) bool { return targets.has(v.TargetID) }), err
}

func (s *Server) monitorChecks(ctx context.Context, u *users.User) ([]monitor.ServiceCheck, error) {
	hosts, targets, err := s.monitorScope(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.Monitor.Store.ListChecks(ctx)
	return filtered(list, func(c monitor.ServiceCheck) bool { return checkVisible(c, hosts, targets) }), err
}

func checkVisible(c monitor.ServiceCheck, hosts, targets idSet) bool {
	return hosts == nil || ((c.HostID != nil || c.TargetID != nil) &&
		(c.HostID == nil || hosts[*c.HostID]) && (c.TargetID == nil || targets[*c.TargetID]))
}

// monitorScope gives the visible hosts and monitoring targets.
func (s *Server) monitorScope(ctx context.Context, u *users.User) (hosts, targets idSet, err error) {
	if !u.FolderLimited() {
		return nil, nil, nil
	}
	if hosts, err = s.hostIDs(ctx, u); err != nil {
		return
	}
	list, err := s.monitorTargets(ctx, u)
	targets = idSet{}
	for _, t := range list {
		targets[t.ID] = true
	}
	return hosts, targets, err
}

// alertScope tells whether an alert about a target and/or a check is visible.
func (s *Server) alertScope(ctx context.Context, u *users.User) (func(target, check *int64) bool, error) {
	if !u.FolderLimited() {
		return func(_, _ *int64) bool { return true }, nil
	}
	_, targets, err := s.monitorScope(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.monitorChecks(ctx, u)
	checks := idSet{}
	for _, c := range list {
		checks[c.ID] = true
	}
	return func(target, check *int64) bool {
		return (target != nil || check != nil) && (target == nil || targets[*target]) && (check == nil || checks[*check])
	}, err
}

func (s *Server) alertRules(ctx context.Context, u *users.User) ([]monitor.AlertRule, error) {
	visible, err := s.alertScope(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.Monitor.Store.ListRules(ctx)
	return filtered(list, func(r monitor.AlertRule) bool { return visible(r.TargetID, r.CheckID) }), err
}

func (s *Server) alertEvents(ctx context.Context, u *users.User, status string, limit int) ([]monitor.AlertEvent, error) {
	visible, err := s.alertScope(ctx, u)
	if err != nil {
		return nil, err
	}
	fetch := limit
	if u.FolderLimited() {
		fetch = 200 // see fetchLimit
	}
	list, err := s.Monitor.Store.ListAlertEvents(ctx, status, fetch)
	return clipList(filtered(list, func(e monitor.AlertEvent) bool { return visible(e.TargetID, e.CheckID) }), limit), err
}

func (s *Server) canUseTarget(ctx context.Context, u *users.User, id int64) error {
	_, targets, err := s.monitorScope(ctx, u)
	if err == nil && !targets.has(id) {
		err = monitor.ErrNotFound
	}
	return err
}

func (s *Server) canUseCheck(ctx context.Context, u *users.User, id int64) error {
	if !u.FolderLimited() {
		return nil
	}
	list, err := s.monitorChecks(ctx, u)
	if err == nil && !slices.ContainsFunc(list, func(c monitor.ServiceCheck) bool { return c.ID == id }) {
		err = monitor.ErrNotFound
	}
	return err
}

// --- Backups ---

func (s *Server) backupJobs(ctx context.Context, u *users.User) ([]backup.Job, error) {
	hosts, err := s.hostIDs(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.Backups.Store.ListJobs(ctx)
	return filtered(list, func(j backup.Job) bool { return hosts.has(j.HostID) }), err
}

func (s *Server) backupJobIDs(ctx context.Context, u *users.User) (idSet, error) {
	if !u.FolderLimited() {
		return nil, nil
	}
	jobs, err := s.backupJobs(ctx, u)
	set := idSet{}
	for _, j := range jobs {
		set[j.ID] = true
	}
	return set, err
}

func (s *Server) canUseJob(ctx context.Context, u *users.User, id int64) error {
	jobs, err := s.backupJobIDs(ctx, u)
	if err == nil && !jobs.has(id) {
		err = backup.ErrNotFound
	}
	return err
}

func (s *Server) canUseBackupRun(ctx context.Context, u *users.User, id int64) error {
	run, err := s.Backups.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	return s.canUseJob(ctx, u, run.JobID)
}

func (s *Server) backupTargets(ctx context.Context, u *users.User) ([]backup.Target, error) {
	list, err := s.Backups.Store.ListTargets(ctx)
	if err != nil || !u.FolderLimited() {
		return list, err
	}
	jobs, err := s.backupJobs(ctx, u)
	return filtered(list, func(t backup.Target) bool {
		return slices.ContainsFunc(jobs, func(j backup.Job) bool { return j.TargetID == t.ID })
	}), err
}

func (s *Server) backupRuns(ctx context.Context, u *users.User, jobID int64, limit int) ([]backup.Run, error) {
	jobs, err := s.backupJobIDs(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.Backups.Store.ListRuns(ctx, jobID, fetchLimit(jobs, limit, 200))
	return clipList(filtered(list, func(r backup.Run) bool { return jobs.has(r.JobID) }), limit), err
}

func (s *Server) backupVerifications(ctx context.Context, u *users.User, jobID, runID int64, limit int) ([]backup.Verification, error) {
	jobs, err := s.backupJobIDs(ctx, u)
	if err != nil {
		return nil, err
	}
	list, err := s.Backups.Store.ListVerifications(ctx, jobID, runID, fetchLimit(jobs, limit, 200))
	return clipList(filtered(list, func(v backup.Verification) bool { return jobs.has(v.JobID) }), limit), err
}
