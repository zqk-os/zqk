package policy

import (
	"math"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
)

func TestTrustDomainEnvelope_NilGuards(t *testing.T) {
	var nilTDE *TrustDomainEnvelope
	if _, err := nilTDE.Hash(); err == nil {
		t.Fatalf("expected error on nil TDE Hash")
	}
	if err := nilTDE.Sign(nil); err == nil {
		t.Fatalf("expected error on nil TDE Sign")
	}
	if err := nilTDE.Verify(); err == nil {
		t.Fatalf("expected error on nil TDE Verify")
	}

	tde := &TrustDomainEnvelope{ID: "tde-1"}
	if err := tde.Sign(nil); err == nil {
		t.Fatalf("expected error on nil signer")
	}

	origVerifier := crypto.GlobalVerifier
	crypto.GlobalVerifier = nil
	t.Cleanup(func() { crypto.GlobalVerifier = origVerifier })
	signed := &TrustDomainEnvelope{ID: "tde-2", Signature: "sig", PublicKey: "pk"}
	if err := signed.Verify(); err == nil {
		t.Fatalf("expected error when GlobalVerifier is nil")
	}
}

func TestTrustDomainEnvelope_RejectsOutOfRangeConfidenceAndWhitespace(t *testing.T) {
	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair: %v", err)
	}

	// Confidence > 1.0 must be rejected.
	highConf := &TrustDomainEnvelope{
		ID:                "tde-high",
		Scope:             "exec",
		AllowedNamespaces: []string{"ns"},
		MCPPermissions:    []string{"read"},
		Neurological: &NeurologicalGovernance{
			Confidence:     1.5,
			DecisionBranch: "main",
		},
	}
	if err := highConf.Sign(signer); err != nil {
		t.Fatalf("Sign highConf: %v", err)
	}
	if err := highConf.Verify(); err == nil {
		t.Fatalf("expected error for confidence > 1.0")
	}

	// NaN / +Inf cannot be marshaled to JSON (Hash fails closed), and even if Verify
	// encounters them, it must reject.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		badTDE := &TrustDomainEnvelope{
			ID:                "tde-bad-float",
			Scope:             "exec",
			AllowedNamespaces: []string{"ns"},
			MCPPermissions:    []string{"read"},
			Signature:         "sig",
			PublicKey:         "pk",
			Neurological: &NeurologicalGovernance{
				Confidence:     bad,
				DecisionBranch: "main",
			},
		}
		if err := badTDE.Verify(); err == nil {
			t.Fatalf("expected Verify to reject confidence=%v", bad)
		}
	}

	// Whitespace-only Scope and DecisionBranch must fail closed.
	wsScope := &TrustDomainEnvelope{
		ID:                "tde-ws-scope",
		Scope:             "   ",
		AllowedNamespaces: []string{"ns"},
		MCPPermissions:    []string{"read"},
		Neurological: &NeurologicalGovernance{
			Confidence:     0.9,
			DecisionBranch: "main",
		},
	}
	if err := wsScope.Sign(signer); err != nil {
		t.Fatalf("Sign wsScope: %v", err)
	}
	if err := wsScope.Verify(); err == nil {
		t.Fatalf("expected error for whitespace-only Scope")
	}

	wsBranch := &TrustDomainEnvelope{
		ID:                "tde-ws-branch",
		Scope:             "exec",
		AllowedNamespaces: []string{"ns"},
		MCPPermissions:    []string{"read"},
		Neurological: &NeurologicalGovernance{
			Confidence:     0.9,
			DecisionBranch: " \t ",
		},
	}
	if err := wsBranch.Sign(signer); err != nil {
		t.Fatalf("Sign wsBranch: %v", err)
	}
	if err := wsBranch.Verify(); err == nil {
		t.Fatalf("expected error for whitespace-only DecisionBranch")
	}
}
