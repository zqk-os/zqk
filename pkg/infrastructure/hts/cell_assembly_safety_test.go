package hts

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDataCellSafetyGuardsAndAtomicPackage(t *testing.T) {
	var nilCell *DataCell
	if err := nilCell.Sign(nil); err == nil {
		t.Fatalf("expected error on nil DataCell.Sign")
	}
	if err := nilCell.Verify(); err == nil {
		t.Fatalf("expected error on nil DataCell.Verify")
	}
	if err := CellPackage(context.Background(), nil, filepath.Join(t.TempDir(), "out.skill")); err == nil {
		t.Fatalf("expected error on nil DataCell CellPackage")
	}
	if err := CellPackage(context.Background(), &DataCell{}, "   "); err == nil {
		t.Fatalf("expected error on blank outputPath")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Assemble(canceledCtx, "c1", nil); err == nil {
		t.Fatalf("expected error on canceled context Assemble")
	}
	if _, err := Assemble(context.Background(), "c1", []map[string]any{{objects.FieldKeyID: "   "}}); err == nil {
		t.Fatalf("expected error on blank object ID")
	}

	cell, err := Assemble(context.Background(), "c1", []map[string]any{{objects.FieldKeyID: "OBJ-1", "k": "v"}})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if err := cell.Sign(nil); err == nil {
		t.Fatalf("expected error on nil signer")
	}
	if err := cell.Verify(); err != nil {
		t.Fatalf("Verify valid cell: %v", err)
	}

	outPath := filepath.Join(t.TempDir(), "cell.skill")
	if err := CellPackage(context.Background(), cell, outPath); err != nil {
		t.Fatalf("CellPackage: %v", err)
	}
	if _, err := fileutil.Stat(outPath); err != nil {
		t.Fatalf("packaged cell missing: %v", err)
	}
}
