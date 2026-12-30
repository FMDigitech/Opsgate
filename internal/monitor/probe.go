package monitor

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// parseReport reads what cmd/opsgate-agent sends. An agent is updated by hand: sections may be missing.
func parseReport(out string, prev *Sample, now time.Time) *Snapshot {
	snap := &Snapshot{CollectedAt: now, Reachable: true}
	sections := splitSections(out)

	if lines := strings.Split(strings.TrimSpace(sections["SYS"]), "\n"); len(lines) >= 2 {
		snap.SysName, snap.SysDescr = clip(lines[0], 200), clip(strings.Join(lines[1:], " · "), 200)
	}
	snap.NumCPU, _ = strconv.Atoi(strings.TrimSpace(sections["CPUS"]))

	// CPU: the average since the previous sample; on the first poll, the delta between CPU1 and CPU2 (200 ms).
	t1, i1, ok1 := parseProcStatCPU(sections["CPU1"])
	t2, i2, ok2 := parseProcStatCPU(sections["CPU2"])
	if ok2 {
		snap.RawCounters.CPUTotal = t2
		snap.RawCounters.CPUIdle = i2
		if prev != nil && prev.RawCounters.CPUTotal > 0 && t2 > prev.RawCounters.CPUTotal && i2 >= prev.RawCounters.CPUIdle {
			t1, i1, ok1 = prev.RawCounters.CPUTotal, prev.RawCounters.CPUIdle, true
		}
		if ok1 && t2 > t1 && i2 >= i1 {
			pct := clampPct(100.0 * (1.0 - float64(i2-i1)/float64(t2-t1)))
			snap.CPUPct = &pct
		}
	}

	// Memory from /proc/meminfo (values in KiB).
	memTotal, memAvail := parseMeminfo(sections["MEM"])
	if memTotal > 0 {
		used := memTotal - memAvail
		if used < 0 {
			used = 0
		}
		pct := clampPct(100.0 * float64(used) / float64(memTotal))
		snap.MemTotalBytes = &memTotal
		snap.MemUsedBytes = &used
		snap.MemPct = &pct
	}

	if total, free := meminfoKB(sections["MEM"], "SwapTotal"), meminfoKB(sections["MEM"], "SwapFree"); total > 0 {
		pct := clampPct(100.0 * float64(total-free) / float64(total))
		snap.SwapPct = &pct
	}

	// Load average (1 min).
	if fields := strings.Fields(sections["LOAD"]); len(fields) >= 1 {
		if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
			v = round2(v)
			snap.Load1 = &v
		}
	}

	// Uptime (seconds).
	if fields := strings.Fields(sections["UPTIME"]); len(fields) >= 1 {
		if v, err := strconv.ParseFloat(fields[0], 64); err == nil && v >= 0 {
			sec := int64(v)
			snap.UptimeSec = &sec
		}
	}

	// Network RX/TX counters across non-loopback interfaces.
	rx, tx, netOK := parseProcNetDev(sections["NET"])
	if netOK {
		snap.RawCounters.NetRxBytes = rx
		snap.RawCounters.NetTxBytes = tx
		computeNetRates(snap, prev, now, false)
	}

	// Disks from `df -P -k`.
	snap.Filesystems = parseDF(sections["DISK"])
	addInodes(snap.Filesystems, sections["INODES"])
	pickPrimaryDisk(snap, "")
	snap.Interfaces = parseInterfaces(sections["NET"], sections["LINKS"], &snap.RawCounters, prev, now)
	snap.DiskIO = parseDiskstats(sections["DISKIO"], &snap.RawCounters, prev, now)

	// Systemd units.
	snap.SystemdUnits = parseSystemdUnits(sections["SYSTEMD"])

	// Listening TCP ports.
	snap.ListeningPorts = parseListeningPorts(sections["PORTS"])

	snap.Containers = parseContainers(sections["DOCKER"])
	snap.Raids = append(parseMdstat(sections["MDSTAT"]), parseZpools(sections["ZPOOL"])...)
	snap.DiskHealth = parseSmart(sections["SMART"])
	snap.Databases = parseDatabases(sections["DATABASES"])
	snap.AgentVersion, snap.Modules = parseAgent(sections["AGENT"])

	return snap
}

