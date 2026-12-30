package monitor

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseReport(t *testing.T) {
	raw := `===CPU1===
cpu  1000 0 200 8800 0 0 0 0 0 0
===CPU2===
cpu  1100 0 250 9650 0 0 0 0 0 0
===MEM===
MemTotal:       16384000 kB
MemFree:         2000000 kB
MemAvailable:    8192000 kB
Buffers:          500000 kB
Cached:          5000000 kB
===LOAD===
0.42 0.35 0.28 1/312 12345
===UPTIME===
86412.55 340000.00
===NET===
Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 99999999 100 0 0 0 0 0 0 99999999 100 0 0 0 0 0 0
  eth0: 2000000 1000 0 0 0 0 0 0 1000000 800 0 0 0 0 0 0
===DISK===
Filesystem     1024-blocks      Used Available Capacity Mounted on
/dev/sda1         10000000   4000000   6000000      40% /
/dev/sdb1         20000000  15000000   5000000      75% /data
tmpfs              1000000      1000    999000       1% /run
===SYSTEMD===
nginx.service loaded active running A high performance web server
postgresql.service loaded failed failed PostgreSQL RDBMS
===PORTS===
LISTEN 0 4096 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=101,fd=6))
LISTEN 0 128 127.0.0.1:5432 0.0.0.0:* users:(("postgres",pid=202,fd=7))
`
	now := time.Now().UTC()
	prev := &Sample{
		CollectedAt: now.Add(-10 * time.Second),
		Reachable:   true,
		RawCounters: RawCounters{NetRxBytes: 1000000, NetTxBytes: 500000},
	}
	snap := parseReport(raw, prev, now)

	// CPU delta: total 11000 - 10000 = 1000, idle 9650 - 8800 = 850 -> 15%
	if snap.CPUPct == nil || *snap.CPUPct != 15.0 {
		t.Fatalf("expected cpu 15.0%%, got %v", snap.CPUPct)
	}
	if snap.MemPct == nil || *snap.MemPct != 50.0 {
		t.Fatalf("expected mem 50.0%%, got %v", snap.MemPct)
	}
	if snap.DiskPct == nil || *snap.DiskPct != 40.0 {
		t.Fatalf("expected root disk 40.0%%, got %v", snap.DiskPct)
	}
	if snap.Load1 == nil || *snap.Load1 != 0.42 {
		t.Fatalf("expected load1 0.42, got %v", snap.Load1)
	}
	if snap.UptimeSec == nil || *snap.UptimeSec != 86412 {
		t.Fatalf("expected uptime 86412, got %v", snap.UptimeSec)
	}
	if snap.NetRxBps == nil || *snap.NetRxBps != 100000 {
		t.Fatalf("expected net rx 100000 B/s, got %v", snap.NetRxBps)
	}
	if snap.NetTxBps == nil || *snap.NetTxBps != 50000 {
		t.Fatalf("expected net tx 50000 B/s, got %v", snap.NetTxBps)
	}
	if len(snap.Filesystems) != 2 {
		t.Fatalf("expected 2 real filesystems, got %d", len(snap.Filesystems))
	}
	if len(snap.SystemdUnits) != 2 || snap.SystemdUnits[1].Active != "failed" {
		t.Fatalf("unexpected systemd units: %+v", snap.SystemdUnits)
	}
	if len(snap.ListeningPorts) != 2 || snap.ListeningPorts[0].Port != 80 || snap.ListeningPorts[0].Process != "nginx" {
		t.Fatalf("unexpected listening ports: %+v", snap.ListeningPorts)
	}
}

