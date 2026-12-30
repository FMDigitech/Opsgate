package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestMasterKeyCreatedOnceAndReused(t *testing.T) {
	t.Setenv("OPSGATE_SECRET_KEY", "")
	dir := t.TempDir()
	k1, err := loadMasterKey(dir)
	if err != nil || len(k1) != 32 {
		t.Fatalf("create: %v len=%d", err, len(k1))
	}
	k2, err := loadMasterKey(dir)
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatalf("reload differs: %v", err)
	}
	info, _ := os.Stat(filepath.Join(dir, "secret.key"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("secret.key perms = %v", info.Mode().Perm())
	}
}

func TestMasterKeyRejectsCorruptAndShortEnv(t *testing.T) {
	t.Setenv("OPSGATE_SECRET_KEY", "c2hvcnQ=") // "short"
	if _, err := loadMasterKey(t.TempDir()); err == nil {
		t.Fatal("short env key accepted")
	}
	t.Setenv("OPSGATE_SECRET_KEY", "")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "secret.key"), []byte("not-base64!!"), 0o600)
	if _, err := loadMasterKey(dir); err == nil {
		t.Fatal("corrupt key file accepted")
	}
}
