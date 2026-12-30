package monitor

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxPromBody = 4 << 20 // 4 MiB cap on /metrics response

func collectNodeExporter(ctx context.Context, cfg NodeExporterConfig, secret string, prev *Sample, now time.Time) (*Snapshot, error) {
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: cfg.InsecureTLS} //nolint:gosec // explicit user opt-in for self-signed exporter TLS
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/plain; version=0.0.4, */*;q=0.1")
	if secret != "" {
		if cfg.AuthUser != "" {
			req.SetBasicAuth(cfg.AuthUser, secret)
		} else {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("node_exporter returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPromBody))
	if err != nil {
		return nil, err
	}
	return parseNodeExporter(string(body), cfg.DiskPath, prev, now), nil
}

// parseNodeExporter extracts CPU, memory, disk, load, network, uptime and optional systemd unit states
// from Prometheus text exposition format (version 0.0.4 / OpenMetrics).
func parseNodeExporter(body, preferredDisk string, prev *Sample, now time.Time) *Snapshot {
	snap := &Snapshot{CollectedAt: now, Reachable: true}

	var (
		cpuTotalSec float64
		cpuIdleSec  float64
		hasCPU      bool

		memTotal  float64
		memAvail  float64
		hasMemAv  bool
		memFree   float64
		memBuf    float64
		memCached float64

		netRx float64
		netTx float64
		hasRx bool
		hasTx bool

		fsSize  = map[string]float64{}
		fsAvail = map[string]float64{}
		units   = map[string]string{}
		cores   = map[string]bool{}
	)

	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, labels, val, ok := parsePromLine(line)
		if !ok {
			continue
		}
		switch name {
		case "node_cpu_seconds_total":
			hasCPU = true
			cores[labels["cpu"]] = true
			cpuTotalSec += val
			mode := labels["mode"]
			if mode == "idle" || mode == "iowait" {
				cpuIdleSec += val
			}
		case "node_memory_MemTotal_bytes":
			memTotal = val
		case "node_memory_MemAvailable_bytes":
			memAvail = val
			hasMemAv = true
		case "node_memory_MemFree_bytes":
			memFree = val
		case "node_memory_Buffers_bytes":
			memBuf = val
		case "node_memory_Cached_bytes":
			memCached = val
		case "node_load1":
			v := round2(val)
			snap.Load1 = &v
		case "node_boot_time_seconds":
			if val > 0 {
				up := int64(float64(now.Unix()) - val)
				if up >= 0 {
					snap.UptimeSec = &up
				}
			}
		case "node_network_receive_bytes_total":
			dev := labels["device"]
			if dev != "" && dev != "lo" {
				netRx += val
				hasRx = true
			}
		case "node_network_transmit_bytes_total":
			dev := labels["device"]
			if dev != "" && dev != "lo" {
				netTx += val
				hasTx = true
			}
		case "node_filesystem_size_bytes":
			if skipPromFS(labels["fstype"], labels["mountpoint"]) {
				continue
			}
			fsSize[labels["mountpoint"]] = val
		case "node_filesystem_avail_bytes":
			if skipPromFS(labels["fstype"], labels["mountpoint"]) {
				continue
			}
			fsAvail[labels["mountpoint"]] = val
		case "node_systemd_unit_state":
			if val >= 0.5 && labels["name"] != "" {
				units[labels["name"]] = labels["state"]
			}
		}
	}

	snap.NumCPU = len(cores)
	if hasCPU {
		// Store centiseconds so integer delta has sub-percent precision.
		tCS := uint64(cpuTotalSec * 100)
		iCS := uint64(cpuIdleSec * 100)
		snap.RawCounters.CPUTotal = tCS
		snap.RawCounters.CPUIdle = iCS
		if prev != nil && prev.RawCounters.CPUTotal > 0 && tCS > prev.RawCounters.CPUTotal && iCS >= prev.RawCounters.CPUIdle {
			pct := clampPct(100.0 * (1.0 - float64(iCS-prev.RawCounters.CPUIdle)/float64(tCS-prev.RawCounters.CPUTotal)))
			snap.CPUPct = &pct
		}
	}

	if memTotal > 0 {
		avail := memAvail
		if !hasMemAv {
			avail = memFree + memBuf + memCached
		}
		used := memTotal - avail
		if used < 0 {
			used = 0
		}
		tB, uB := int64(memTotal), int64(used)
		pct := clampPct(100.0 * used / memTotal)
		snap.MemTotalBytes = &tB
		snap.MemUsedBytes = &uB
		snap.MemPct = &pct
	}

	if hasRx || hasTx {
		snap.RawCounters.NetRxBytes = uint64(netRx)
		snap.RawCounters.NetTxBytes = uint64(netTx)
		computeNetRates(snap, prev, now, false)
	}

	mounts := make([]string, 0, len(fsSize))
	for m := range fsSize {
		mounts = append(mounts, m)
	}
	sort.Strings(mounts)
	for _, m := range mounts {
		sz := fsSize[m]
		if sz <= 0 {
			continue
		}
		av := fsAvail[m]
		used := sz - av
		if used < 0 {
			used = 0
		}
		snap.Filesystems = append(snap.Filesystems, FilesystemMetric{
			Mount:      m,
			UsedBytes:  int64(used),
			TotalBytes: int64(sz),
			Pct:        clampPct(100.0 * used / sz),
		})
	}
	pickPrimaryDisk(snap, preferredDisk)

	if len(units) > 0 {
		names := make([]string, 0, len(units))
		for n := range units {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if len(snap.SystemdUnits) >= 500 {
				break
			}
			snap.SystemdUnits = append(snap.SystemdUnits, SystemdUnit{
				Name:   n,
				Load:   "loaded",
				Active: units[n],
			})
		}
	}

	return snap
}

func skipPromFS(fstype, mount string) bool {
	if mount == "" {
		return true
	}
	switch fstype {
	case "tmpfs", "devtmpfs", "proc", "sysfs", "cgroup", "cgroup2", "overlay", "squashfs", "nsfs", "autofs", "ramfs", "fuse.lxcfs":
		return true
	}
	return strings.HasPrefix(mount, "/run/") || strings.HasPrefix(mount, "/snap/")
}

func parsePromLine(line string) (name string, labels map[string]string, val float64, ok bool) {
	var rest string
	if idx := strings.IndexByte(line, '{'); idx >= 0 {
		name = line[:idx]
		end := strings.IndexByte(line[idx+1:], '}')
		if end < 0 {
			return "", nil, 0, false
		}
		labels = parsePromLabels(line[idx+1 : idx+1+end])
		rest = strings.TrimSpace(line[idx+1+end+1:])
	} else {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return "", nil, 0, false
		}
		name = fields[0]
		rest = fields[1]
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", nil, 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return "", nil, 0, false
	}
	return name, labels, v, true
}

func parsePromLabels(s string) map[string]string {
	m := make(map[string]string)
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ',' || s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		eq := strings.IndexByte(s[i:], '=')
		if eq < 0 {
			break
		}
		k := strings.TrimSpace(s[i : i+eq])
		i += eq + 1
		if i >= len(s) || s[i] != '"' {
			break
		}
		i++
		var sb strings.Builder
		for i < len(s) && s[i] != '"' {
			if s[i] == '\\' && i+1 < len(s) {
				i++
				switch s[i] {
				case 'n':
					sb.WriteByte('\n')
				default:
					sb.WriteByte(s[i])
				}
			} else {
				sb.WriteByte(s[i])
			}
			i++
		}
		if i < len(s) && s[i] == '"' {
			i++
		}
		m[k] = sb.String()
	}
	return m
}
