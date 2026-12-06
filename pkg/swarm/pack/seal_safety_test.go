package pack

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeMinimalValidSwarmPack(t *testing.T, dir string) {
	t.Helper()
	if err := EnsureSampleSwarm(filepath.Join(dir, "swarm.yaml")); err != nil {
		t.Fatalf("EnsureSampleSwarm: %v", err)
	}
}

func TestSealAndVerifyPack_RejectsInvalidEd25519KeyLengthsWithoutPanic(t *testing.T) {
	dir := t.TempDir()
	writeMinimalValidSwarmPack(t, dir)

	// Short/nil private key must return error instead of panicking in ed25519.Sign.
	if _, err := SealPack(dir, nil, "signer"); err == nil {
		t.Fatalf("expected error for nil ed25519 private key")
	}
	if _, err := SealPack(dir, ed25519.PrivateKey([]byte("short-key")), "signer"); err == nil {
		t.Fatalf("expected error for short ed25519 private key")
	}

	// Seal with a valid key, then verify with malformed public key length.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	if _, err := SealPack(dir, priv, "signer-1"); err != nil {
		t.Fatalf("SealPack valid key: %v", err)
	}
	if _, err := VerifyPackIntegrity(dir, ed25519.PublicKey([]byte("short-pub"))); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature for short public key, got %v", err)
	}
	if _, err := VerifyPackIntegrity(dir, pub); err != nil {
		t.Fatalf("VerifyPackIntegrity with valid key failed: %v", err)
	}
}

func TestComputePackDigest_BlocksEscapingSymlink(t *testing.T) {
	packDir := t.TempDir()
	outsideDir := t.TempDir()
	writeMinimalValidSwarmPack(t, packDir)

	outsideSecret := filepath.Join(outsideDir, "secret.txt")
	if err := fileutil.WriteFile(outsideSecret, []byte("top-secret"), paths.FilePerm600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	if err := fileutil.Symlink(outsideSecret, filepath.Join(packDir, "escape.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if _, err := ComputePackDigest(packDir); err == nil {
		t.Fatalf("expected error when pack contains symlink escaping packDir")
	}
}
