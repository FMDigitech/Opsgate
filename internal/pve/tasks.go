package pve

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Proxmox UPID format: UPID:<node>:<pid>:<pstart>:<starttime>:<type>:<id>:<user>:
var reUPID = regexp.MustCompile(`^UPID:([A-Za-z0-9][A-Za-z0-9.-]{0,62}):[0-9A-Fa-f]{1,16}:[0-9A-Fa-f]{1,16}:[0-9A-Fa-f]{1,16}:[A-Za-z0-9_-]{1,40}:[A-Za-z0-9._-]{0,64}:[^:/\s]{1,128}:$`)

type TaskStatus struct {
	UPID       string   `json:"upid"`
	Node       string   `json:"node"`
	Type       string   `json:"type"`
	ID         string   `json:"id,omitempty"`
	Status     string   `json:"status"`               // running | stopped
	ExitStatus string   `json:"exitstatus,omitempty"` // OK or error text when stopped
	User       string   `json:"user,omitempty"`
	StartTime  int64    `json:"starttime,omitempty"`
	Log        []string `json:"log,omitempty"`
}

// ParseUPIDNode validates a Proxmox UPID and extracts its node name.
func ParseUPIDNode(upid string) (string, error) {
	upid = strings.TrimSpace(upid)
	if len(upid) > 256 {
		return "", errors.New("invalid UPID")
	}
	m := reUPID.FindStringSubmatch(upid)
	if m == nil {
		return "", errors.New("invalid Proxmox task UPID")
	}
	return m[1], nil
}

// TaskStatus reads a Proxmox task's current status and recent log lines using the read-only monitoring token.
func (c *Config) TaskStatus(ctx context.Context, upid string) (*TaskStatus, error) {
	node, err := ParseUPIDNode(upid)
	if err != nil {
		return nil, err
	}
	base := fmt.Sprintf("/nodes/%s/tasks/%s", url.PathEscape(node), url.PathEscape(upid))
	var st TaskStatus
	if err := c.do(ctx, "GET", base+"/status", c.MonitorToken, nil, &st); err != nil {
		return nil, err
	}
	if st.UPID == "" {
		st.UPID = upid
	}
	if st.Node == "" {
		st.Node = node
	}
	var lines []struct {
		N int    `json:"n"`
		T string `json:"t"`
	}
	if err := c.do(ctx, "GET", base+"/log?limit=100", c.MonitorToken, nil, &lines); err == nil {
		sort.Slice(lines, func(i, j int) bool { return lines[i].N < lines[j].N })
		st.Log = make([]string, 0, len(lines))
		for _, l := range lines {
			st.Log = append(st.Log, l.T)
		}
	}
	return &st, nil
}

type Snapshot struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	SnapTime    int64  `json:"snaptime,omitempty"`
	VMState     int    `json:"vmstate,omitempty"`
	Parent      string `json:"parent,omitempty"`
}

// Snapshots lists snapshots of a VM or LXC guest (excluding the synthetic "current" entry).
func (c *Config) Snapshots(ctx context.Context, vmid int) ([]Snapshot, error) {
	ov, err := c.Overview(ctx)
	if err != nil {
		return nil, err
	}
	g, ok := ov.Find(vmid)
	if !ok {
		return nil, fmt.Errorf("guest %d not found", vmid)
	}
	path := fmt.Sprintf("/nodes/%s/%s/%d/snapshot", url.PathEscape(g.Node), g.Kind, g.VMID)
	var raw []Snapshot
	if err := c.do(ctx, "GET", path, c.MonitorToken, nil, &raw); err != nil {
		return nil, err
	}
	out := make([]Snapshot, 0, len(raw))
	for _, s := range raw {
		if s.Name == "" || s.Name == "current" {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SnapTime > out[j].SnapTime })
	return out, nil
}
