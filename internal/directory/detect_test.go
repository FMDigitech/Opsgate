package directory_test

import (
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/directory"
	"github.com/FMDigitech/opsgate/internal/directory/ldaptest"
)

func TestDetect(t *testing.T) {
	s := ldaptest.New(t, "DC=corp,DC=test", nil, nil)
	for _, in := range []string{s.URL, " " + strings.TrimPrefix(s.URL, "ldaps://") + " "} {
		d, err := directory.Detect(in)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if d.Kind != "ad" || d.URL != s.URL || d.Fingerprint != s.Fingerprint || d.Domain != "corp.test" || len(d.BaseDNs) != 1 || d.BaseDNs[0] != s.BaseDN {
			t.Errorf("%q: %+v", in, d)
		}
	}
	for _, in := range []string{"", "http://127.0.0.1", "127.0.0.1:1"} {
		if d, err := directory.Detect(in); err == nil {
			t.Errorf("%q accepted: %+v", in, d)
		}
	}
}

func TestQualifyLogin(t *testing.T) {
	const base = "OU=Staff,DC=Corp,DC=test"
	for in, want := range map[string]string{"svc": "svc@corp.test", "svc@other.test": "svc@other.test", `CORP\svc`: `CORP\svc`, "CN=svc,DC=corp": "CN=svc,DC=corp", "": ""} {
		if got := directory.QualifyLogin(in, base); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := directory.QualifyLogin("svc", "O=acme"); got != "svc" {
		t.Errorf("no domain: %q", got)
	}
}
