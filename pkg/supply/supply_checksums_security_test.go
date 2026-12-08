package supply

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

func TestVerifier_VerifyChecksums_SecurityBoundaries(t *testing.T) {
	t.Parallel()

	v := NewVerifier()
	payload := []byte("release-binary-bytes")
	sum := sha256.Sum256(payload)
	validHex := hex.EncodeToString(sum[:])

	// Nil readFile callback must fail closed instead of panicking.
	if err := v.VerifyChecksums([]byte(validHex+"  zqk.tar.gz\n"), nil); err == nil {
		t.Fatal("expected error for nil readFile callback, got nil")
	}

	// Binary-mode '*' prefix in sha256sum output is normalized cleanly.
	reader := func(name string) ([]byte, error) {
		if name == "zqk.tar.gz" {
			return payload, nil
		}
		return nil, fmt.Errorf("unexpected file %q", name)
	}
	if err := v.VerifyChecksums([]byte(validHex+" *zqk.tar.gz\n"), reader); err != nil {
		t.Fatalf("expected binary-mode checksum line to pass, got %v", err)
	}

	// Short or non-hex digests must be rejected before reading files.
	if err := v.VerifyChecksums([]byte("deadbeef  zqk.tar.gz\n"), reader); err == nil {
		t.Fatal("expected error for short digest, got nil")
	}
	if err := v.VerifyChecksums([]byte(strings.Repeat("z", 64)+"  zqk.tar.gz\n"), reader); err == nil {
		t.Fatal("expected error for non-hex 64-char digest, got nil")
	}
}

func TestVerifier_VerifyOpenVEXBytes_RejectsSpoofedContextPrefix(t *testing.T) {
	t.Parallel()

	v := NewVerifier()
	spoofed := `{
		"@context": "https://openvex.dev/ns.evil.example/v0.2.0",
		"@id": "https://example.com/vex/1",
		"author": "zqk",
		"statements": [{"vulnerability": {"name": "CVE-2026-0001"}, "status": "not_affected"}]
	}`
	if err := v.VerifyOpenVEXBytes([]byte(spoofed)); err == nil {
		t.Fatal("expected spoofed @context prefix to be rejected, got nil")
	}
}