func splitSections(out string) map[string]string {
	m := make(map[string]string)
	var cur string
	var buf strings.Builder
	for _, line := range strings.Split(out, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "===") && strings.HasSuffix(trim, "===") && len(trim) > 6 {
			if cur != "" {
				m[cur] = buf.String()
			}
			cur = strings.Trim(trim, "=")
			buf.Reset()
			continue
		}
		if cur != "" {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}
	if cur != "" {
		m[cur] = buf.String()
	}
	return m
}

func parseProcStatCPU(s string) (total, idle uint64, ok bool) {
	for _, line := range strings.Split(s, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var vals []uint64
		for _, f := range fields[1:] {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				break
			}
			vals = append(vals, v)
			total += v
		}
		if len(vals) < 4 {
			return 0, 0, false
		}
		idle = vals[3]
		if len(vals) >= 5 {
			idle += vals[4] // iowait
		}
		return total, idle, true
	}
	return 0, 0, false
}

func parseMeminfo(s string) (totalBytes, availBytes int64) {
	vals := make(map[string]int64)
	for _, line := range strings.Split(s, "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) == 0 {
			continue
		}
		kb, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		vals[strings.TrimSpace(parts[0])] = kb * 1024
	}
	totalBytes = vals["MemTotal"]
	if v, ok := vals["MemAvailable"]; ok {
		availBytes = v
	} else {
		availBytes = vals["MemFree"] + vals["Buffers"] + vals["Cached"]
	}
	return totalBytes, availBytes
}

func parseProcNetDev(s string) (rx, tx uint64, ok bool) {
	for _, line := range strings.Split(s, "\n") {
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		iface := strings.TrimSpace(line[:idx])
		if iface == "" || iface == "lo" {
			continue
		}
		fields := strings.Fields(line[idx+1:])
		if len(fields) < 9 {
			continue
		}
		r, err1 := strconv.ParseUint(fields[0], 10, 64)
		t, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 == nil && err2 == nil {
			rx += r
			tx += t
			ok = true
		}
	}
	return rx, tx, ok
}

func parseDF(s string) []FilesystemMetric {
	var out []FilesystemMetric
	seen := make(map[string]bool)
	for i, line := range strings.Split(s, "\n") {
		fields := strings.Fields(line)
		if i == 0 || len(fields) < 6 {
			continue
		}
		fs := fields[0]
		mount := strings.Join(fields[5:], " ")
		if pseudoDevice[fs] || strings.HasPrefix(fs, "/dev/loop") || strings.HasPrefix(fs, "/dev/sr") || reSkipMount.MatchString(mount) {
			continue
		}
		if seen[mount] {
			continue
		}
		totalKB, err1 := strconv.ParseInt(fields[1], 10, 64)
		usedKB, err2 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || totalKB <= 0 {
			continue
		}
		seen[mount] = true
		total := totalKB * 1024
		used := usedKB * 1024
		pct := clampPct(100.0 * float64(used) / float64(total))
		out = append(out, FilesystemMetric{
			Mount:      mount,
			UsedBytes:  used,
			TotalBytes: total,
			Pct:        pct,
		})
	}
	return out
}

// pseudoDevice are the df sources that are no storage. Everything else counts: ZFS datasets have no leading slash.
var pseudoDevice = map[string]bool{
	"tmpfs": true, "devtmpfs": true, "udev": true, "dev": true, "run": true, "none": true, "shm": true, "overlay": true,
	"efivarfs": true, "cgroup": true, "cgroup2": true, "cgmfs": true, "lxcfs": true, "squashfs": true, "rootfs": true,
}

// reSkipMount: mounts that come and go with containers, snaps and sessions.
var reSkipMount = regexp.MustCompile(`^/(dev|proc|sys|run|snap)(/|$)|^/var/(lib/(docker|containers|containerd|kubelet|rancher|snapd)|snap)/`)

