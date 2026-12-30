package lifecycle_builders

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	sbyaml "github.com/zqk-os/zqk/pkg/specbuilder/yaml"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLifecycleGenerator_ErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("nil and uninitialized generators fail closed", func(t *testing.T) {
		t.Parallel()
		var nilGen *LifecycleGenerator
		if err := nilGen.GenerateLifecycle("goal", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil generator")
		}
		noReg := &LifecycleGenerator{outputDir: t.TempDir(), writer: sbyaml.NewYAMLWriter[*objects.Lifecycle]()}
		if err := noReg.GenerateLifecycle("goal", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil registry")
		}
		noWriter := &LifecycleGenerator{registry: NewVersionedLifecycleBuilderRegistry(), outputDir: t.TempDir()}
		if err := noWriter.GenerateLifecycle("goal", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil writer")
		}
	})

	t.Run("missing builder and latest version fail closed", func(t *testing.T) {
		t.Parallel()
		gen := &LifecycleGenerator{
			registry:  NewVersionedLifecycleBuilderRegistry(),
			outputDir: t.TempDir(),
			writer:    sbyaml.NewYAMLWriter[*objects.Lifecycle](),
		}
		if err := gen.GenerateLifecycle("missing", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "failed to get builder") {
			t.Fatalf("expected missing builder error, got %v", err)
		}
		if err := gen.GenerateLatestLifecycle("missing"); err == nil || !strings.Contains(err.Error(), "failed to get latest version") {
			t.Fatalf("expected missing latest version error, got %v", err)
		}
	})
}

func TestLifecycleGenerator_PathAndAllErrorBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("path traversal and write target directory fail closed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		reg := NewVersionedLifecycleBuilderRegistry()
		reg.Register(&dummyLifecycleBuilder{
			objectType: "../escape",
			version:    "v1_0_0",
			lifecycle:  &objects.Lifecycle{ObjectType: "escape"},
		})
		reg.Register(&dummyLifecycleBuilder{
			objectType: "dir_conflict",
			version:    "v1_0_0",
			lifecycle:  &objects.Lifecycle{ObjectType: "dir_conflict"},
		})
		gen := &LifecycleGenerator{
			registry:  reg,
			outputDir: dir,
			writer:    sbyaml.NewYAMLWriter[*objects.Lifecycle](),
		}
		if err := gen.GenerateLifecycle("../escape", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "invalid lifecycle output path") {
			t.Fatalf("expected safepath error, got %v", err)
		}
		if err := fileutil.MkdirAll(filepath.Join(dir, "dir_conflict_lifecycle.yaml"), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir conflict path: %v", err)
		}
		if err := gen.GenerateLifecycle("dir_conflict", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "failed to write lifecycle file") {
			t.Fatalf("expected write error, got %v", err)
		}
	})

	t.Run("GenerateAllLifecycles propagates EnsureOutputDir and worker errors", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		blocker := filepath.Join(dir, "blocker")
		if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker: %v", err)
		}
		badDirGen := &LifecycleGenerator{
			registry:  NewVersionedLifecycleBuilderRegistry(),
			outputDir: filepath.Join(blocker, "child"),
			writer:    sbyaml.NewYAMLWriter[*objects.Lifecycle](),
		}
		if err := badDirGen.GenerateAllLifecycles(); err == nil || !strings.Contains(err.Error(), "failed to ensure output directory") {
			t.Fatalf("expected EnsureOutputDir error, got %v", err)
		}

		badReg := NewVersionedLifecycleBuilderRegistry()
		badReg.Register(&dummyLifecycleBuilder{
			objectType: "../bad_lc",
			version:    "v1_0_0",
			lifecycle:  &objects.Lifecycle{ObjectType: "bad_lc"},
		})
		badWorkerGen := &LifecycleGenerator{
			registry:  badReg,
			outputDir: filepath.Join(dir, "out"),
			writer:    sbyaml.NewYAMLWriter[*objects.Lifecycle](),
		}
		if err := badWorkerGen.GenerateAllLifecycles(); err == nil || !strings.Contains(err.Error(), "failed to generate lifecycle") {
			t.Fatalf("expected worker error, got %v", err)
		}
	})
}
