package instance_builders

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupLiveWorkspaceSpecs(t *testing.T) string {
	t.Helper()
	liveRoot := t.TempDir()
	liveObjectsDir := filepath.Join(liveRoot, paths.ProcessInternalObjectSpecsDir)
	liveKernelDir := filepath.Join(liveObjectsDir, "kernel")
	mustMkdirAll(t, liveKernelDir)
	mustWriteSpecFile(t, filepath.Join(liveKernelDir, "base_object.yaml"), "ontology: base_object\n")
	mustWriteSpecFile(t, filepath.Join(liveObjectsDir, "work_interval.yaml"), "ontology: work_interval\n")
	t.Setenv(zqkenv.TestRoot().Key, liveRoot)
	if got := objects.FindSpecsDir(); got != liveObjectsDir {
		t.Fatalf("objects.FindSpecsDir() = %q, want %q", got, liveObjectsDir)
	}
	return liveRoot
}

func setupIsolatedModuleKernelDir(t *testing.T, modulePath string) (string, string) {
	t.Helper()
	root := t.TempDir()
	kernelDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir, "kernel")
	mustMkdirAll(t, kernelDir)
	mustWriteSpecFile(t, filepath.Join(root, "go.mod"), "module "+modulePath+"\n")
	return root, kernelDir
}

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func mustWriteSpecFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.WriteFile(path, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestFindSpecPath_ResolvesAncestorPackSpecBeforeLiveSpecsDir(t *testing.T) {
	liveRoot := setupLiveWorkspaceSpecs(t)

	// Isolated module root with go.mod and packs/work/specs/work_interval.yaml.
	isolatedRoot, kernelDir := setupIsolatedModuleKernelDir(t, "example.com/hermetic")
	packSpecsDir := filepath.Join(isolatedRoot, "packs", "work", "specs")
	mustMkdirAll(t, packSpecsDir)
	wantPackSpec := filepath.Join(packSpecsDir, "work_interval.yaml")
	mustWriteSpecFile(t, wantPackSpec, "ontology: work_interval\n")

	if got := findSpecPath(kernelDir, "work_interval"); got != wantPackSpec {
		t.Fatalf("findSpecPath(%q, work_interval) = %q, want %q (liveRoot=%q)", kernelDir, got, wantPackSpec, liveRoot)
	}

	// Ancestor pack resolution must also beat live FindSpecsDir even without go.mod.
	unboundedRoot := t.TempDir()
	unboundedKernelDir := filepath.Join(unboundedRoot, paths.ProcessInternalObjectSpecsDir, "kernel")
	unboundedPackDir := filepath.Join(unboundedRoot, "packs", "work", "specs")
	mustMkdirAll(t, unboundedKernelDir)
	mustMkdirAll(t, unboundedPackDir)
	wantUnboundedPack := filepath.Join(unboundedPackDir, "work_interval.yaml")
	mustWriteSpecFile(t, wantUnboundedPack, "ontology: work_interval\n")

	if got := findSpecPath(unboundedKernelDir, "work_interval"); got != wantUnboundedPack {
		t.Fatalf("findSpecPath(%q, work_interval) = %q, want %q", unboundedKernelDir, got, wantUnboundedPack)
	}
}

func TestFindSpecPath_DirectParentAncestorAndUnboundedFallback(t *testing.T) {
	liveRoot := setupLiveWorkspaceSpecs(t)

	// Module root containing both a pack spec and a local kernel base_object spec.
	modRoot, modKernelDir := setupIsolatedModuleKernelDir(t, "example.com/localmod")
	modPackSpecsDir := filepath.Join(modRoot, "packs", "work", "specs")
	mustMkdirAll(t, modPackSpecsDir)
	localBase := filepath.Join(modKernelDir, "base_object.yaml")
	localGoal := filepath.Join(modPackSpecsDir, "goal.yaml")
	parentSpec := filepath.Join(modRoot, "packs", "work", "parent_item.yaml")
	mustWriteSpecFile(t, localBase, "ontology: base_object\n")
	mustWriteSpecFile(t, localGoal, "ontology: goal\n")
	mustWriteSpecFile(t, parentSpec, "ontology: parent_item\n")

	if got := findSpecPath(modPackSpecsDir, "goal"); got != localGoal {
		t.Fatalf("direct hit = %q, want %q", got, localGoal)
	}
	if got := findSpecPath(filepath.Join(modRoot, paths.ProcessInternalObjectSpecsDir), "base_object"); got != localBase {
		t.Fatalf("domain hit = %q, want %q", got, localBase)
	}
	if got := findSpecPath(modPackSpecsDir, "parent_item"); got != parentSpec {
		t.Fatalf("parentDir hit = %q, want %q", got, parentSpec)
	}
	if got := findSpecPath(modPackSpecsDir, "base_object"); got != localBase {
		t.Fatalf("ancestor kernel hit = %q, want %q (must not escape to %q)", got, localBase, liveRoot)
	}

	// Unbounded scratch dir without go.mod falls back to objects.FindSpecsDir().
	scratchDir := filepath.Join(t.TempDir(), "scratch")
	mustMkdirAll(t, scratchDir)
	wantLiveBase := filepath.Join(liveRoot, paths.ProcessInternalObjectSpecsDir, "kernel", "base_object.yaml")
	if got := findSpecPath(scratchDir, "base_object"); got != wantLiveBase {
		t.Fatalf("unbounded fallback = %q, want %q", got, wantLiveBase)
	}
}

func TestFindSpecPath_NegativeBoundaryDoesNotEscapeModuleRoot(t *testing.T) {
	liveRoot := setupLiveWorkspaceSpecs(t)

	// Isolated module root with go.mod and NO work_interval.yaml anywhere inside it.
	_, kernelDir := setupIsolatedModuleKernelDir(t, "example.com/isolated")

	gotWorkInterval := findSpecPath(kernelDir, "work_interval")
	wantWorkIntervalFallback := filepath.Join(kernelDir, "work_interval.yaml")
	if gotWorkInterval != wantWorkIntervalFallback {
		t.Fatalf("isolated module escaped to %q (liveRoot=%q), want deterministic fallback %q", gotWorkInterval, liveRoot, wantWorkIntervalFallback)
	}
	if strings.HasPrefix(gotWorkInterval, liveRoot) {
		t.Fatalf("isolated module resolved inside liveRoot: %q", gotWorkInterval)
	}
	if _, err := fileutil.Stat(gotWorkInterval); err == nil {
		t.Fatalf("fallback path %q should not be created on disk", gotWorkInterval)
	}

	gotMissing := findSpecPath(kernelDir, "nonexistent_ontology")
	wantMissingFallback := filepath.Join(kernelDir, "nonexistent_ontology.yaml")
	if gotMissing != wantMissingFallback {
		t.Fatalf("nonexistent ontology = %q, want %q", gotMissing, wantMissingFallback)
	}

	unboundedDir := filepath.Join(t.TempDir(), "unbounded")
	mustMkdirAll(t, unboundedDir)
	gotUnboundedMissing := findSpecPath(unboundedDir, "nonexistent_ontology")
	wantUnboundedMissing := filepath.Join(unboundedDir, "nonexistent_ontology.yaml")
	if gotUnboundedMissing != wantUnboundedMissing {
		t.Fatalf("unbounded nonexistent ontology = %q, want %q", gotUnboundedMissing, wantUnboundedMissing)
	}
}