func addInodes(list []FilesystemMetric, s string) {
	for _, line := range strings.Split(s, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		total, err1 := strconv.ParseFloat(fields[1], 64)
		used, err2 := strconv.ParseFloat(fields[2], 64)
		if err1 != nil || err2 != nil || total <= 0 { // btrfs and vfat have no fixed number of inodes
			continue
		}
		for i := range list {
			if list[i].Mount == strings.Join(fields[5:], " ") {
				pct := clampPct(100 * used / total)
				list[i].InodePct = &pct
			}
		}
	}
}

// reVirtualIface: interfaces made by containers, virtual machines and tunnels.
var reVirtualIface = regexp.MustCompile(`^(lo$|veth|docker|br-|virbr|cali|flannel|cni|cilium|lxc|tap|fwbr|fwpr|fwln|vnet|kube-|nodelocaldns|dummy|ifb|sit|gre|erspan|ip6|tunl|ip_vti)`)

func parseInterfaces(dev, links string, raw *RawCounters, prev *Sample, now time.Time) []InterfaceMetric {
	state := map[string]string{}
	for _, line := range strings.Split(links, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			state[f[0]] = f[1]
		}
	}
	dt := secondsSince(prev, now)
	raw.Ifaces = map[string][2]uint64{}
	var out []InterfaceMetric
	for _, line := range strings.Split(dev, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		fields := strings.Fields(rest)
		if !ok || len(fields) < 9 || reVirtualIface.MatchString(name) {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		raw.Ifaces[name] = [2]uint64{rx, tx}
		st := state[name]
		m := InterfaceMetric{Name: name, Up: st != "down" && st != "lowerlayerdown" && st != "notpresent"}
		if dt > 0 {
			if p, ok := prev.RawCounters.Ifaces[name]; ok {
				r, t := round2(float64(counterDelta(p[0], rx, false))/dt), round2(float64(counterDelta(p[1], tx, false))/dt)
				m.RxBps, m.TxBps = &r, &t
			}
		}
		out = append(out, m)
	}
	return out
}

// reWholeDisk leaves out partitions, LVM and RAID: their traffic is already counted on the disks below.
var reWholeDisk = regexp.MustCompile(`^((s|v|xv|h)d[a-z]+|nvme\d+n\d+|mmcblk\d+)$`)

func parseDiskstats(s string, raw *RawCounters, prev *Sample, now time.Time) []DiskIOMetric {
	dt := secondsSince(prev, now)
	raw.Disks = map[string][3]uint64{}
	var out []DiskIOMetric
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 13 || !reWholeDisk.MatchString(f[2]) {
			continue
		}
		var cur [3]uint64 // bytes read, bytes written, ms busy (sectors are always 512 bytes here)
		var bad bool
		for i, col := range []int{5, 9, 12} {
			v, err := strconv.ParseUint(f[col], 10, 64)
			bad = bad || err != nil
			cur[i] = v
		}
		if bad {
			continue
		}
		cur[0], cur[1] = cur[0]*512, cur[1]*512
		raw.Disks[f[2]] = cur
		m := DiskIOMetric{Name: f[2]}
		if dt > 0 {
			if p, ok := prev.RawCounters.Disks[f[2]]; ok {
				r, w := round2(float64(counterDelta(p[0], cur[0], false))/dt), round2(float64(counterDelta(p[1], cur[1], false))/dt)
				busy := clampPct(float64(counterDelta(p[2], cur[2], false)) / (dt * 10))
				m.ReadBps, m.WriteBps, m.BusyPct = &r, &w, &busy
			}
		}
		out = append(out, m)
	}
	return out
}

// secondsSince is the time from the previous sample, 0 when it cannot be used to work out a rate.
func secondsSince(prev *Sample, now time.Time) float64 {
	if prev == nil || !prev.Reachable {
		return 0
	}
	if dt := now.Sub(prev.CollectedAt).Seconds(); dt > 0.5 && dt <= 7200 {
		return dt
	}
	return 0
}

