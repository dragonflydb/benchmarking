package remote

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestGenerateKeyPair_PrivateKeyIsMode0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission semantics don't apply to Windows")
	}
	dir := filepath.Join(t.TempDir(), "ssh")

	kp, err := GenerateKeyPair(dir)
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	privInfo, err := os.Stat(kp.PrivateKeyPath)
	if err != nil {
		t.Fatalf("stat private key: %v", err)
	}
	if mode := privInfo.Mode().Perm(); mode != 0o600 {
		t.Fatalf("private key perm = %o, want 0600 (world/group-readable key is a security leak)", mode)
	}

	pubInfo, err := os.Stat(kp.PublicKeyPath)
	if err != nil {
		t.Fatalf("stat public key: %v", err)
	}
	if mode := pubInfo.Mode().Perm(); mode != 0o644 {
		t.Fatalf("public key perm = %o, want 0644", mode)
	}

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat ssh dir: %v", err)
	}
	if mode := dirInfo.Mode().Perm(); mode&0o077 != 0 {
		t.Fatalf("ssh dir perm = %o, other/group bits set (want at most 0700)", mode)
	}
}

func TestGenerateKeyPair_RelaxedUmask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix umask semantics don't apply to Windows")
	}
	old := setUmask(0o002)
	defer setUmask(old)

	dir := t.TempDir()
	kp, err := GenerateKeyPair(dir)
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	info, err := os.Stat(kp.PrivateKeyPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("private key perm under umask 0o002 = %o, want 0600", mode)
	}
}

func TestGenerateKeyPair_PreexistingLooseFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission semantics don't apply to Windows")
	}
	dir := t.TempDir()
	stale := filepath.Join(dir, "id_rsa")
	if err := os.WriteFile(stale, []byte("stale"), 0o644); err != nil {
		t.Fatalf("seed stale file: %v", err)
	}

	kp, err := GenerateKeyPair(dir)
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	info, err := os.Stat(kp.PrivateKeyPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("after overwriting stale 0o644 file, perm = %o, want 0600", mode)
	}
}
