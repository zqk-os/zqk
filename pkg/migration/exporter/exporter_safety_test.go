package exporter

import (
	"context"
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGraphExporter_ExportAll_BlocksTraversalAndNilReceiver(t *testing.T) {
	var nilExp *GraphExporter
	if err := nilExp.ExportAll(context.Background(), ExportOptions{OutputDir: t.TempDir()}); err == nil {
		t.Fatal("expected error for nil GraphExporter")
	}

	exp := NewGraphExporter(nil)
	if err := exp.ExportAll(context.Background(), ExportOptions{OutputDir: "   "}); err == nil {
		t.Fatal("expected error for whitespace-only OutputDir")
	}

	base := t.TempDir()
	outDir := filepath.Join(base, "export")
	badTypes := []string{"../escape", "a/b", "a\\b", "..", ".", "bad\x00type"}
	for _, bad := range badTypes {
		if err := exp.ExportAll(context.Background(), ExportOptions{
			OutputDir:   outDir,
			ObjectTypes: []string{bad},
		}); err == nil {
			t.Errorf("expected error for unsafe object type %q", bad)
		}
	}
	if _, err := fileutil.Stat(filepath.Join(base, "escape")); err == nil {
		t.Fatal("traversal directory should not have been created outside OutputDir")
	}

	if err := exp.ExportAll(context.Background(), ExportOptions{
		OutputDir:   outDir,
		ObjectTypes: []string{"requirements", "backlog_items"},
	}); err != nil {
		t.Fatalf("expected valid ExportAll to succeed, got %v", err)
	}
}