// StartFakeSNMPAgent starts a real UDP SNMPv2c agent serving a lexicographically sorted OID table
// (exported for use in monitor unit tests; similar logic is used in HTTP integration tests).
func startFakeSNMP(t *testing.T, community string, getTable func() map[string]snmpVarBind) (string, int) {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })

	go func() {
		buf := make([]byte, 65535)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			req, err := parseSNMPPacket(buf[:n])
			if err != nil || req.Community != community {
				continue
			}
			tbl := getTable()
			oids := make([]string, 0, len(tbl))
			for k := range tbl {
				oids = append(oids, k)
			}
			sort.Slice(oids, func(i, j int) bool { return compareOID(oids[i], oids[j]) < 0 })

			var respVBs []snmpVarBind
			for _, vb := range req.VarBinds {
				switch req.PDUTag {
				case berTagGetReq:
					if found, ok := tbl[vb.OID]; ok {
						respVBs = append(respVBs, found)
					} else {
						respVBs = append(respVBs, snmpVarBind{OID: vb.OID, Tag: berTagNoSuchObj})
					}
				case berTagGetNextReq:
					var next *snmpVarBind
					for _, o := range oids {
						if compareOID(o, vb.OID) > 0 {
							v := tbl[o]
							next = &v
							break
						}
					}
					if next != nil {
						respVBs = append(respVBs, *next)
					} else {
						respVBs = append(respVBs, snmpVarBind{OID: vb.OID, Tag: berTagEndOfMibView})
					}
				}
			}
			pkt, err := buildSNMPPacket(req.Version, req.Community, berTagGetResp, req.ReqID, 0, 0, respVBs)
			if err == nil {
				_, _ = pc.WriteTo(pkt, addr)
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(pc.LocalAddr().String())
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func compareOID(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	n := len(pa)
	if len(pb) < n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		na, _ := strconv.ParseUint(pa[i], 10, 64)
		nb, _ := strconv.ParseUint(pb[i], 10, 64)
		if na < nb {
			return -1
		}
		if na > nb {
			return 1
		}
	}
	if len(pa) < len(pb) {
		return -1
	}
	if len(pa) > len(pb) {
		return 1
	}
	return 0
}

func TestCollectSNMPNAS(t *testing.T) {
	var mu sync.Mutex
	rxCounter := uint64(5000000)
	txCounter := uint64(2000000)

	host, port := startFakeSNMP(t, "nas-ro", func() map[string]snmpVarBind {
		mu.Lock()
		defer mu.Unlock()
		return map[string]snmpVarBind{
			oidSysDescr:               {OID: oidSysDescr, Tag: berTagOctetStr, Bytes: []byte("Synology DS923+ DSM 7.2")},
			oidSysUpTime:              {OID: oidSysUpTime, Tag: berTagTimeTicks, Uint: 12345600},
			oidSysName:                {OID: oidSysName, Tag: berTagOctetStr, Bytes: []byte("nas-main")},
			oidHrProcessorLoad + ".1": {OID: oidHrProcessorLoad + ".1", Tag: berTagInt, Int: 20},
			oidHrProcessorLoad + ".2": {OID: oidHrProcessorLoad + ".2", Tag: berTagInt, Int: 40},
			oidHrStorageType + ".1":   {OID: oidHrStorageType + ".1", Tag: berTagOID, OIDv: oidHrStorageRAM},
			oidHrStorageDescr + ".1":  {OID: oidHrStorageDescr + ".1", Tag: berTagOctetStr, Bytes: []byte("Physical memory")},
			oidHrStorageUnits + ".1":  {OID: oidHrStorageUnits + ".1", Tag: berTagInt, Int: 1024},
			oidHrStorageSize + ".1":   {OID: oidHrStorageSize + ".1", Tag: berTagInt, Int: 8000000},
			oidHrStorageUsed + ".1":   {OID: oidHrStorageUsed + ".1", Tag: berTagInt, Int: 4000000},
			oidHrStorageType + ".2":   {OID: oidHrStorageType + ".2", Tag: berTagOID, OIDv: oidHrStorageDisk},
			oidHrStorageDescr + ".2":  {OID: oidHrStorageDescr + ".2", Tag: berTagOctetStr, Bytes: []byte("/volume1")},
			oidHrStorageUnits + ".2":  {OID: oidHrStorageUnits + ".2", Tag: berTagInt, Int: 4096},
			oidHrStorageSize + ".2":   {OID: oidHrStorageSize + ".2", Tag: berTagInt, Int: 1000000},
			oidHrStorageUsed + ".2":   {OID: oidHrStorageUsed + ".2", Tag: berTagInt, Int: 880000},
			oidUcdLoad1:               {OID: oidUcdLoad1, Tag: berTagOctetStr, Bytes: []byte("1.25")},
			oidIfType + ".1":          {OID: oidIfType + ".1", Tag: berTagInt, Int: 24}, // lo
			oidIfType + ".2":          {OID: oidIfType + ".2", Tag: berTagInt, Int: 6},  // ethernet
			oidIfHCInOctets + ".1":    {OID: oidIfHCInOctets + ".1", Tag: berTagCounter64, Uint: 999999},
			oidIfHCInOctets + ".2":    {OID: oidIfHCInOctets + ".2", Tag: berTagCounter64, Uint: rxCounter},
			oidIfHCOutOctets + ".2":   {OID: oidIfHCOutOctets + ".2", Tag: berTagCounter64, Uint: txCounter},
		}
	})

	ctx := context.Background()
	t1 := time.Now().UTC()
	snap1, err := collectSNMP(ctx, host, port, SNMPTargetConfig{Version: "2c", DiskMount: "/volume1", TimeoutSec: 2}, "nas-ro", nil, t1)
	if err != nil {
		t.Fatalf("collectSNMP 1 failed: %v", err)
	}
	if snap1.SysName != "nas-main" || snap1.CPUPct == nil || *snap1.CPUPct != 30.0 {
		t.Fatalf("unexpected cpu/sysname: %+v", snap1)
	}
	if snap1.MemPct == nil || *snap1.MemPct != 50.0 {
		t.Fatalf("expected mem 50%%, got %v", snap1.MemPct)
	}
	if snap1.DiskPct == nil || *snap1.DiskPct != 88.0 {
		t.Fatalf("expected disk 88%%, got %v", snap1.DiskPct)
	}
	if snap1.Load1 == nil || *snap1.Load1 != 1.25 {
		t.Fatalf("expected load1 1.25, got %v", snap1.Load1)
	}
	if snap1.UptimeSec == nil || *snap1.UptimeSec != 123456 {
		t.Fatalf("expected uptime 123456, got %v", snap1.UptimeSec)
	}

	// Second poll 10s later with increased network counters -> rate computed.
	mu.Lock()
	rxCounter += 200000
	txCounter += 100000
	mu.Unlock()
	prev := &Sample{CollectedAt: t1, Reachable: true, RawCounters: snap1.RawCounters}
	snap2, err := collectSNMP(ctx, host, port, SNMPTargetConfig{Version: "2c", DiskMount: "/volume1", TimeoutSec: 2}, "nas-ro", prev, t1.Add(10*time.Second))
	if err != nil {
		t.Fatalf("collectSNMP 2 failed: %v", err)
	}
	if snap2.NetRxBps == nil || *snap2.NetRxBps != 20000 {
		t.Fatalf("expected net rx 20000 B/s, got %v", snap2.NetRxBps)
	}
	if snap2.NetTxBps == nil || *snap2.NetTxBps != 10000 {
		t.Fatalf("expected net tx 10000 B/s, got %v", snap2.NetTxBps)
	}

	// Wrong community times out cleanly.
	if _, err := collectSNMP(ctx, host, port, SNMPTargetConfig{Version: "2c", TimeoutSec: 1}, "wrong", nil, t1); err == nil {
		t.Fatal("expected error with wrong community")
	}
}

func TestParseNodeExporter(t *testing.T) {
	body := `
# HELP node_cpu_seconds_total Seconds the CPUs spent in each mode.
node_cpu_seconds_total{cpu="0",mode="idle"} 900.0
node_cpu_seconds_total{cpu="0",mode="user"} 100.0
node_memory_MemTotal_bytes 8589934592
node_memory_MemAvailable_bytes 2147483648
node_load1 0.85
node_boot_time_seconds 1700000000
node_network_receive_bytes_total{device="lo"} 999999
node_network_receive_bytes_total{device="eth0"} 500000
node_network_transmit_bytes_total{device="eth0"} 250000
node_filesystem_size_bytes{device="/dev/vda1",fstype="ext4",mountpoint="/"} 100000000000
node_filesystem_avail_bytes{device="/dev/vda1",fstype="ext4",mountpoint="/"} 20000000000
node_systemd_unit_state{name="docker.service",state="active"} 1
node_systemd_unit_state{name="docker.service",state="failed"} 0
`
	now := time.Unix(1700010000, 0).UTC()
	prev := &Sample{
		CollectedAt: now.Add(-10 * time.Second),
		Reachable:   true,
		RawCounters: RawCounters{CPUTotal: 90000, CPUIdle: 82500, NetRxBytes: 400000, NetTxBytes: 200000},
	}
	snap := parseNodeExporter(body, "/", prev, now)
	// CPUTotal = 100000, CPUIdle = 90000 -> delta total=10000, delta idle=7500 -> 25% CPU
	if snap.CPUPct == nil || *snap.CPUPct != 25.0 {
		t.Fatalf("expected cpu 25%%, got %v", snap.CPUPct)
	}
	if snap.MemPct == nil || *snap.MemPct != 75.0 {
		t.Fatalf("expected mem 75%%, got %v", snap.MemPct)
	}
	if snap.DiskPct == nil || *snap.DiskPct != 80.0 {
		t.Fatalf("expected disk 80%%, got %v", snap.DiskPct)
	}
	if snap.UptimeSec == nil || *snap.UptimeSec != 10000 {
		t.Fatalf("expected uptime 10000, got %v", snap.UptimeSec)
	}
	if snap.NetRxBps == nil || *snap.NetRxBps != 10000 {
		t.Fatalf("expected net rx 10000, got %v", snap.NetRxBps)
	}
	if len(snap.SystemdUnits) != 1 || snap.SystemdUnits[0].Name != "docker.service" {
		t.Fatalf("unexpected units: %+v", snap.SystemdUnits)
	}
}

func TestWebhookAndSMTPNotifications(t *testing.T) {
	// 1. Webhook with HMAC-SHA256 signature verification
	var gotBody []byte
	var gotSig string
	wh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("X-OpsGate-Signature")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(204)
	}))
	defer wh.Close()

	val := 92.5
	thr := 85.0
	payload := notificationPayload{
		Event: "alert.firing", RuleName: "NAS disk high", Severity: "critical", Status: "firing",
		Metric: "disk_pct", TargetName: "nas-main", Value: &val, Threshold: &thr,
		Message: "NAS disk at 92.5%", Timestamp: time.Now().UTC(),
	}
	if err := sendWebhook(context.Background(), WebhookChannelConfig{URL: wh.URL}, "super-secret", payload); err != nil {
		t.Fatalf("sendWebhook failed: %v", err)
	}
	mac := hmac.New(sha256.New, []byte("super-secret"))
	mac.Write(gotBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != wantSig {
		t.Fatalf("signature mismatch: got %q want %q", gotSig, wantSig)
	}

	// 2. Email delivery against a minimal local SMTP server
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var smtpData string
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
		writeLine := func(s string) { _, _ = rw.WriteString(s + "\r\n"); _ = rw.Flush() }
		writeLine("220 localhost ESMTP")
		var inData bool
		var buf strings.Builder
		for {
			line, err := rw.ReadString('\n')
			if err != nil {
				return
			}
			trim := strings.TrimRight(line, "\r\n")
			if inData {
				if trim == "." {
					inData = false
					smtpData = buf.String()
					writeLine("250 OK")
					continue
				}
				buf.WriteString(line)
				continue
			}
			upper := strings.ToUpper(trim)
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				writeLine("250-localhost")
				writeLine("250 OK")
			case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
				writeLine("250 OK")
			case upper == "DATA":
				inData = true
				writeLine("354 End data with <CR><LF>.<CR><LF>")
			case upper == "QUIT":
				writeLine("221 Bye")
				return
			default:
				writeLine("250 OK")
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	err = sendEmail(context.Background(), EmailChannelConfig{
		Host: host, Port: port, From: "opsgate@example.com", To: []string{"ops@example.com"}, TLSMode: "none",
	}, "", payload)
	if err != nil {
		t.Fatalf("sendEmail failed: %v", err)
	}
	<-done
	if !strings.Contains(smtpData, "Subject: [OpsGate FIRING/CRITICAL] NAS disk high") || !strings.Contains(smtpData, "NAS disk at 92.5%") {
		t.Fatalf("unexpected email body: %q", smtpData)
	}
}

func TestSlackDiscordTelegramNtfyNotifications(t *testing.T) {
	var paths []string
	var bodies []string
	var titles []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		paths = append(paths, r.URL.Path)
		bodies = append(bodies, string(b))
		titles = append(titles, r.Header.Get("Title"))
		w.WriteHeader(200)
	}))
	defer srv.Close()

	payload := notificationPayload{
		Event: EventBackupFailed, RuleName: "Backup failed: prod-pg", Severity: "critical",
		Status: EventBackupFailed, Message: "pg_dump exited 1", Timestamp: time.Now().UTC(),
	}
	ctx := context.Background()
	if err := deliverNotification(ctx, &AlertChannel{Kind: ChannelSlack, Config: json.RawMessage(`{"url":"` + srv.URL + `/slack"}`)}, "", payload); err != nil {
		t.Fatalf("slack: %v", err)
	}
	if err := deliverNotification(ctx, &AlertChannel{Kind: ChannelDiscord, Config: json.RawMessage(`{"url":"` + srv.URL + `/discord"}`)}, "", payload); err != nil {
		t.Fatalf("discord: %v", err)
	}
	if err := deliverNotification(ctx, &AlertChannel{Kind: ChannelTelegram, Config: json.RawMessage(`{"chat_id":"-10042","base_url":"` + srv.URL + `"}`)}, "123:BOT", payload); err != nil {
		t.Fatalf("telegram: %v", err)
	}
	if err := deliverNotification(ctx, &AlertChannel{Kind: ChannelNtfy, Config: json.RawMessage(`{"url":"` + srv.URL + `/opsgate-topic"}`)}, "tk_abc", payload); err != nil {
		t.Fatalf("ntfy: %v", err)
	}
	if len(paths) != 4 || paths[2] != "/bot123:BOT/sendMessage" {
		t.Fatalf("unexpected paths: %v", paths)
	}
	if !strings.Contains(bodies[0], "prod-pg") || !strings.Contains(bodies[1], `"embeds"`) || !strings.Contains(bodies[2], `"-10042"`) || bodies[3] != "pg_dump exited 1" || !strings.Contains(titles[3], "prod-pg") {
		t.Fatalf("unexpected payloads: bodies=%v titles=%v", bodies, titles)
	}
}

