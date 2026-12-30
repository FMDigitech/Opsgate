package pve

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
)

const (
	maxMedia    = 1000
	maxStorages = 50
)

// Media is an ISO image or a container template found on a storage.
type Media struct {
	Storage string `json:"storage"`
	Node    string `json:"node"`
	Name    string `json:"name"`
	VolID   string `json:"volid"`
	Kind    string `json:"kind"` // iso | vztmpl | backup
	Format  string `json:"format"`
	Size    int64  `json:"size"`
	VMID    int    `json:"vmid,omitempty"`  // backups: the guest that was saved
	CTime   int64  `json:"ctime,omitempty"` // backups: creation time, unix seconds
}

// Media lists the ISO images and container templates available, with the monitoring token.
func (c *Config) Media(ctx context.Context) ([]Media, bool, error) {
	return c.content(ctx, "iso", "vztmpl")
}

// Backups lists the backup files (vzdump) on the storages, newest first.
func (c *Config) Backups(ctx context.Context) ([]Media, bool, error) {
	out, truncated, err := c.content(ctx, "backup")
	sort.Slice(out, func(i, j int) bool { return out[i].CTime > out[j].CTime })
	return out, truncated, err
}

// content reads what the storages hold of the given kinds.
// A shared storage is one row per node in /cluster/resources: it is read once. A local one is read on each node.
func (c *Config) content(ctx context.Context, kinds ...string) (out []Media, truncated bool, err error) {
	ov, err := c.Overview(ctx)
	if err != nil {
		return nil, false, err
	}
	out = []Media{}
	seen := map[string]bool{}
	asked := 0
	for _, st := range ov.Storage {
		key := st.Name + "/" + st.Node
		if st.Shared {
			key = st.Name
		}
		if st.Status != "available" || seen[key] {
			continue
		}
		seen[key] = true
		for _, kind := range kinds {
			if !slices.Contains(st.Content, kind) {
				continue
			}
			if asked++; asked > maxStorages {
				return out, true, nil
			}
			var items []struct {
				VolID  string `json:"volid"`
				Format string `json:"format"`
				Size   int64  `json:"size"`
				VMID   int    `json:"vmid"`
				CTime  int64  `json:"ctime"`
			}
			path := fmt.Sprintf("/nodes/%s/storage/%s/content?content=%s", url.PathEscape(st.Node), url.PathEscape(st.Name), kind)
			if err := c.do(ctx, "GET", path, c.MonitorToken, nil, &items); err != nil {
				return nil, false, fmt.Errorf("storage %s on %s: %w", st.Name, st.Node, err)
			}
			for _, it := range items {
				if len(out) >= maxMedia {
					return out, true, nil
				}
				_, name, _ := strings.Cut(it.VolID, "/")
				out = append(out, Media{st.Name, st.Node, name, it.VolID, kind, it.Format, it.Size, it.VMID, it.CTime})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, false, nil
}

// Point is one sample of the history of a node or guest. Memory and disk are bytes, CPU is a fraction of all CPUs.
type Point struct {
	T         int64   `json:"t"`
	CPU       float64 `json:"cpu"`
	Mem       float64 `json:"mem"`
	MaxMem    float64 `json:"maxmem"`
	NetIn     float64 `json:"netin"`
	NetOut    float64 `json:"netout"`
	DiskRead  float64 `json:"diskread"`
	DiskWrite float64 `json:"diskwrite"`
}

var timeframes = []string{"hour", "day", "week", "month", "year"}

// Stats reads the history of a guest (vmid > 0) or of a node. Node and kind come from Proxmox, not from the caller.
func (c *Config) Stats(ctx context.Context, vmid int, node, timeframe string) ([]Point, error) {
	if !slices.Contains(timeframes, timeframe) {
		return nil, errors.New("timeframe must be hour, day, week, month or year")
	}
	ov, err := c.Overview(ctx)
	if err != nil {
		return nil, err
	}
	var path string
	if vmid > 0 {
		g, ok := ov.Find(vmid)
		if !ok {
			return nil, fmt.Errorf("guest %d not found", vmid)
		}
		path = fmt.Sprintf("/nodes/%s/%s/%d/rrddata", url.PathEscape(g.Node), g.Kind, g.VMID)
	} else {
		if !slices.ContainsFunc(ov.Nodes, func(n Node) bool { return n.Name == node }) {
			return nil, fmt.Errorf("node %q not found", node)
		}
		path = fmt.Sprintf("/nodes/%s/rrddata", url.PathEscape(node))
	}
	var rows []struct {
		Time      int64    `json:"time"`
		CPU       *float64 `json:"cpu"`
		Mem       *float64 `json:"mem"`
		MaxMem    *float64 `json:"maxmem"`
		MemUsed   *float64 `json:"memused"`  // nodes
		MemTotal  *float64 `json:"memtotal"` // nodes
		NetIn     *float64 `json:"netin"`
		NetOut    *float64 `json:"netout"`
		DiskRead  *float64 `json:"diskread"`
		DiskWrite *float64 `json:"diskwrite"`
	}
	if err := c.do(ctx, "GET", path+"?timeframe="+timeframe, c.MonitorToken, nil, &rows); err != nil {
		return nil, err
	}
	v := func(p ...*float64) float64 {
		for _, x := range p {
			if x != nil {
				return *x
			}
		}
		return 0
	}
	out := make([]Point, 0, len(rows))
	for _, r := range rows {
		if r.CPU == nil && r.Mem == nil && r.MemUsed == nil { // an empty slot: Proxmox has no sample for this time
			continue
		}
		out = append(out, Point{r.Time, v(r.CPU), v(r.Mem, r.MemUsed), v(r.MaxMem, r.MemTotal), v(r.NetIn), v(r.NetOut), v(r.DiskRead), v(r.DiskWrite)})
	}
	return out, nil
}
