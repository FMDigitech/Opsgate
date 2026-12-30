package httpserver_test

import (
	"bufio"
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

// Minimal BER helpers for the integration-test NAS SNMP simulator (speaks real UDP SNMPv2c).
func testBerLen(n int) []byte {
	if n < 0x80 {
		return []byte{byte(n)}
	}
	return []byte{0x82, byte(n >> 8), byte(n)}
}

func testBerWrap(tag byte, b []byte) []byte {
	return append(append([]byte{tag}, testBerLen(len(b))...), b...)
}

func testBerInt(v int64) []byte {
	var buf [9]byte
	i := 9
	for {
		i--
		buf[i] = byte(v & 0xff)
		v >>= 8
		if (v == 0 && buf[i]&0x80 == 0) || (v == -1 && buf[i]&0x80 != 0) {
			break
		}
	}
	return testBerWrap(0x02, buf[i:])
}

func testBerUint(tag byte, v uint64) []byte {
	var buf [9]byte
	i := 9
	for {
		i--
		buf[i] = byte(v & 0xff)
		v >>= 8
		if v == 0 {
			break
		}
	}
	if buf[i]&0x80 != 0 {
		i--
		buf[i] = 0
	}
	return testBerWrap(tag, buf[i:])
}

func testBerOID(oid string) []byte {
	parts := strings.Split(oid, ".")
	n0, _ := strconv.ParseUint(parts[0], 10, 64)
	n1, _ := strconv.ParseUint(parts[1], 10, 64)
	out := []byte{byte(n0*40 + n1)}
	for _, p := range parts[2:] {
		n, _ := strconv.ParseUint(p, 10, 64)
		if n == 0 {
			out = append(out, 0)
			continue
		}
		var tmp [10]byte
		idx := len(tmp)
		for n > 0 {
			idx--
			tmp[idx] = byte(n & 0x7f)
			n >>= 7
		}
		for j := idx; j < len(tmp)-1; j++ {
			tmp[j] |= 0x80
		}
		out = append(out, tmp[idx:]...)
	}
	return testBerWrap(0x06, out)
}

func testBerRead(data []byte) (tag byte, val, rest []byte, ok bool) {
	if len(data) < 2 {
		return 0, nil, nil, false
	}
	tag = data[0]
	l := int(data[1])
	pos := 2
	if l&0x80 != 0 {
		nb := l & 0x7f
		if len(data) < pos+nb {
			return 0, nil, nil, false
		}
		l = 0
		for i := 0; i < nb; i++ {
			l = (l << 8) | int(data[pos+i])
		}
		pos += nb
	}
	if len(data) < pos+l {
		return 0, nil, nil, false
	}
	return tag, data[pos : pos+l], data[pos+l:], true
}

func testDecodeOID(b []byte) string {
	var sb strings.Builder
	sb.WriteString(strconv.Itoa(int(b[0]) / 40))
	sb.WriteByte('.')
	sb.WriteString(strconv.Itoa(int(b[0]) % 40))
	var sub uint64
	for _, c := range b[1:] {
		sub = (sub << 7) | uint64(c&0x7f)
		if c&0x80 == 0 {
			sb.WriteByte('.')
			sb.WriteString(strconv.FormatUint(sub, 10))
			sub = 0
		}
	}
	return sb.String()
}

func testCmpOID(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		na, _ := strconv.ParseUint(pa[i], 10, 64)
		nb, _ := strconv.ParseUint(pb[i], 10, 64)
		if na != nb {
			if na < nb {
				return -1
			}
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

type simNAS struct {
	mu      sync.Mutex
	diskPct int64
	cpuPct  int64
}

func startSimNAS(t *testing.T, community string) (*simNAS, string, int) {
	t.Helper()
	nas := &simNAS{diskPct: 92, cpuPct: 35}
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
			_, seq, _, ok := testBerRead(buf[:n])
			if !ok {
				continue
			}
			_, verB, rest, ok := testBerRead(seq)
			if !ok {
				continue
			}
			_, commB, rest, ok := testBerRead(rest)
			if !ok || string(commB) != community {
				continue
			}
			pduTag, pduBody, _, ok := testBerRead(rest)
			if !ok {
				continue
			}
			_, reqIDB, rest, ok := testBerRead(pduBody)
			if !ok {
				continue
			}
			_, _, rest, _ = testBerRead(rest)
			_, _, rest, _ = testBerRead(rest)
			_, vbList, _, ok := testBerRead(rest)
			if !ok {
				continue
			}

			nas.mu.Lock()
			dPct, cPct := nas.diskPct, nas.cpuPct
			nas.mu.Unlock()

			tbl := map[string][]byte{
				"1.3.6.1.2.1.1.1.0":        testBerWrap(0x04, []byte("TrueNAS SCALE 24.10")),
				"1.3.6.1.2.1.1.3.0":        testBerUint(0x43, 8640000),
				"1.3.6.1.2.1.1.5.0":        testBerWrap(0x04, []byte("office-nas")),
				"1.3.6.1.2.1.25.2.3.1.2.1": testBerOID("1.3.6.1.2.1.25.2.1.2"),
				"1.3.6.1.2.1.25.2.3.1.3.1": testBerWrap(0x04, []byte("Physical RAM")),
				"1.3.6.1.2.1.25.2.3.1.4.1": testBerInt(1024),
				"1.3.6.1.2.1.25.2.3.1.5.1": testBerInt(16000000),
				"1.3.6.1.2.1.25.2.3.1.6.1": testBerInt(6400000),
				"1.3.6.1.2.1.25.2.3.1.2.2": testBerOID("1.3.6.1.2.1.25.2.1.4"),
				"1.3.6.1.2.1.25.2.3.1.3.2": testBerWrap(0x04, []byte("/mnt/tank")),
				"1.3.6.1.2.1.25.2.3.1.4.2": testBerInt(4096),
				"1.3.6.1.2.1.25.2.3.1.5.2": testBerInt(1000000),
				"1.3.6.1.2.1.25.2.3.1.6.2": testBerInt(dPct * 10000),
				"1.3.6.1.2.1.25.3.3.1.2.1": testBerInt(cPct),
			}
			oids := make([]string, 0, len(tbl))
			for k := range tbl {
				oids = append(oids, k)
			}
			sort.Slice(oids, func(i, j int) bool { return testCmpOID(oids[i], oids[j]) < 0 })

			var outVBs []byte
			for len(vbList) > 0 {
				_, vb, next, ok := testBerRead(vbList)
				if !ok {
					break
				}
				vbList = next
				_, oidB, _, ok := testBerRead(vb)
				if !ok {
					continue
				}
				oid := testDecodeOID(oidB)
				if pduTag == 0xA0 {
					if v, found := tbl[oid]; found {
						outVBs = append(outVBs, testBerWrap(0x30, append(testBerOID(oid), v...))...)
					} else {
						outVBs = append(outVBs, testBerWrap(0x30, append(testBerOID(oid), 0x80, 0x00))...)
					}
				} else if pduTag == 0xA1 {
					matched := false
					for _, k := range oids {
						if testCmpOID(k, oid) > 0 {
							outVBs = append(outVBs, testBerWrap(0x30, append(testBerOID(k), tbl[k]...))...)
							matched = true
							break
						}
					}
					if !matched {
						outVBs = append(outVBs, testBerWrap(0x30, append(testBerOID(oid), 0x82, 0x00))...)
					}
				}
			}
			pdu := append(testBerWrap(0x02, reqIDB), testBerInt(0)...)
			pdu = append(pdu, testBerInt(0)...)
			pdu = append(pdu, testBerWrap(0x30, outVBs)...)
			msg := append(testBerWrap(0x02, verB), testBerWrap(0x04, commB)...)
			msg = append(msg, testBerWrap(0xA2, pdu)...)
			_, _ = pc.WriteTo(testBerWrap(0x30, msg), addr)
		}
	}()

	h, pStr, _ := net.SplitHostPort(pc.LocalAddr().String())
	p, _ := strconv.Atoi(pStr)
	return nas, h, p
}

// End-to-end M7 test:
// - NAS without SSH monitored via real SNMPv2c UDP packets
// - node_exporter target scraped via HTTP
// - HTTP & TCP service checks
// - Threshold alert fires & delivers HMAC-signed webhook + SMTP email, then resolves on recovery
// - RBAC checks & all 5 MCP tools (fleet_overview, metric_history, recent_errors, list_services, list_alerts)
func TestM7MonitoringSNMPAlertsAndMCP(t *testing.T) {
	e := setup(t)
	adminC := e.login(t, adminEmail, adminPass)
	readerC := e.login(t, readerEmail, readerPass)

	// 1. Start simulated NAS (SNMP only, no SSH!)
	nas, nasHost, nasPort := startSimNAS(t, "secret-community")

	// 2. Start fake node_exporter
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `
node_memory_MemTotal_bytes 4294967296
node_memory_MemAvailable_bytes 1073741824
node_load1 0.55
node_filesystem_size_bytes{fstype="ext4",mountpoint="/"} 50000000000
node_filesystem_avail_bytes{fstype="ext4",mountpoint="/"} 25000000000
`)
	}))
	defer prom.Close()

	// 3. Start toggleable HTTP service for service check
	var svcMu sync.Mutex
	svcHealthy := false
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		svcMu.Lock()
		ok := svcHealthy
		svcMu.Unlock()
		if ok {
			w.WriteHeader(200)
			_, _ = io.WriteString(w, "healthy")
		} else {
			w.WriteHeader(503)
		}
	}))
	defer svc.Close()

	// 4. Start webhook receiver + local SMTP server
	var whMu sync.Mutex
	var whEvents []map[string]any
	var whSigs []string
	webhookSecret := "wh-signing-key"
	wh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(webhookSecret))
		mac.Write(body)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if r.Header.Get("X-OpsGate-Signature") != want {
			t.Errorf("bad webhook HMAC signature")
		}
		var ev map[string]any
		_ = json.Unmarshal(body, &ev)
		if name, _ := ev["rule_name"].(string); strings.HasPrefix(name, "office-nas · ") {
			return // from the services of the target (TestAgentServices): only the custom rules are counted here
		}
		whMu.Lock()
		whEvents = append(whEvents, ev)
		whSigs = append(whSigs, r.Header.Get("X-OpsGate-Signature"))
		whMu.Unlock()
		w.WriteHeader(200)
	}))
	defer wh.Close()

	smtpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer smtpLn.Close()
	var smtpMu sync.Mutex
	var emails []string
	go func() {
		for {
			conn, err := smtpLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				rw := bufio.NewReadWriter(bufio.NewReader(c), bufio.NewWriter(c))
				wl := func(s string) { _, _ = rw.WriteString(s + "\r\n"); _ = rw.Flush() }
				wl("220 test ESMTP")
				inData := false
				var b strings.Builder
				for {
					line, err := rw.ReadString('\n')
					if err != nil {
						return
					}
					tr := strings.TrimRight(line, "\r\n")
					if inData {
						if tr == "." {
							inData = false
							smtpMu.Lock()
							emails = append(emails, b.String())
							smtpMu.Unlock()
							b.Reset()
							wl("250 OK")
							continue
						}
						b.WriteString(line)
						continue
					}
					u := strings.ToUpper(tr)
					switch {
					case strings.HasPrefix(u, "EHLO"), strings.HasPrefix(u, "HELO"):
						wl("250 OK")
					case u == "DATA":
						inData = true
						wl("354 Go")
					case u == "QUIT":
						wl("221 Bye")
						return
					default:
						wl("250 OK")
					}
				}
			}(conn)
		}
	}()
	smtpHost, smtpPortStr, _ := net.SplitHostPort(smtpLn.Addr().String())
	smtpPort, _ := strconv.Atoi(smtpPortStr)

	// RBAC: read-only user cannot create targets or channels
	if resp, _ := e.do(t, "POST", "/api/monitoring/targets", map[string]any{
		"name": "ro-attempt", "kind": "snmp", "address": nasHost, "port": nasPort, "secret": "x",
	}, readerC); resp.StatusCode != 403 {
		t.Fatalf("expected 403 for readonly target create, got %d", resp.StatusCode)
	}

	// Create Webhook & Email channels
	resp, body := e.do(t, "POST", "/api/monitoring/channels", map[string]any{
		"name":   "ops-webhook",
		"kind":   "webhook",
		"config": map[string]any{"url": wh.URL},
		"secret": webhookSecret,
	}, adminC)
	if resp.StatusCode != 201 {
		t.Fatalf("create webhook channel: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), webhookSecret) {
		t.Fatal("webhook secret leaked in response")
	}
	var whCh struct{ ID int64 }
	_ = json.Unmarshal(body, &whCh)

	resp, body = e.do(t, "POST", "/api/monitoring/channels", map[string]any{
		"name": "ops-email",
		"kind": "email",
		"config": map[string]any{
			"host": smtpHost, "port": smtpPort, "from": "opsgate@example.com",
			"to": []string{"oncall@example.com"}, "tls_mode": "none",
		},
	}, adminC)
	if resp.StatusCode != 201 {
		t.Fatalf("create email channel: %d %s", resp.StatusCode, body)
	}
	var emailCh struct{ ID int64 }
	_ = json.Unmarshal(body, &emailCh)

	// Test email channel directly
	resp, body = e.do(t, "POST", "/api/monitoring/channels/"+strconv.FormatInt(emailCh.ID, 10)+"/test", nil, adminC)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("test email channel failed: %d %s", resp.StatusCode, body)
	}

	// Create SNMP NAS target (no SSH!)
	resp, body = e.do(t, "POST", "/api/monitoring/targets", map[string]any{
		"name":    "office-nas",
		"kind":    "snmp",
		"address": nasHost,
		"port":    nasPort,
		"config":  map[string]any{"version": "2c", "disk_mount": "/mnt/tank"},
		"secret":  "secret-community",
	}, adminC)
	if resp.StatusCode != 201 {
		t.Fatalf("create snmp target: %d %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "secret-community") {
		t.Fatal("snmp community leaked in API response")
	}
	var nasTarget struct{ ID int64 }
	_ = json.Unmarshal(body, &nasTarget)

	// Create node_exporter target
	resp, body = e.do(t, "POST", "/api/monitoring/targets", map[string]any{
		"name":   "prom-node",
		"kind":   "node_exporter",
		"config": map[string]any{"url": prom.URL},
	}, adminC)
	if resp.StatusCode != 201 {
		t.Fatalf("create prom target: %d %s", resp.StatusCode, body)
	}
	var promTarget struct{ ID int64 }
	_ = json.Unmarshal(body, &promTarget)

	// Create HTTP service check
	resp, body = e.do(t, "POST", "/api/monitoring/checks", map[string]any{
		"name":   "web-health",
		"kind":   "http",
		"config": map[string]any{"url": svc.URL, "expect_status": 200, "contains": "healthy"},
	}, adminC)
	if resp.StatusCode != 201 {
		t.Fatalf("create http check: %d %s", resp.StatusCode, body)
	}
	var httpChk struct{ ID int64 }
	_ = json.Unmarshal(body, &httpChk)

	// Create alert rules: NAS disk >= 85% AND service check down
	resp, body = e.do(t, "POST", "/api/monitoring/rules", map[string]any{
		"name":        "NAS Disk Critical",
		"target_id":   nasTarget.ID,
		"metric":      "disk_pct",
		"operator":    "gte",
		"threshold":   85,
		"severity":    "critical",
		"consecutive": 1,
		"channel_ids": []int64{whCh.ID, emailCh.ID},
	}, adminC)
	if resp.StatusCode != 201 {
		t.Fatalf("create disk rule: %d %s", resp.StatusCode, body)
	}
	resp, body = e.do(t, "POST", "/api/monitoring/rules", map[string]any{
		"name":        "Web Service Down",
		"check_id":    httpChk.ID,
		"metric":      "service_down",
		"severity":    "critical",
		"consecutive": 1,
		"channel_ids": []int64{whCh.ID},
	}, adminC)
	if resp.StatusCode != 201 {
		t.Fatalf("create service rule: %d %s", resp.StatusCode, body)
	}

	// Poll NAS (disk is 92% >= 85%) -> metrics recorded & alert fires to both webhook + email!
	resp, body = e.do(t, "POST", "/api/monitoring/targets/"+strconv.FormatInt(nasTarget.ID, 10)+"/poll", nil, adminC)
	if resp.StatusCode != 200 {
		t.Fatalf("poll nas: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"disk_pct":92`) || !strings.Contains(string(body), `"cpu_pct":35`) {
		t.Fatalf("unexpected NAS snapshot: %s", body)
	}

	// Poll node_exporter
	resp, body = e.do(t, "POST", "/api/monitoring/targets/"+strconv.FormatInt(promTarget.ID, 10)+"/poll", nil, adminC)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"mem_pct":75`) {
		t.Fatalf("poll prom: %d %s", resp.StatusCode, body)
	}

	// Run failing HTTP service check -> triggers service_down alert
	resp, body = e.do(t, "POST", "/api/monitoring/checks/"+strconv.FormatInt(httpChk.ID, 10)+"/run", nil, adminC)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"last_status":"down"`) {
		t.Fatalf("run failing check: %d %s", resp.StatusCode, body)
	}

	// Verify webhook received firing alerts and email received test + firing alert
	whMu.Lock()
	whCount := len(whEvents)
	whMu.Unlock()
	if whCount != 2 {
		t.Fatalf("expected 2 firing webhook alerts (disk + service), got %d", whCount)
	}
	smtpMu.Lock()
	emailCount := len(emails)
	smtpMu.Unlock()
	if emailCount < 2 {
		t.Fatalf("expected at least 2 emails (test + NAS alert), got %d", emailCount)
	}

	// Recover NAS disk to 60% & HTTP service to 200 -> both alerts should resolve!
	nas.mu.Lock()
	nas.diskPct = 60
	nas.mu.Unlock()
	svcMu.Lock()
	svcHealthy = true
	svcMu.Unlock()

	e.do(t, "POST", "/api/monitoring/targets/"+strconv.FormatInt(nasTarget.ID, 10)+"/poll", nil, adminC)
	e.do(t, "POST", "/api/monitoring/checks/"+strconv.FormatInt(httpChk.ID, 10)+"/run", nil, adminC)

	whMu.Lock()
	whAfter := len(whEvents)
	lastStatus := whEvents[len(whEvents)-1]["status"]
	whMu.Unlock()
	if whAfter != 4 || lastStatus != "resolved" {
		t.Fatalf("expected 4 webhook events ending with resolved, got %d last=%v", whAfter, lastStatus)
	}

	// Check historical samples endpoint
	resp, body = e.do(t, "GET", "/api/monitoring/targets/"+strconv.FormatInt(nasTarget.ID, 10)+"/metrics?timeframe=1h", nil, readerC)
	if resp.StatusCode != 200 {
		t.Fatalf("metrics history: %d %s", resp.StatusCode, body)
	}
	var samples []map[string]any
	_ = json.Unmarshal(body, &samples)
	if len(samples) != 2 {
		t.Fatalf("expected 2 NAS samples, got %d", len(samples))
	}

	// Test MCP tools with a read-only token
	resp, body = e.do(t, "POST", "/api/tokens", map[string]any{"name": "m7-mcp", "level": "read"}, adminC)
	if resp.StatusCode != 201 {
		t.Fatalf("create mcp token: %d %s", resp.StatusCode, body)
	}
	var tok struct{ Token string }
	_ = json.Unmarshal(body, &tok)

	mcpCall := func(name string, args map[string]any) string {
		t.Helper()
		resp, body := e.do(t, "POST", "/mcp", map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		}, nil, "Authorization", "Bearer "+tok.Token)
		if resp.StatusCode != 200 {
			t.Fatalf("mcp %s: %d %s", name, resp.StatusCode, body)
		}
		var rpc struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct{ Text string }
			}
		}
		_ = json.Unmarshal(body, &rpc)
		if rpc.Result.IsError || len(rpc.Result.Content) == 0 {
			t.Fatalf("mcp %s returned error: %s", name, body)
		}
		return rpc.Result.Content[0].Text
	}

	if out := mcpCall("fleet_overview", map[string]any{}); !strings.Contains(out, "office-nas") || !strings.Contains(out, "prom-node") {
		t.Fatalf("fleet_overview missing targets: %s", out)
	}
	if out := mcpCall("metric_history", map[string]any{"target": "office-nas", "timeframe": "1h"}); !strings.Contains(out, `"disk_pct":60`) {
		t.Fatalf("metric_history missing sample: %s", out)
	}
	if out := mcpCall("list_services", map[string]any{}); !strings.Contains(out, "web-health") {
		t.Fatalf("list_services missing check: %s", out)
	}
	if out := mcpCall("list_alerts", map[string]any{}); !strings.Contains(out, "NAS Disk Critical") {
		t.Fatalf("list_alerts missing rule: %s", out)
	}
	if out := mcpCall("recent_errors", map[string]any{}); !strings.Contains(out, "firing_alerts") {
		t.Fatalf("recent_errors unexpected: %s", out)
	}

	// Verify audit trail recorded alert firing & resolution
	entries := e.auditEntries(t)
	if !hasAudit(entries, "alert.fired", "ok", "monitor") {
		t.Errorf("expected alert.fired in audit log")
	}
	if !hasAudit(entries, "alert.resolved", "ok", "monitor") {
		t.Errorf("expected alert.resolved in audit log")
	}
	// Make sure timeout doesn't hang cleanup
	_ = time.Second
}
