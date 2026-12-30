package pve

import "testing"

func TestParseUPIDNodeAndSnapshotValidation(t *testing.T) {
	node, err := ParseUPIDNode("UPID:pve-01:00001234:00ABCDEF:675F0001:qmstart:101:opsgate-ops@pve!tok:")
	if err != nil || node != "pve-01" {
		t.Fatalf("expected pve-01, got node=%q err=%v", node, err)
	}
	for _, bad := range []string{
		"",
		"not-a-upid",
		"UPID:../etc:00001234:00ABCDEF:675F0001:qmstart:101:root@pam:",
		"UPID:pve1:00001234:00ABCDEF:675F0001:qmstart:101:root@pam", // missing trailing colon
	} {
		if _, err := ParseUPIDNode(bad); err == nil {
			t.Errorf("expected error for bad UPID %q", bad)
		}
	}

	// Snapshot actions validation
	r := Request{Action: "rollback_snapshot", SnapName: "before-upgrade"}
	if err := r.Validate(); err != nil {
		t.Fatalf("valid rollback_snapshot failed: %v", err)
	}
	for _, badSnap := range []string{"", "current", "1starts-with-digit", "bad;name", "../x"} {
		r = Request{Action: "delete_snapshot", SnapName: badSnap}
		if err := r.Validate(); err == nil {
			t.Errorf("expected invalid snap_name %q to fail", badSnap)
		}
	}
}
