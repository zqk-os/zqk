package integrity

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

func TestSealProof_NilAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	var nilProof *SealProof
	if err := nilProof.Verify([]byte("payload")); !errors.Is(err, ErrContentMismatch) {
		t.Fatalf("expected ErrContentMismatch for nil SealProof, got %v", err)
	}

	content := []byte("immutable-skill-payload")
	sum := sha256.Sum256(content)
	callerSlice := append([]byte(nil), sum[:]...)
	sp := NewSealProof("skill-1", callerSlice)

	// Mutate caller slice after construction; proof must remain intact.
	callerSlice[0] ^= 0xFF

	if err := sp.Verify(content); err != nil {
		t.Fatalf("expected Verify to pass after caller mutated input slice, got %v", err)
	}
	if !sp.Verified {
		t.Fatal("expected Verified=true after matching content")
	}

	if err := sp.Verify([]byte("tampered")); !errors.Is(err, ErrContentMismatch) {
		t.Fatalf("expected ErrContentMismatch for tampered content, got %v", err)
	}
	if sp.Verified {
		t.Fatal("expected Verified=false after mismatch")
	}
}

func TestIntegrityCheck_NilReceiverGuards(t *testing.T) {
	t.Parallel()

	var ic *IntegrityCheck
	if err := ic.CheckSeal("abc"); !errors.Is(err, ErrSealMismatch) {
		t.Fatalf("expected ErrSealMismatch for nil IntegrityCheck, got %v", err)
	}
	if err := ic.CheckCount(); err != nil {
		t.Fatalf("expected nil from nil IntegrityCheck.CheckCount, got %v", err)
	}
}

func TestVerifySkillHash_ConstantTimeBothForms(t *testing.T) {
	t.Parallel()

	s := Skill{ID: refSkillID, Name: testRefSkillName, Kind: "skill", Status: "implemented"}
	raw := s.SHA256()
	hexDigest := []byte(hex.EncodeToString(raw))

	if err := VerifySkillHash(refSkillID, raw); err != nil {
		t.Fatalf("expected raw digest match, got %v", err)
	}
	if err := VerifySkillHash(refSkillID, hexDigest); err != nil {
		t.Fatalf("expected hex digest match, got %v", err)
	}

	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)-1] ^= 0x01
	if err := VerifySkillHash(refSkillID, tampered); err == nil {
		t.Fatal("expected error for tampered raw digest")
	}
}
