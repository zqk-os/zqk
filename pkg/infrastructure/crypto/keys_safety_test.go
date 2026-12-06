package crypto

import (
	"crypto/ed25519"
	"testing"
)

func TestEd25519Manager_SignAndPublicKey_GuardsNilAndInvalidPrivateKey(t *testing.T) {
	t.Parallel()

	var nilMgr *Ed25519Manager
	if _, err := nilMgr.Sign([]byte("payload")); err == nil {
		t.Fatal("expected error when signing with nil manager")
	}
	if got := nilMgr.PublicKey(); got != "" {
		t.Fatalf("expected empty public key for nil manager, got %q", got)
	}

	// Zero-value manager (same shape as GlobalVerifier) must return an error instead of panicking.
	zeroMgr := &Ed25519Manager{}
	if _, err := zeroMgr.Sign([]byte("payload")); err == nil {
		t.Fatal("expected error when signing with zero-value manager")
	}

	// Truncated private key must return an error instead of panicking in ed25519.Sign.
	shortMgr := &Ed25519Manager{privateKey: make(ed25519.PrivateKey, 16)}
	if _, err := shortMgr.Sign([]byte("payload")); err == nil {
		t.Fatal("expected error when signing with truncated private key")
	}
}

func TestEd25519Manager_Verify_ShortSignatureReturnsFalse(t *testing.T) {
	t.Parallel()

	mgr, err := GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}

	valid, err := mgr.Verify([]byte("payload"), "deadbeef", mgr.PublicKey())
	if err != nil {
		t.Fatalf("unexpected error for short hex signature: %v", err)
	}
	if valid {
		t.Fatal("expected false for short signature")
	}
}
