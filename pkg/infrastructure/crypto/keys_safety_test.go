package crypto

import "testing"

func TestEd25519ManagerNilAndUninitializedKeyGuards(t *testing.T) {
	t.Parallel()

	var nilMgr *Ed25519Manager
	if _, err := nilMgr.Sign([]byte("hello")); err == nil {
		t.Fatal("expected error signing with nil Ed25519Manager")
	}
	if got := nilMgr.PublicKey(); got != "" {
		t.Fatalf("expected empty public key on nil manager, got %q", got)
	}

	emptyMgr := &Ed25519Manager{}
	if _, err := emptyMgr.Sign([]byte("hello")); err == nil {
		t.Fatal("expected error signing with uninitialized private key")
	}

	kp, err := GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair failed: %v", err)
	}
	if ok, err := kp.Verify([]byte("hello"), "deadbeef", kp.PublicKey()); err == nil || ok {
		t.Fatalf("expected invalid signature size error, got ok=%v err=%v", ok, err)
	}
}
