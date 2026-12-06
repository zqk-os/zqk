package exporter

import (
	"context"
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGraphExporter_PathTraversalAndNilGuards(t *testing.T) {
	var nilExp *GraphExporter
	if err := nilExp.ExportAll(context.Background(), ExportOptions{OutputDir: t.TempDir()}); err == nil {
		t.Fatal("expected error for nil GraphExporter")
	}

	exp := NewGraphExporter(nil)
	if err := exp.ExportAll(context.Background(), ExportOptions{OutputDir: "   "}); err == nil {
		t.Fatal("expected error for blank OutputDir")
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := exp.ExportAll(cancelCtx, ExportOptions{OutputDir: t.TempDir()}); err == nil {
		t.Fatal("expected error for cancelled context")
	}

	parent := t.TempDir()
	outDir := filepath.Join(parent, "export")
	if err := exp.ExportAll(context.Background(), ExportOptions{
		OutputDir:   outDir,
		ObjectTypes: []string{"../escaped_dir"},
	}); err == nil {
		t.Fatal("expected path traversal error for ../escaped_dir")
	}
	if _, err := fileutil.Stat(filepath.Join(parent, "escaped_dir")); err == nil {
		t.Fatal("traversal directory should not have been created outside OutputDir")
	}
}
