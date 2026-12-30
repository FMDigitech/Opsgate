package httpserver

// The animated map of the overview: every host, Proxmox server and Kubernetes cluster with its state and what runs on it.
// Hosts and containers come from the last monitoring report already in the database, so nothing is contacted for them;
// Proxmox and Kubernetes are asked at most once per fleetTTL, whoever is looking.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/FMDigitech/opsgate/internal/k8s"
	"github.com/FMDigitech/opsgate/internal/monitor"
	"github.com/FMDigitech/opsgate/internal/pve"
	"github.com/FMDigitech/opsgate/internal/users"
)

const (
	fleetTTL     = time.Minute
	fleetTimeout = 5 * time.Second // the map waits for the slowest server
)

// fleetItems counts what runs on a node; off = stopped, or not known because the node does not answer.
type fleetItems struct {
	OK   int `json:"ok"`
	Warn int `json:"warn"`
	Crit int `json:"crit"`
	Off  int `json:"off"`
}

func (c *fleetItems) add(state string) {
	switch state {
	case monitor.StateOK:
		c.OK++
	case monitor.StateWarn:
		c.Warn++
	case monitor.StateCrit:
		c.Crit++
	default:
		c.Off++
	}
}

type fleetNode struct {
	Kind     string     `json:"kind"` // host, proxmox, kubernetes
	ID       int64      `json:"id"`   // of the inventory; 0 = known to the monitoring only
	TargetID int64      `json:"target_id,omitempty"`
	Name     string     `json:"name"`
	State    string     `json:"state"` // ok, warn, crit; unknown = not monitored
	Detail   string     `json:"detail,omitempty"`
	Items    fleetItems `json:"items"` // containers, guests or pods
}

var stateRank = map[string]int{monitor.StateUnknown: 0, monitor.StateOK: 1, monitor.StateWarn: 2, monitor.StateCrit: 3}

// worsen keeps the worst state and the reason that came with it.
func (n *fleetNode) worsen(state, detail string) {
	if stateRank[state] > stateRank[n.State] {
		n.State, n.Detail = state, detail
	}
}

func plural(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprint(n, " ", what)
}

func (s *Server) dashboardFleet(w http.ResponseWriter, r *http.Request, u *users.User) {
	ctx := r.Context()
	out, err := s.fleetHosts(ctx, u)
	if err != nil {
		s.Log.Error("fleet map", "error", err)
		writeErr(w, 500, "internal error")
		return
	}
	var remote []fleetNode
	if s.PVE != nil && u.CanUse("proxmox") {
		list, err := s.PVE.List(ctx)
		if err != nil {
			s.Log.Error("fleet map", "error", err)
		}
		for _, v := range list {
			remote = append(remote, fleetNode{Kind: "proxmox", ID: v.ID, Name: v.Name})
		}
	}
	if s.K8s != nil && u.CanUse("kubernetes") {
		list, err := s.K8s.List(ctx)
		if err != nil {
			s.Log.Error("fleet map", "error", err)
		}
		for _, v := range list {
			remote = append(remote, fleetNode{Kind: "kubernetes", ID: v.ID, Name: v.Name})
		}
	}
	var wg sync.WaitGroup
	for i := range remote {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.fleet.fill(&remote[i], func(n *fleetNode) { s.askFleetNode(ctx, n) })
		}()
	}
	wg.Wait()
	writeJSON(w, 200, append(out, remote...))
}

