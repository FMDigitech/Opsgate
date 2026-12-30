package pve

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Privileges of the operations role: only what the implemented actions need. Power and snapshot, then backup (VM.Backup),
// clone, create, edit and delete (VM.Allocate, VM.Clone, the VM.Config.* family, disk space) and the console (VM.Console). Connecting the cluster again refreshes the role.
// SDN.Use (needed to attach a network card on Proxmox 8) does not exist on older versions, so it is added on its own.
const opsPrivs = "VM.Audit VM.PowerMgmt VM.Snapshot VM.Backup VM.Allocate VM.Clone VM.Config.CPU VM.Config.Memory VM.Config.Disk VM.Config.Network VM.Config.Options VM.Config.HWType VM.Config.CDROM VM.Console Datastore.Audit Datastore.AllocateSpace"

// OnboardScript is run once over SSH as root on one node (users, roles and tokens are cluster-wide).
// It is fixed text plus a random token id: nothing typed by the user reaches the shell.
// Two users keep the tokens simple: with privsep 0 a token has exactly the rights of its user.
// Existing tokens are never touched, so connecting the same cluster twice does not break the first registration.
func OnboardScript() (script string, err error) {
	b := make([]byte, 4)
	if _, err = rand.Read(b); err != nil {
		return "", err
	}
	id := "og-" + hex.EncodeToString(b)
	return fmt.Sprintf(`set -e
%[1]secho '@@@ro'
pveum user token add opsgate-ro@pve %[2]s --privsep 0 --output-format json
echo '@@@ops'
pveum user token add opsgate-ops@pve %[2]s --privsep 0 --output-format json
echo '@@@cert'
pvenode cert info --output-format json
`, accessSetup, id), nil
}

// accessSetup creates the two users if missing and (re)applies their roles. It is safe to run again.
var accessSetup = fmt.Sprintf(`pveum user add opsgate-ro@pve --comment 'OpsGate read-only' 2>/dev/null || true
pveum user add opsgate-ops@pve --comment 'OpsGate operations' 2>/dev/null || true
pveum role add OpsGateOps --privs '%[1]s' 2>/dev/null || pveum role modify OpsGateOps --privs '%[1]s'
pveum role modify OpsGateOps --privs SDN.Use --append 1 2>/dev/null || true
pveum aclmod / --users opsgate-ro@pve --roles PVEAuditor
pveum aclmod / --users opsgate-ops@pve --roles OpsGateOps
`, opsPrivs)

// RefreshScript only re-applies the roles, for a server connected before the role gained privileges.
// The operations token keeps working and gets the new rights: with privsep 0 a token has exactly the rights of its user.
func RefreshScript() string { return "set -e\n" + accessSetup }

// OpsTokenPrefix is how the tokens created by OnboardScript start; a token typed in by hand has other names,
// and its rights are not ours to change.
const OpsTokenPrefix = "opsgate-ops@pve!"

// Onboarded is what the script printed: the two tokens and the fingerprints of the node's certificates.
type Onboarded struct {
	MonitorToken, OpsToken string
	CertFingerprints       []string
}

// HasCert says whether the certificate Proxmox presents on its API port is one of the node's own certificates.
// Checking it over the already pinned SSH channel replaces a blind trust-on-first-use of the TLS certificate.
func (o *Onboarded) HasCert(fingerprint string) bool {
	for _, f := range o.CertFingerprints {
		if f == fingerprint {
			return true
		}
	}
	return false
}

func tokenFrom(section string) (string, error) {
	var t struct {
		ID    string `json:"full-tokenid"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(section)), &t); err != nil || t.ID == "" || t.Value == "" {
		return "", errors.New("unexpected output from pveum (unsupported Proxmox version?)")
	}
	tok := t.ID + "=" + t.Value
	return tok, ValidToken(tok)
}

// ParseOnboarding reads the script output. Secrets only ever travel through this function and the caller.
func ParseOnboarding(out string) (*Onboarded, error) {
	sections := map[string]string{}
	var cur string
	for _, line := range strings.SplitAfter(out, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "@@@"); ok {
			cur = name
			continue
		}
		sections[cur] += line
	}
	var o Onboarded
	var err error
	if o.MonitorToken, err = tokenFrom(sections["ro"]); err != nil {
		return nil, err
	}
	if o.OpsToken, err = tokenFrom(sections["ops"]); err != nil {
		return nil, err
	}
	var certs []struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(sections["cert"])), &certs); err != nil {
		return nil, errors.New("unexpected output from pvenode (unsupported Proxmox version?)")
	}
	for _, c := range certs {
		if f, err := NormalizeFingerprint(c.Fingerprint); err == nil {
			o.CertFingerprints = append(o.CertFingerprints, f)
		}
	}
	return &o, nil
}
