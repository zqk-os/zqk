package exporter

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("marshal boom")
}

func TestGraphExporter_ErrorBranches(t *testing.T) {
	exp := NewGraphExporter(nil)

	// OutputDir blocked by a regular file -> ExportAll MkdirAll error.
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := exp.ExportAll(context.Background(), ExportOptions{OutputDir: filepath.Join(blocker, "out")}); err == nil {
		t.Fatal("expected ExportAll error when OutputDir parent is a file")
	}

	// ObjectType subdir blocked by a regular file -> exportEntities MkdirAll error.
	outDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(outDir, "goal"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write type blocker: %v", err)
	}
	if err := exp.ExportAll(context.Background(), ExportOptions{
		OutputDir:   outDir,
		ObjectTypes: []string{"", "goal"},
	}); err == nil {
		t.Fatal("expected ExportAll error when object type directory is blocked by a file")
	}

	// ExportToYAML marshal error.
	if _, err := exp.ExportToYAML(map[string]any{"bad": failingYAMLMarshaler{}}); err == nil {
		t.Fatal("expected ExportToYAML error from failing marshaler")
	}
}
