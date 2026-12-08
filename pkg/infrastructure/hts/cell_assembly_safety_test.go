package hts_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure/hts"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestDataCell_AssembleDuplicateIDsStillVerifies(t *testing.T) {
	t.Parallel()

	items := []map[string]any{
		{objects.FieldKeyID: "OBJ-DUP", objects.FieldKeyTitle: "first"},
		{objects.FieldKeyID: "OBJ-DUP", objects.FieldKeyTitle: "second"},
	}
	cell, err := hts.Assemble(context.Background(), "CELL-DUP", items)
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}
	if err := cell.Verify(); err != nil {
		t.Fatalf("Verify failed on cell assembled with duplicate IDs: %v", err)
	}
	if got := cell.Metadata[objects.FieldKeyObjectCount]; got != 1 {
		t.Fatalf("expected deduplicated object_count 1, got %v", got)
	}
}

func TestDataCell_NilGuardsAndBlankID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if _, err := hts.Assemble(ctx, "CELL-BLANK", []map[string]any{{objects.FieldKeyID: "   "}}); err == nil {
		t.Fatal("expected error for blank object ID")
	}

	var nilCell *hts.DataCell
	if err := nilCell.Verify(); err == nil {
		t.Fatal("expected error on nil DataCell.Verify")
	}
	if err := nilCell.Sign(nil); err == nil {
		t.Fatal("expected error on nil DataCell.Sign")
	}
	if err := hts.CellPackage(ctx, nil, filepath.Join(t.TempDir(), "cell.skill")); err == nil {
		t.Fatal("expected error on nil CellPackage")
	}

	cell, err := hts.Assemble(ctx, "CELL-OK", []map[string]any{{objects.FieldKeyID: "OBJ-1"}})
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}
	if err := cell.Sign(nil); err == nil {
		t.Fatal("expected error on nil signer")
	}
}
