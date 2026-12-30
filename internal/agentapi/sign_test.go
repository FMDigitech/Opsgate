package agentapi

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

func TestSign(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	line := func(k ed25519.PublicKey) string { return "# key\n" + base64.StdEncoding.EncodeToString(k) + "\n" }
	program := []byte("program")
	sig := Sign(key, "4", "amd64", program)
	for name, c := range map[string]struct {
		keys, version, arch, program, sig string
		ok                                bool
	}{
		"good":            {line(pub), "4", "amd64", "program", sig + "\n", true},
		"second key":      {line(other) + line(pub), "4", "amd64", "program", sig, true},
		"other key":       {line(other), "4", "amd64", "program", sig, false},
		"no key":          {"# none\n", "4", "amd64", "program", sig, false},
		"changed program": {line(pub), "4", "amd64", "Program", sig, false},
		"other version":   {line(pub), "5", "amd64", "program", sig, false},
		"other machine":   {line(pub), "4", "arm64", "program", sig, false},
		"not signed":      {line(pub), "4", "amd64", "program", "", false},
		"junk":            {line(pub), "4", "amd64", "program", "%%", false},
	} {
		if err := Verify(c.keys, c.version, c.arch, []byte(c.program), c.sig); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !Newer("10", "9") || Newer("3", "3") || Newer("2", "3") || Newer("", "3") || Newer("x", "") {
		t.Error("Newer")
	}
}
