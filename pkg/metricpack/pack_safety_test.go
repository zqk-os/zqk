package metricpack

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestResolveModuleRoot_RelativeStartDir(t *testing.T) {
	root, err := ResolveModuleRoot(".")
	if err != nil {
		t.Fatalf("ResolveModuleRoot(\".\") failed: %v", err)
	}
	if !filepath.IsAbs(root) {
		t.Fatalf("expected absolute root, got %q", root)
	}
}

func TestVerifyKindFiles_RejectsDirectoryEntries(t *testing.T) {
	base := t.TempDir()
	specDirPath := filepath.Join(base, SpecDir, "audit_aggregation_metric.yaml")
	if err := fileutil.MkdirAll(specDirPath, 0o755); err != nil {
		t.Fatalf("MkdirAll spec dir: %v", err)
	}
	if err := VerifyKindFiles(base, []string{"audit_aggregation_metric"}); err == nil {
		t.Fatalf("expected error when spec path is a directory")
	}

	base2 := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(base2, SpecDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(base2, SpecDir, "audit_aggregation_metric.yaml"), []byte("ontology: audit_aggregation_metric\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(base2, LifecycleDir, "audit_aggregation_metric_lifecycle.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := VerifyKindFiles(base2, []string{"audit_aggregation_metric"}); err == nil {
		t.Fatalf("expected error when lifecycle path is a directory")
	}
}