func meminfoKB(s, key string) int64 {
	for _, line := range strings.Split(s, "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == key+":" {
			v, _ := strconv.ParseInt(f[1], 10, 64)
			return v
		}
	}
	return 0
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func pickPrimaryDisk(snap *Snapshot, preferred string) {
	if len(snap.Filesystems) == 0 {
		return
	}
	chosen := snap.Filesystems[0]
	foundPref := false
	for _, fs := range snap.Filesystems {
		if preferred != "" && fs.Mount == preferred {
			chosen = fs
			foundPref = true
			break
		}
	}
	if !foundPref {
		for _, fs := range snap.Filesystems {
			if fs.Mount == "/" {
				chosen = fs
				foundPref = true
				break
			}
		}
	}
	if !foundPref {
		// Pick largest or highest-usage real filesystem.
		for _, fs := range snap.Filesystems[1:] {
			if fs.TotalBytes > chosen.TotalBytes {
				chosen = fs
			}
		}
	}
	used, total, pct := chosen.UsedBytes, chosen.TotalBytes, chosen.Pct
	snap.DiskUsedBytes = &used
	snap.DiskTotalBytes = &total
	snap.DiskPct = &pct
}

func parseSystemdUnits(s string) []SystemdUnit {
	var out []SystemdUnit
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		desc := ""
		if len(fields) > 4 {
			desc = strings.Join(fields[4:], " ")
		}
		out = append(out, SystemdUnit{
			Name:        fields[0],
			Load:        fields[1],
			Active:      fields[2],
			Sub:         fields[3],
			Description: desc,
		})
	}
	return out
}

func parseListeningPorts(s string) []ListeningPort {
	var out []ListeningPort
	seen := make(map[string]bool)
	for _, line := range strings.Split(s, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		// `ss -tlnH`: State Recv-Q Send-Q Local:Port Peer:Port [Process]
		// `netstat -tln`: Proto Recv-Q Send-Q Local:Port Foreign:Port State
		localAddr := fields[3]
		proto := "tcp"
		if strings.HasPrefix(fields[0], "tcp") {
			proto = fields[0]
		}
		addr, port := splitHostPortLoose(localAddr)
		if port <= 0 {
			continue
		}
		key := fmt.Sprintf("%s:%d", addr, port)
		if seen[key] {
			continue
		}
		seen[key] = true
		proc := ""
		for _, f := range fields[4:] {
			if strings.HasPrefix(f, "users:((") {
				if q1 := strings.IndexByte(f, '"'); q1 >= 0 {
					if q2 := strings.IndexByte(f[q1+1:], '"'); q2 >= 0 {
						proc = f[q1+1 : q1+1+q2]
					}
				}
			}
		}
		out = append(out, ListeningPort{Proto: proto, Address: addr, Port: port, Process: proc})
	}
	return out
}

func splitHostPortLoose(s string) (string, int) {
	idx := strings.LastIndexByte(s, ':')
	if idx < 0 {
		return "", 0
	}
	p, err := strconv.Atoi(s[idx+1:])
	if err != nil || p < 1 || p > 65535 {
		return "", 0
	}
	host := strings.Trim(s[:idx], "[]")
	return host, p
}

func computeNetRates(snap *Snapshot, prev *Sample, now time.Time, counter32 bool) {
	dt := secondsSince(prev, now)
	if dt == 0 {
		return
	}
	if prev.RawCounters.NetRxBytes == 0 && prev.RawCounters.NetTxBytes == 0 {
		return
	}
	rxDelta := counterDelta(prev.RawCounters.NetRxBytes, snap.RawCounters.NetRxBytes, counter32)
	txDelta := counterDelta(prev.RawCounters.NetTxBytes, snap.RawCounters.NetTxBytes, counter32)
	rxBps := round2(float64(rxDelta) / dt)
	txBps := round2(float64(txDelta) / dt)
	snap.NetRxBps = &rxBps
	snap.NetTxBps = &txBps
}

func counterDelta(prev, cur uint64, counter32 bool) uint64 {
	if cur >= prev {
		return cur - prev
	}
	if counter32 && prev <= math.MaxUint32 {
		return (math.MaxUint32 - prev) + cur + 1
	}
	// Counter reset (e.g. host reboot).
	return cur
}

func clampPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return round2(v)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
