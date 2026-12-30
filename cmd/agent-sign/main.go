// Command agent-sign makes the release key and signs the agent programs with it. See docs/monitoring.md.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/FMDigitech/opsgate/internal/agentapi"
)

const publicKeys = "internal/agentapi/release.pub"

func main() {
	log.SetFlags(0)
	log.SetPrefix("agent-sign: ")
	var err error
	switch {
	case len(os.Args) == 3 && os.Args[1] == "keygen":
		err = keygen(os.Args[2])
	case len(os.Args) == 4 && os.Args[1] == "sign":
		err = sign(os.Args[2], os.Args[3])
	default:
		log.Fatal("usage: agent-sign keygen <private-key-file> | agent-sign sign <private-key-file> <folder>")
	}
	if err != nil {
		log.Fatal(err)
	}
}

// keygen writes the private key to a new file and adds the public one to the source.
func keygen(path string) error {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	keys, err := os.OpenFile(publicKeys, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("run this from the root of the repository: %w", err)
	}
	defer keys.Close()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // never over an existing key
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(key.Seed())); err == nil {
		err = f.Close()
	}
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(keys, base64.StdEncoding.EncodeToString(pub)); err != nil {
		return err
	}
	fmt.Printf("Private key in %s: keep it out of the repository and store its content as the secret AGENT_SIGNING_KEY.\nPublic key added to %s: commit it.\n", path, publicKeys)
	return nil
}

// sign writes a .sig next to each program. Without a key it does nothing: such a build offers no updates.
func sign(keyFile, dir string) error {
	b, err := os.ReadFile(keyFile)
	text := strings.TrimSpace(string(b))
	if os.IsNotExist(err) || (err == nil && text == "") {
		log.Print("no signing key: the agents of this build cannot be offered as updates")
		return nil
	}
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(seed) != ed25519.SeedSize {
		return fmt.Errorf("%s is not a key made by agent-sign keygen", keyFile)
	}
	const prefix = "opsgate-agent-linux-"
	programs, _ := filepath.Glob(filepath.Join(dir, prefix+"*64"))
	if len(programs) == 0 {
		return fmt.Errorf("no agent programs in %s", dir)
	}
	for _, path := range programs {
		program, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		arch := strings.TrimPrefix(filepath.Base(path), prefix)
		sig := agentapi.Sign(ed25519.NewKeyFromSeed(seed), agentapi.Version, arch, program)
		if err := agentapi.Verify(agentapi.ReleaseKeys, agentapi.Version, arch, program, sig); err != nil {
			return fmt.Errorf("the key does not match %s: %w", publicKeys, err)
		}
		if err := os.WriteFile(path+".sig", []byte(sig+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}
