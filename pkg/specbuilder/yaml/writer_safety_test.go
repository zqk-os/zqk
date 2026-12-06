package yaml

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestYAMLWriterNilTargetAndAtomicWrite(t *testing.T) {
	t.Parallel()

	yw := NewYAMLWriter[map[string]any]()
	if err := yw.Write(map[string]any{"k": "v"}, nil); err == nil {
		t.Fatal("expected error for nil io.Writer")
	}

	outPath := filepath.Join(t.TempDir(), "nested", "spec.yaml")
	if err := yw.WriteToFile(map[string]any{"id": "SPEC-1"}, outPath); err != nil {
		t.Fatalf("WriteToFile failed: %v", err)
	}
	raw, err := fileutil.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("expected non-empty YAML file")
	}
}
