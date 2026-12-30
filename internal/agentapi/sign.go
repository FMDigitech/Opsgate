package agentapi

import (
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// ReleaseKeys are the public keys that may sign the agent, one per line. They are part of the agent: whoever takes
// over an OpsGate server still cannot put another program on the hosts. To change key, add the new one in a release
// signed with the old one.
//
//go:embed release.pub
var ReleaseKeys string

// The version and the architecture are signed too: an old program, or that of another machine, is not accepted.
func signedText(version, arch string, program []byte) []byte {
	return fmt.Appendf(nil, "opsgate-agent\n%s\n%s\n%x\n", version, arch, sha256.Sum256(program))
}

func Sign(key ed25519.PrivateKey, version, arch string, program []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, signedText(version, arch, program)))
}

// Verify accepts a program signed with one of the keys (the text of a release.pub file).
func Verify(keys, version, arch string, program []byte, signature string) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(sig) == 0 {
		return errors.New("the program is not signed")
	}
	known := false
	for _, line := range strings.Split(keys, "\n") {
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
		if err != nil || len(key) != ed25519.PublicKeySize { // comments and blank lines
			continue
		}
		known = true
		if ed25519.Verify(key, signedText(version, arch, program), sig) {
			return nil
		}
	}
	if !known {
		return errors.New("this agent was built without a release key")
	}
	return errors.New("the signature is not valid")
}
