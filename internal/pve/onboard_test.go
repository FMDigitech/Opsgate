package pve

import (
	"strings"
	"testing"
)

const sampleOut = `@@@ro
{"full-tokenid":"opsgate-ro@pve!og-1","info":{"privsep":"0"},"value":"11111111-2222-3333"}
@@@ops
{
  "full-tokenid": "opsgate-ops@pve!og-1",
  "value": "44444444-5555-6666"
}
@@@cert
[{"filename":"pve-ssl.pem","fingerprint":"AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"}]
`

func TestParseOnboarding(t *testing.T) {
	o, err := ParseOnboarding(sampleOut)
	if err != nil {
		t.Fatal(err)
	}
	if o.MonitorToken != "opsgate-ro@pve!og-1=11111111-2222-3333" || o.OpsToken != "opsgate-ops@pve!og-1=44444444-5555-6666" {
		t.Errorf("tokens: %+v", o)
	}
	if !o.HasCert("aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899") || o.HasCert(strings.Repeat("00", 32)) {
		t.Errorf("cert match: %v", o.CertFingerprints)
	}
	// a table instead of JSON (old Proxmox) must fail clearly, not produce garbage tokens
	if _, err := ParseOnboarding("@@@ro\n┌──────┐\n│ full │\n"); err == nil {
		t.Error("table output accepted")
	}
}

func TestOnboardScriptIsFixedText(t *testing.T) {
	a, _ := OnboardScript()
	b, _ := OnboardScript()
	if a == b || !strings.Contains(a, "--output-format json") || strings.Count(a, "og-") != 2 {
		t.Errorf("script: %s", a)
	}
}

func TestRefreshScriptOnlyTouchesRoles(t *testing.T) {
	s := RefreshScript()
	if !strings.Contains(s, "role modify OpsGateOps") || !strings.Contains(s, "VM.Allocate") || strings.Contains(s, "token add") {
		t.Errorf("refresh script: %s", s)
	}
}
