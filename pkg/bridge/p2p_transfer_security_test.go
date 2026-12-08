package bridge

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/infrastructure/hts"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/policy"
)

func TestP2PTransfer_DefensiveGuardsNoPanic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	spine := &extraSpine{}

	// Nil spine
	pNilSpine := NewP2PTransferProtocol(nil, nil)
	if err := pNilSpine.Transfer(ctx, "src", "dst", &hts.DataCell{}); err == nil {
		t.Fatalf("expected error for nil spine")
	}

	// Nil cell
	p := NewP2PTransferProtocol(spine, nil)
	if err := p.Transfer(ctx, "src", "dst", nil); err == nil {
		t.Fatalf("expected error for nil cell")
	}

	// Missing or non-string cell_id metadata must return error instead of panicking
	if err := p.Transfer(ctx, "src", "dst", &hts.DataCell{Metadata: map[string]any{}}); err == nil {
		t.Fatalf("expected error for missing cell_id")
	}
	if err := p.Transfer(ctx, "src", "dst", &hts.DataCell{Metadata: map[string]any{"cell_id": 42}}); err == nil {
		t.Fatalf("expected error for non-string cell_id")
	}
}

func TestP2PHandleTransfer_RejectsEmptyRootHashAndMismatchedScope(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	cell, err := hts.Assemble(ctx, "CELL-SEC-1", []map[string]any{
		{objects.FieldKeyID: "OBJ-1", objects.FieldKeyKind: "note", "body": "ok"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cell.Sign(signer); err != nil {
		t.Fatal(err)
	}

	p := NewP2PTransferProtocol(&extraSpine{}, signer)

	// Disallowed TDE scope
	badScopeTDE := &policy.TrustDomainEnvelope{
		ID:                "TDE-BAD-SCOPE",
		Scope:             "read_only",
		AllowedNamespaces: []string{"*"},
		MaxRuntimeSeconds: 30,
		MCPPermissions:    []string{"cell:transfer"},
		Neurological: &policy.NeurologicalGovernance{
			Confidence:     0.99,
			DecisionBranch: "core_mesh_transfer",
		},
		Payload: map[string]any{"root_hash": cell.RootHash},
	}
	if err := badScopeTDE.Sign(signer); err != nil {
		t.Fatal(err)
	}
	err = p.HandleTransfer(ctx, infrastructure.Event{
		ObjectID: "CELL-SEC-1",
		Payload: map[string]any{
			"tde_envelope": badScopeTDE,
			"cell":         cell,
		},
	})
	if err == nil || !strings.Contains(err.Error(), "does not permit cell transfer") {
		t.Fatalf("expected scope rejection, got %v", err)
	}

	// Empty authorized root_hash in TDE payload must fail closed
	emptyHashTDE := &policy.TrustDomainEnvelope{
		ID:                "TDE-EMPTY-HASH",
		Scope:             "cell_transfer",
		AllowedNamespaces: []string{"*"},
		MaxRuntimeSeconds: 30,
		MCPPermissions:    []string{"cell:transfer"},
		Neurological: &policy.NeurologicalGovernance{
			Confidence:     0.99,
			DecisionBranch: "core_mesh_transfer",
		},
		Payload: map[string]any{"root_hash": ""},
	}
	if err := emptyHashTDE.Sign(signer); err != nil {
		t.Fatal(err)
	}
	err = p.HandleTransfer(ctx, infrastructure.Event{
		ObjectID: "CELL-SEC-1",
		Payload: map[string]any{
			"tde_envelope": emptyHashTDE,
			"cell":         cell,
		},
	})
	if err == nil || !strings.Contains(err.Error(), "root hash") {
		t.Fatalf("expected root hash rejection, got %v", err)
	}
}