func TestDiscordTagsTheRoleWhenCritical(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()
	in := AlertChannelInput{Name: "d", Kind: ChannelDiscord, Config: json.RawMessage(`{"url":"` + srv.URL + `","role_id":"<@&123456789012345678>"}`)}
	cfg, _, err := ValidateChannel(&in)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		event, severity, status string
		tagged                  bool
	}{
		{"alert.firing", "critical", "firing", true}, {EventBackupFailed, "critical", EventBackupFailed, true}, {"test", "info", "firing", true},
		{"alert.firing", "warning", "firing", false}, {"alert.resolved", "critical", "resolved", false},
	} {
		p := notificationPayload{Event: c.event, Severity: c.severity, Status: c.status}
		if err := deliverNotification(context.Background(), &AlertChannel{Kind: ChannelDiscord, Config: cfg}, "", p); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Content string `json:"content"`
			Allowed struct {
				Roles []string `json:"roles"`
			} `json:"allowed_mentions"`
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(err)
		}
		if tagged := got.Content == "<@&123456789012345678>" && len(got.Allowed.Roles) == 1; tagged != c.tagged || (!c.tagged && got.Content != "") {
			t.Errorf("%+v: %s", c, body)
		}
	}
	in.Config = json.RawMessage(`{"url":"` + srv.URL + `","role_id":"@everyone"}`)
	if _, _, err := ValidateChannel(&in); err == nil {
		t.Error("a role that is not an ID is accepted")
	}
}

func TestValidationRejectsUnsafeInputs(t *testing.T) {
	// The agent only knows its own modules
	if _, _, err := ValidateTarget(&TargetInput{
		Name: "web", Kind: KindAgent, Config: json.RawMessage(`{"url":"https://ops.example","modules":["ports","shell"]}`),
	}, false); err == nil {
		t.Fatal("expected an unknown agent module to fail")
	}
	// SNMP without community on create
	if _, _, err := ValidateTarget(&TargetInput{
		Name: "nas", Kind: KindSNMP, Address: "192.168.1.5",
	}, false); err == nil {
		t.Fatal("expected snmp target without community to fail")
	}
	// Invalid webhook scheme
	if _, _, err := ValidateChannel(&AlertChannelInput{
		Name: "wh", Kind: ChannelWebhook, Config: json.RawMessage(`{"url":"file:///etc/passwd"}`),
	}); err == nil {
		t.Fatal("expected non-http webhook url to fail")
	}
}
