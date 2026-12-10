package evolution_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/evolution"
	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
)

type toggleFailSpine struct {
	infrastructure.SpinalSpine
	failNext  bool
	published int
}

func (s *toggleFailSpine) Publish(_ context.Context, _ infrastructure.Event) error {
	if s.failNext {
		s.failNext = false
		return errors.New("transient spine failure")
	}
	s.published++
	return nil
}

type shortSigSigner struct{}

func (s *shortSigSigner) Sign(_ []byte) (string, error) { return "abc", nil }
func (s *shortSigSigner) PublicKey() string             { return "pk" }

func TestFissionController_RecoverFromPublishErrorAndShortSignature(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	spine := &toggleFailSpine{failNext: true}
	ctrl := evolution.NewFissionController(nil, spine, &shortSigSigner{})

	// Nil store in Monitor returns error instead of panicking.
	if err := ctrl.Monitor(ctx); err == nil {
		t.Fatal("expected error from Monitor when store is nil")
	}

	// First Trigger fails publish and exercises <8-byte signature without panicking.
	if err := ctrl.Trigger(ctx); err == nil {
		t.Fatal("expected transient spine publish error")
	}

	// Second Trigger must succeed (isDividing must not remain permanently wedged).
	if err := ctrl.Trigger(ctx); err != nil {
		t.Fatalf("second Trigger failed (isDividing wedged?): %v", err)
	}
	if spine.published != 1 {
		t.Fatalf("expected 1 published event after recovery, got %d", spine.published)
	}

	// Nil spine in Trigger returns error instead of panicking.
	nilSpineCtrl := evolution.NewFissionController(nil, nil, nil)
	if err := nilSpineCtrl.Trigger(ctx); err == nil {
		t.Fatal("expected error from Trigger when spine is nil")
	}
}

func TestSkillBundle_NilGuardsAndConstantTimeHash(t *testing.T) {
	t.Parallel()

	if _, err := evolution.BundleSkill([]byte("skill"), nil); err == nil {
		t.Fatal("expected error when signer is nil")
	}

	var nilBundle *evolution.SkillBundle
	if err := nilBundle.Verify(); err == nil {
		t.Fatal("expected error when verifying nil SkillBundle")
	}

	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}
	bundle, err := evolution.BundleSkill([]byte(`{"id":"skill-safe"}`), signer)
	if err != nil {
		t.Fatalf("BundleSkill: %v", err)
	}

	// Uppercase hash still verifies via case-normalized constant-time comparison.
	bundle.Hash = strings.ToUpper(bundle.Hash)
	if err := bundle.Verify(); err != nil {
		t.Fatalf("expected uppercase hash to verify, got: %v", err)
	}

	bundle.Hash = strings.Repeat("0", 64)
	if err := bundle.Verify(); err == nil {
		t.Fatal("expected hash mismatch error")
	}
}

func TestFitnessAssessor_NilStoreDoesNotPanic(t *testing.T) {
	t.Parallel()

	assessor := evolution.NewFitnessAssessor(nil)
	score, err := assessor.Compare(context.Background(), "comp-1", []infrastructure.Event{{Kind: "e"}}, nil)
	if err != nil {
		t.Fatalf("Compare with nil store failed: %v", err)
	}
	if score <= 0.5 {
		t.Fatalf("expected differentiation bonus score > 0.5, got %v", score)
	}
}
