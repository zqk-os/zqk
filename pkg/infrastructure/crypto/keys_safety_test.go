package crypto

import (
	"testing"
)

func TestEd25519Manager_KeyAndSigLengthAndNilGuards(t *testing.T) {
	var nilMgr *Ed25519Manager
	if _, err := nilMgr.Sign([]byte("hello")); err == nil {
		t.Fatal("expected error from nil Ed25519Manager.Sign")
	}
	if nilMgr.PublicKey() != "" {
		t.Fatal("expected empty PublicKey from nil Ed25519Manager")
	}

	// Zero-value Ed25519Manager (e.g. GlobalVerifier) must return error instead of panicking on Sign.
	emptyMgr := &Ed25519Manager{}
	if _, err := emptyMgr.Sign([]byte("hello")); err == nil {
		t.Fatal("expected error from zero-value Ed25519Manager.Sign")
	}

	kp, err := GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair failed: %v", err)
	}
	// Short signature must return (false, nil) cleanly.
	ok, err := kp.Verify([]byte("hello"), "abcd", kp.PublicKey())
	if err != nil || ok {
		t.Fatalf("expected (false, nil) for short signature, got (%v, %v)", ok, err)
	}
}
