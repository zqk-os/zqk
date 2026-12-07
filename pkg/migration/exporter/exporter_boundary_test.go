package exporter

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGraphExporter_BoundaryCases(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	exp := NewGraphExporter(nil)

	// Empty OutputDir fails.
	if err := exp.ExportAll(ctx, ExportOptions{}); err == nil || !strings.Contains(err.Error(), "output directory is required") {
		t.Fatalf("expected empty output dir error, got %v", err)
	}

	// File blocking OutputDir fails MkdirAll.
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	if err := exp.ExportAll(ctx, ExportOptions{OutputDir: filepath.Join(blockerFile, "sub")}); err == nil {
		t.Fatal("expected MkdirAll error when parent is a file")
	}

	// Valid OutputDir creates directories for non-empty ObjectTypes and ignores empty entries.
	outDir := filepath.Join(t.TempDir(), "export-out")
	if err := exp.ExportAll(ctx, ExportOptions{
		OutputDir:   outDir,
		ObjectTypes: []string{"backlog_item", "", "requirement"},
	}); err != nil {
		t.Fatalf("ExportAll failed: %v", err)
	}
	if !fileutil.Exists(filepath.Join(outDir, "backlog_item")) || !fileutil.Exists(filepath.Join(outDir, "requirement")) {
		t.Fatal("expected object type subdirectories to be created")
	}

	// Subdirectory blocked by existing file fails exportEntities.
	conflictDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(conflictDir, "goal"), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatalf("write conflict file: %v", err)
	}
	if err := exp.ExportAll(ctx, ExportOptions{OutputDir: conflictDir, ObjectTypes: []string{"goal"}}); err == nil {
		t.Fatal("expected error when object type subdir collides with existing file")
	}

	// Placeholder methods return clear errors.
	if err := exp.ExportEntity(ctx, "BLI-1", filepath.Join(outDir, "bli.yaml")); err == nil {
		t.Fatal("expected not-implemented error from ExportEntity")
	}
	if _, err := exp.GetEntitySourcePath(ctx, "BLI-1"); err == nil {
		t.Fatal("expected not-implemented error from GetEntitySourcePath")
	}
}
