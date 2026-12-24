//go:build !zqk_omit_workpack

package objects

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func repoRootForWorkPackTest(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(thisFile)
	for {
		if fileutil.IsRegularFile(filepath.Join(dir, "go.mod")) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("module root go.mod not found")
		}
		dir = parent
	}
}

func copyYAMLFilesForTest(t *testing.T, srcDir, dstDir string) {
	t.Helper()
	if err := fileutil.MkdirAll(dstDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", dstDir, err)
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", srcDir, err)
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yaml") {
			continue
		}
		data, err := fileutil.ReadFile(filepath.Join(srcDir, ent.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", ent.Name(), err)
		}
		if err := fileutil.WriteFile(filepath.Join(dstDir, ent.Name()), data, paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", ent.Name(), err)
		}
	}
}

func stageHermeticWorkPackWorkspace(t *testing.T) string {
	t.Helper()
	repoRoot := repoRootForWorkPackTest(t)
	tmpRoot := t.TempDir()
	copyYAMLFilesForTest(t,
		filepath.Join(repoRoot, paths.ProcessInternalObjectSpecsDir, "kernel"),
		filepath.Join(tmpRoot, paths.ProcessInternalObjectSpecsDir, "kernel"),
	)
	copyYAMLFilesForTest(t,
		filepath.Join(repoRoot, paths.ProcessInternalObjectSpecsDir, "platform"),
		filepath.Join(tmpRoot, paths.ProcessInternalObjectSpecsDir, "platform"),
	)
	copyYAMLFilesForTest(t,
		filepath.Join(repoRoot, paths.ProcessInternalLifecyclesDir, "kernel"),
		filepath.Join(tmpRoot, paths.ProcessInternalLifecyclesDir, "kernel"),
	)
	copyYAMLFilesForTest(t,
		filepath.Join(repoRoot, "packs", "work", "specs"),
		filepath.Join(tmpRoot, "packs", "work", "specs"),
	)
	copyYAMLFilesForTest(t,
		filepath.Join(repoRoot, "packs", "work", "lifecycles"),
		filepath.Join(tmpRoot, "packs", "work", "lifecycles"),
	)
	return tmpRoot
}

func useHermeticWorkPackWorkspace(t *testing.T) string {
	t.Helper()
	tmpRoot := stageHermeticWorkPackWorkspace(t)
	t.Setenv("ZQK_PROJECT_ROOT", tmpRoot)
	t.Setenv("ZQK_TEST_ROOT", tmpRoot)
	return tmpRoot
}

func TestGoalSpecResolvesFromWorkPack(t *testing.T) {
	useHermeticWorkPackWorkspace(t)

	loader := NewSpecLoader("")
	got := loader.resolveSpecFilePath("goal.yaml")
	if !strings.Contains(got, filepath.Join("packs", "work", "specs")) {
		t.Fatalf("goal spec path %s", got)
	}
	spec, err := loader.LoadSpecWithInheritance("goal.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Ontology != "goal" {
		t.Fatalf("ontology %s", spec.Ontology)
	}
}

func TestGoalLifecycleResolvesFromWorkPack(t *testing.T) {
	useHermeticWorkPackWorkspace(t)

	loader := NewLifecycleLoader("")
	lifecycle, err := loader.LoadLifecycle("goal")
	if err != nil {
		t.Fatal(err)
	}
	if lifecycle.ObjectType != "goal" {
		t.Fatalf("object type %s", lifecycle.ObjectType)
	}
	if !strings.Contains(lifecycle.Location, filepath.Join("packs", "work", "lifecycles")) {
		t.Fatalf("goal lifecycle path %s", lifecycle.Location)
	}
}

func TestWorkPackResolutionHermeticWithPollutedLiveSpecs(t *testing.T) {
	pollutedRoot := stageHermeticWorkPackWorkspace(t)
	pollutedSpec := filepath.Join(pollutedRoot, paths.ProcessInternalObjectSpecsDir, "goal.yaml")
	pollutedExtra := filepath.Join(pollutedRoot, paths.ProcessInternalObjectSpecsDir, "extra_untracked.yaml")
	pollutedLC := filepath.Join(pollutedRoot, paths.ProcessInternalLifecyclesDir, "goal_lifecycle.yaml")
	if err := fileutil.WriteFile(pollutedSpec, []byte("schema_version: 2.0.0\nontology: goal\nextends: base_object\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write polluted spec: %v", err)
	}
	if err := fileutil.WriteFile(pollutedExtra, []byte("schema_version: 2.0.0\nontology: extra_untracked\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write polluted extra spec: %v", err)
	}
	if err := fileutil.WriteFile(pollutedLC, []byte("object_type: goal\nextends: base_lifecycle\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write polluted lifecycle: %v", err)
	}

	// Sanity check: reading directly from the polluted specs dir resolves the flat synced copy.
	pollutedLoader := NewSpecLoader(filepath.Join(pollutedRoot, paths.ProcessInternalObjectSpecsDir))
	if got := pollutedLoader.resolveSpecFilePath("goal.yaml"); got != pollutedSpec {
		t.Fatalf("expected polluted loader to hit flat spec %s, got %s", pollutedSpec, got)
	}

	// Hermetic test root must isolate spec and lifecycle resolution even when ZQK_PROJECT_ROOT points at a polluted workspace.
	cleanRoot := stageHermeticWorkPackWorkspace(t)
	t.Setenv("ZQK_PROJECT_ROOT", pollutedRoot)
	t.Setenv("ZQK_TEST_ROOT", cleanRoot)

	specLoader := NewSpecLoader("")
	gotSpec := specLoader.resolveSpecFilePath("goal.yaml")
	if !strings.Contains(gotSpec, filepath.Join("packs", "work", "specs")) {
		t.Fatalf("expected work pack spec path, got %s", gotSpec)
	}
	if strings.HasPrefix(gotSpec, pollutedRoot) {
		t.Fatalf("leaked spec from polluted workspace: %s", gotSpec)
	}

	lcLoader := NewLifecycleLoader("")
	lc, err := lcLoader.LoadLifecycle("goal")
	if err != nil {
		t.Fatalf("LoadLifecycle(goal): %v", err)
	}
	if !strings.Contains(lc.Location, filepath.Join("packs", "work", "lifecycles")) {
		t.Fatalf("expected work pack lifecycle path, got %s", lc.Location)
	}
	if strings.Contains(lc.Location, pollutedRoot) {
		t.Fatalf("leaked lifecycle from polluted workspace: %s", lc.Location)
	}
}