// fleetHosts gives the hosts of the inventory and the ones known to the monitoring only, within the limits of the person.
func (s *Server) fleetHosts(ctx context.Context, u *users.User) ([]fleetNode, error) {
	out := []fleetNode{}
	byHost, byTarget := map[int64]int{}, map[int64]int{} // positions in out
	if u.CanUse("hosts") {
		hosts, err := s.hostsFor(ctx, u)
		if err != nil {
			return nil, err
		}
		for _, h := range hosts {
			byHost[h.ID] = len(out)
			out = append(out, fleetNode{Kind: "host", ID: h.ID, Name: h.Name, State: monitor.StateUnknown})
		}
	}
	if s.Monitor == nil || !u.CanUse("monitoring") {
		return out, nil
	}
	targets, err := s.monitorTargets(ctx, u)
	if err != nil {
		return nil, err
	}
	for _, t := range targets {
		if !t.Enabled || t.LastStatus == "" { // it never reported: nothing is monitored yet
			continue
		}
		i, known := 0, false
		if t.HostID != nil {
			i, known = byHost[*t.HostID]
		}
		if !known {
			i = len(out)
			out = append(out, fleetNode{Kind: "host", Name: t.Name, State: monitor.StateUnknown})
			if t.HostID != nil {
				byHost[*t.HostID] = i
			}
		}
		n := &out[i]
		byTarget[t.ID] = i
		if n.TargetID == 0 {
			n.TargetID = t.ID
		}
		targetState(n, &t, u.CanUse("containers"))
	}
	place := func(host, target *int64) *fleetNode {
		if target != nil {
			if i, ok := byTarget[*target]; ok {
				return &out[i]
			}
		}
		if host != nil {
			if i, ok := byHost[*host]; ok {
				return &out[i]
			}
		}
		return nil
	}
	checks, err := s.monitorChecks(ctx, u)
	if err != nil {
		return nil, err
	}
	checkNode := map[int64]*fleetNode{}
	for _, c := range checks {
		n := place(c.HostID, c.TargetID)
		if n == nil || !c.Enabled {
			continue
		}
		checkNode[c.ID] = n
		if c.LastStatus == "down" {
			n.worsen(monitor.StateCrit, c.Name+" is down")
		}
	}
	rules, err := s.alertRules(ctx, u)
	if err != nil {
		return nil, err
	}
	for _, rl := range rules {
		if !rl.Enabled {
			continue
		}
		state := monitor.StateWarn
		if rl.Severity == "critical" {
			state = monitor.StateCrit
		}
		for _, f := range rl.Firing {
			n := place(nil, f.TargetID)
			if n == nil && f.CheckID != nil {
				n = checkNode[*f.CheckID]
			}
			if n != nil {
				n.worsen(state, rl.Name)
			}
		}
	}
	return out, nil
}

// targetState colours a host with the services that a person chose to monitor, and with its failing containers.
func targetState(n *fleetNode, t *monitor.Target, containers bool) {
	lost := t.LastStatus != "ok"
	switch {
	case lost:
		n.worsen(monitor.StateCrit, "not reachable")
	case t.Services[monitor.StateCrit] > 0:
		n.worsen(monitor.StateCrit, plural(t.Services[monitor.StateCrit], "critical service"))
	case t.Services[monitor.StateWarn]+t.Services[monitor.StateUnknown] > 0:
		n.worsen(monitor.StateWarn, plural(t.Services[monitor.StateWarn]+t.Services[monitor.StateUnknown], "warning"))
	default:
		n.worsen(monitor.StateOK, "")
	}
	if t.LastSnapshot == nil || !containers {
		return
	}
	for _, c := range t.LastSnapshot.Containers {
		if lost { // the last report says nothing about now
			n.Items.Off++
			continue
		}
		n.Items.add(containerState(c))
	}
	if n.Items.Crit > 0 {
		n.worsen(monitor.StateWarn, plural(n.Items.Crit, "container")+" failing")
	}
}

func containerState(c monitor.Container) string {
	switch {
	case c.State == "restarting" || c.State == "dead" || strings.Contains(c.Status, "(unhealthy)"):
		return monitor.StateCrit
	case c.State == "running":
		return monitor.StateOK
	case c.State == "paused":
		return monitor.StateWarn
	}
	return "" // stopped, maybe on purpose
}

