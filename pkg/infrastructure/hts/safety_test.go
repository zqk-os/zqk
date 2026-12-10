package hts_test

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/infrastructure/hts"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestAssembleRejectsNilBlankDuplicateIDAndCanceledCtx(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := hts.Assemble(canceled, "CELL-CANCELED", nil); err == nil {
		t.Fatal("expected Assemble to fail on canceled context")
	}

	if _, err := hts.Assemble(context.Background(), "CELL-NIL", []map[string]any{nil}); err == nil {
		t.Fatal("expected Assemble to reject nil object entry")
	}

	if _, err := hts.Assemble(context.Background(), "CELL-BLANK", []map[string]any{
		{objects.FieldKeyID: "   "},
	}); err == nil {
		t.Fatal("expected Assemble to reject blank object ID")
	}

	if _, err := hts.Assemble(context.Background(), "CELL-DUP", []map[string]any{
		{objects.FieldKeyID: "DUP-1", objects.FieldKeyTitle: "first"},
		{objects.FieldKeyID: "DUP-1", objects.FieldKeyTitle: "second"},
	}); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate ID error, got: %v", err)
	}
}

func TestVerifyDetectsManifestTamperingAndIDSwapping(t *testing.T) {
	ctx := context.Background()
	cell, err := hts.Assemble(ctx, "CELL-MANIFEST", []map[string]any{
		{objects.FieldKeyID: "OBJ-A", objects.FieldKeyTitle: "Alpha"},
		{objects.FieldKeyID: "OBJ-B", objects.FieldKeyTitle: "Beta"},
	})
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}

	// Swap objects under opposite keys while keeping multiset of hashes identical.
	cell.Objects["OBJ-A"], cell.Objects["OBJ-B"] = cell.Objects["OBJ-B"], cell.Objects["OBJ-A"]
	if err := cell.Verify(); err == nil {
		t.Fatal("expected Verify to reject swapped object IDs against Manifest")
	}

	// Restore objects, then add an extra manifest entry.
	cell.Objects["OBJ-A"], cell.Objects["OBJ-B"] = cell.Objects["OBJ-B"], cell.Objects["OBJ-A"]
	cell.Manifest["OBJ-GHOST"] = "deadbeef"
	if err := cell.Verify(); err == nil {
		t.Fatal("expected Verify to reject manifest count mismatch")
	}
}

func TestDataCellNilGuardsAndCellPackageValidation(t *testing.T) {
	var nilCell *hts.DataCell
	if err := nilCell.Verify(); err == nil {
		t.Fatal("expected error from (*DataCell)(nil).Verify()")
	}
	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair failed: %v", err)
	}
	if err := nilCell.Sign(signer); err == nil {
		t.Fatal("expected error from (*DataCell)(nil).Sign()")
	}
	emptyCell := &hts.DataCell{}
	if err := emptyCell.Sign(nil); err == nil {
		t.Fatal("expected error from Sign(nil)")
	}
	if err := emptyCell.Sign(signer); err == nil {
		t.Fatal("expected error signing cell with empty RootHash")
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := hts.CellPackage(canceled, emptyCell, "/tmp/unused"); err == nil {
		t.Fatal("expected CellPackage to honor canceled context")
	}
	if err := hts.CellPackage(context.Background(), nil, "/tmp/unused"); err == nil {
		t.Fatal("expected CellPackage to reject nil cell")
	}
	if err := hts.CellPackage(context.Background(), emptyCell, "   "); err == nil {
		t.Fatal("expected CellPackage to reject blank outputPath")
	}
}

func TestCodecNilAndNonMutatingDecompress(t *testing.T) {
	codec := hts.NewCodec(nil)
	ctx := context.Background()

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := codec.Compress(canceled, map[string]any{"id": "1"}); err == nil {
		t.Fatal("expected Compress to honor canceled context")
	}
	if _, err := codec.Decompress(canceled, map[string]any{"id": "1"}); err == nil {
		t.Fatal("expected Decompress to honor canceled context")
	}

	out, err := codec.Decompress(ctx, nil)
	if err != nil {
		t.Fatalf("Decompress(nil) failed: %v", err)
	}
	if out[objects.FieldKeySchemaVersion] != objects.DefaultSchemaVersion {
		t.Fatalf("expected default schema version on Decompress(nil), got %v", out)
	}

	orig := map[string]any{"id": "OBJ-1"}
	decompressed, err := codec.Decompress(ctx, orig)
	if err != nil {
		t.Fatalf("Decompress failed: %v", err)
	}
	if _, mutated := orig[objects.FieldKeySchemaVersion]; mutated {
		t.Fatal("Decompress mutated caller map in place")
	}
	if decompressed[objects.FieldKeySchemaVersion] != objects.DefaultSchemaVersion {
		t.Fatalf("expected schema version restored in decompressed map, got %v", decompressed)
	}

	compNil, err := codec.Compress(ctx, nil)
	if err != nil || len(compNil) != 0 {
		t.Fatalf("expected empty map from Compress(nil), got %v, %v", compNil, err)
	}
}
