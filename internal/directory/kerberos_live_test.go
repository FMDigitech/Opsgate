package directory_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/FMDigitech/opsgate/internal/directory"
)

// Against a real Samba domain controller without a certificate; testdata/samba-ad/README.md says how to run it.
func TestKerberosLive(t *testing.T) {
	host := os.Getenv("OPSGATE_TEST_AD")
	if host == "" {
		t.Skip("OPSGATE_TEST_AD not set")
	}
	d, err := directory.Detect(host)
	if err != nil || d.URL != "krb5://dc.corp.test:389" || d.Kind != "ad" || d.Domain != "corp.test" || d.Fingerprint != "" {
		t.Fatalf("detect: %+v %v", d, err)
	}
	r := directory.Realm{Name: "corp", URL: d.URL, BaseDN: d.BaseDNs[0], BindDN: "svc-opsgate@corp.test", BindSecret: "Svc-Passw0rd1", UserFilter: directory.FilterAD, Nested: true}
	if err := r.Check(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"svc-opsgate", `CORP\svc-opsgate`} {
		x := r
		x.BindDN = name
		if err := x.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := r
	bad.BindSecret = "nope"
	if err := bad.Check(); err == nil || errors.Is(err, directory.ErrBadPassword) {
		t.Errorf("wrong service password: %v", err)
	}
	if g, err := r.Groups(""); err != nil || len(g) < 30 { // an answer long enough to need several frames
		t.Errorf("groups: %d %v", len(g), err)
	}
	for _, login := range []string{"anna", "ANNA", "anna@corp.test"} {
		id, err := r.Authenticate(login, "Anna-Passw0rd1")
		if err != nil {
			t.Fatalf("%s: %v", login, err)
		}
		if id.Login != "anna@corp.test" || !strings.Contains(strings.Join(id.Groups, ";"), "cn=opsgate admins,") {
			t.Errorf("%s: %+v", login, id)
		}
	}
	for login, pass := range map[string]string{"anna": "wrong", "bob": "Anna-Passw0rd1", "off": "Off-Passw0rd1", "anna@corp.test": ""} {
		if _, err := r.Authenticate(login, pass); !errors.Is(err, directory.ErrBadPassword) {
			t.Errorf("%s with %q: %v", login, pass, err)
		}
	}
	if _, err := r.Authenticate("zed", "x"); !errors.Is(err, directory.ErrUserNotFound) {
		t.Errorf("unknown: %v", err)
	}
}