// askFleetNode asks a Proxmox server or a cluster. Like a monitoring poll it is not an action of the person looking at
// the page, so it leaves no audit entry.
func (s *Server) askFleetNode(ctx context.Context, n *fleetNode) {
	// the answer is shared: it must not depend on the first person staying on the page
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fleetTimeout)
	defer cancel()
	n.State = monitor.StateUnknown
	var err error
	if n.Kind == "proxmox" {
		var cfg *pve.Config
		var ov *pve.Overview
		if cfg, _, err = s.PVE.Config(ctx, n.ID); err == nil {
			if ov, err = cfg.Overview(ctx); err == nil {
				pveState(n, ov)
			}
		}
	} else {
		var cfg *k8s.Config
		var ov *k8s.Overview
		if cfg, _, err = s.K8s.Config(ctx, n.ID); err == nil {
			if ov, err = cfg.Overview(ctx); err == nil {
				k8sState(n, ov)
			}
		}
	}
	if err != nil {
		s.Log.Warn("fleet map", "kind", n.Kind, "name", n.Name, "error", err)
		n.worsen(monitor.StateCrit, "not reachable")
	}
}

func pveState(n *fleetNode, ov *pve.Overview) {
	down := map[string]bool{}
	for _, v := range ov.Nodes {
		down[v.Name] = v.Status != "online"
	}
	nodesState(n, len(ov.Nodes), down)
	for _, g := range ov.Guests {
		switch {
		case g.Template:
		case down[g.Node]:
			n.Items.Off++
		case g.Status == "running":
			n.Items.OK++
		case g.Status == "stopped":
			n.Items.Off++
		default: // paused, suspended...
			n.Items.Warn++
		}
	}
}

func k8sState(n *fleetNode, ov *k8s.Overview) {
	down := map[string]bool{}
	for _, v := range ov.Nodes {
		down[v.Name] = !v.Ready
	}
	nodesState(n, len(ov.Nodes), down)
	for _, p := range ov.Pods {
		if p.Phase != "Succeeded" { // a finished job
			n.Items.add(podState(p))
		}
	}
	// nothing else watches the pods, so they colour the cluster too
	if bad := n.Items.Crit + n.Items.Warn; bad > 0 {
		n.worsen(monitor.StateWarn, plural(bad, "pod")+" not ready")
	}
}

func podState(p k8s.Pod) string {
	switch p.Phase {
	case "Running":
		for _, c := range p.Containers {
			if !c.Running {
				return monitor.StateWarn
			}
		}
		return monitor.StateOK
	case "Pending", "Terminating":
		return monitor.StateWarn
	}
	return monitor.StateCrit
}

// nodesState: some machines down is a warning, all of them is critical.
func nodesState(n *fleetNode, total int, down map[string]bool) {
	bad := 0
	for _, d := range down {
		if d {
			bad++
		}
	}
	switch {
	case bad == 0:
		n.worsen(monitor.StateOK, "")
	case bad == total:
		n.worsen(monitor.StateCrit, "all nodes down")
	default:
		n.worsen(monitor.StateWarn, plural(bad, "node")+" down")
	}
}

// fleetCache keeps the last answer of each Proxmox server and cluster.
type fleetCache struct {
	mu      sync.Mutex
	entries map[string]*fleetEntry
}

type fleetEntry struct {
	mu   sync.Mutex // held while asking: who comes meanwhile waits for the same answer
	at   time.Time
	node fleetNode
}

func (c *fleetCache) fill(n *fleetNode, ask func(*fleetNode)) {
	key := fmt.Sprint(n.Kind, n.ID) // a deleted server leaves its entry behind: a few bytes
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]*fleetEntry{}
	}
	e := c.entries[key]
	if e == nil {
		e = &fleetEntry{}
		c.entries[key] = e
	}
	c.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Since(e.at) >= fleetTTL {
		fresh := *n
		ask(&fresh)
		e.node, e.at = fresh, time.Now()
	}
	*n = e.node
}
