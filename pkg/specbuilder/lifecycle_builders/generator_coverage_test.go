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

func TestLifecycleGenerator_ErrorPaths(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	t.Run("uninitialized generator", func(t *testing.T) {
		t.Parallel()
		var nilGen *LifecycleGenerator
		if err := nilGen.GenerateLifecycle("goal", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil LifecycleGenerator")
		}
		noReg := &LifecycleGenerator{outputDir: tmpDir, writer: sbyaml.NewYAMLWriter[*objects.Lifecycle]()}
		if err := noReg.GenerateLifecycle("goal", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil registry")
		}
		noWriter := &LifecycleGenerator{registry: NewVersionedLifecycleBuilderRegistry(), outputDir: tmpDir}
		if err := noWriter.GenerateLifecycle("goal", "v1_0_0"); err == nil {
			t.Fatal("expected error for nil writer")
		}
	})

	t.Run("missing builder and latest version", func(t *testing.T) {
		t.Parallel()
		gen := &LifecycleGenerator{
			registry:  NewVersionedLifecycleBuilderRegistry(),
			outputDir: tmpDir,
			writer:    sbyaml.NewYAMLWriter[*objects.Lifecycle](),
		}
		if err := gen.GenerateLifecycle("missing_kind", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "failed to get builder") {
			t.Fatalf("expected get builder error, got: %v", err)
		}
		if err := gen.GenerateLatestLifecycle("missing_kind"); err == nil || !strings.Contains(err.Error(), "failed to get latest version") {
			t.Fatalf("expected get latest version error, got: %v", err)
		}
	})

	t.Run("invalid output path escapes root", func(t *testing.T) {
		t.Parallel()
		reg := NewVersionedLifecycleBuilderRegistry()
		reg.Register(&dummyLifecycleBuilder{
			objectType: "../escape",
			version:    "v1_0_0",
			lifecycle:  &objects.Lifecycle{ObjectType: "escape"},
		})
		gen := &LifecycleGenerator{
			registry:  reg,
			outputDir: tmpDir,
			writer:    sbyaml.NewYAMLWriter[*objects.Lifecycle](),
		}
		if err := gen.GenerateLifecycle("../escape", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "invalid lifecycle output path") {
			t.Fatalf("expected invalid lifecycle output path error, got: %v", err)
		}
	})

	t.Run("write failure when target is directory", func(t *testing.T) {
		t.Parallel()
		outDir := filepath.Join(tmpDir, "write_dir_block")
		if err := fileutil.MkdirAll(filepath.Join(outDir, "blocked_lifecycle.yaml"), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir blocking dir: %v", err)
		}
		reg := NewVersionedLifecycleBuilderRegistry()
		reg.Register(&dummyLifecycleBuilder{
			objectType: "blocked",
			version:    "v1_0_0",
			lifecycle:  &objects.Lifecycle{ObjectType: "blocked"},
		})
		gen := &LifecycleGenerator{
			registry:  reg,
			outputDir: outDir,
			writer:    sbyaml.NewYAMLWriter[*objects.Lifecycle](),
		}
		if err := gen.GenerateLifecycle("blocked", "v1_0_0"); err == nil || !strings.Contains(err.Error(), "failed to write lifecycle file") {
			t.Fatalf("expected write lifecycle file error, got: %v", err)
		}
		if err := gen.GenerateAllLifecycles(); err == nil || !strings.Contains(err.Error(), "failed to generate lifecycle for blocked") {
			t.Fatalf("expected GenerateAllLifecycles error, got: %v", err)
		}
	})

	t.Run("EnsureOutputDir failure in GenerateAllLifecycles", func(t *testing.T) {
		t.Parallel()
		blocker := filepath.Join(tmpDir, "file_blocker")
		if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatalf("write blocker: %v", err)
		}
		gen := &LifecycleGenerator{
			registry:  NewVersionedLifecycleBuilderRegistry(),
			outputDir: filepath.Join(blocker, "nested"),
			writer:    sbyaml.NewYAMLWriter[*objects.Lifecycle](),
		}
		if err := gen.GenerateAllLifecycles(); err == nil || !strings.Contains(err.Error(), "failed to ensure output directory") {
			t.Fatalf("expected EnsureOutputDir error, got: %v", err)
		}
	})
}
