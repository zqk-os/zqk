package hts_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure/hts"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestDataCell_AssembleRejectsDuplicateIDs(t *testing.T) {
	t.Parallel()

	items := []map[string]any{
		{objects.FieldKeyID: "OBJ-DUP", objects.FieldKeyTitle: "first"},
		{objects.FieldKeyID: "OBJ-DUP", objects.FieldKeyTitle: "second"},
	}
	_, err := hts.Assemble(context.Background(), "CELL-DUP", items)
	if err == nil || !strings.Contains(err.Error(), `duplicate object ID "OBJ-DUP"`) {
		t.Fatalf("expected duplicate object ID error, got %v", err)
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
