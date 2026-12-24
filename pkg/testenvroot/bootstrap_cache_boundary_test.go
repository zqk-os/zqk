package testenvroot

import (
	"bytes"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func findModuleRootForCacheTest(t *testing.T) string {
	t.Helper()
	wd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd failed: %v", err)
	}
	dir := wd
	for {
		if _, err := fileutil.Stat(filepath.Join(dir, moduleMarkerFile)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found walking up from working directory")
		}
		dir = parent
	}
}

func mustWriteFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.EnsureDir(filepath.Dir(path)); err != nil {
		t.Fatalf("EnsureDir(%s) failed: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteFile(path, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile(%s) failed: %v", path, err)
	}
}

func collectTreeContents(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	err := filepath.WalkDir(root, func(path string, d fileutil.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := fileutil.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s) failed: %v", root, err)
	}
	return files
}

func bootstrapLegacyReference(t *testing.T, testRoot, projectRoot string) {
	t.Helper()
	if _, err := Setup(testRoot); err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	if err := copyYAMLFilesFromProject(testRoot, projectRoot, paths.ProcessInternalDir); err != nil {
		t.Fatalf("copy internal YAML failed: %v", err)
	}
	if err := copyYAMLFilesFromProject(testRoot, projectRoot, packsDirName); err != nil {
		t.Fatalf("copy packs YAML failed: %v", err)
	}
	packsDir := filepath.Join(projectRoot, packsDirName)
	entries, err := fileutil.ReadDir(packsDir)
	if err == nil {
		dstSpecs := filepath.Join(testRoot, paths.ProcessInternalObjectSpecsDir)
		dstLifecycles := filepath.Join(testRoot, paths.ProcessInternalLifecyclesDir)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if err := copyYAMLFiles(filepath.Join(packsDir, entry.Name(), packSpecsSubdir), dstSpecs); err != nil {
				t.Fatalf("copy pack specs failed: %v", err)
			}
			if err := copyYAMLFiles(filepath.Join(packsDir, entry.Name(), packLifecycleDir), dstLifecycles); err != nil {
				t.Fatalf("copy pack lifecycles failed: %v", err)
			}
		}
	}
	if err := CopySpecIndexFromProject(testRoot, projectRoot); err != nil {
		t.Fatalf("CopySpecIndexFromProject failed: %v", err)
	}
}

func assertTreeParity(t *testing.T, label string, want, got map[string][]byte) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s file count mismatch: got %d, want %d", label, len(got), len(want))
	}
	for rel, wantBytes := range want {
		gotBytes, ok := got[rel]
		if !ok {
			t.Fatalf("%s missing expected file %s", label, rel)
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("%s content mismatch for %s", label, rel)
		}
	}
}

func TestBootstrapRoot_CacheParityWithUncachedWalk(t *testing.T) {
	t.Parallel()

	modRoot := findModuleRootForCacheTest(t)
	if key, ok := cacheableProjectRoot(modRoot); !ok || key == "" {
		t.Fatalf("expected module root %s to be cacheable", modRoot)
	}

	refRoot := t.TempDir()
	bootstrapLegacyReference(t, refRoot, modRoot)
	wantFiles := collectTreeContents(t, refRoot)

	firstRoot := t.TempDir()
	if err := BootstrapRoot(firstRoot, modRoot); err != nil {
		t.Fatalf("first BootstrapRoot failed: %v", err)
	}
	assertTreeParity(t, "first cached bootstrap", wantFiles, collectTreeContents(t, firstRoot))

	secondRoot := t.TempDir()
	if err := BootstrapRoot(secondRoot, modRoot); err != nil {
		t.Fatalf("second BootstrapRoot failed: %v", err)
	}
	assertTreeParity(t, "warm cached bootstrap", wantFiles, collectTreeContents(t, secondRoot))
}

func TestBootstrapRoot_ConcurrentRaceFree(t *testing.T) {
	t.Parallel()

	modRoot := findModuleRootForCacheTest(t)
	isolatedCache := &bootstrapSnapshotCache{
		snapshots: make(map[string]*bootstrapSnapshot),
	}

	const workerCount = 6
	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		workerIdx := i
		goroutinelabels.NewGoroutine("test_bootstrap_concurrent_worker", "parallel bootstrap root parity worker").StartSimple(func() {
			defer wg.Done()

			snap, err := isolatedCache.getOrBuild(modRoot)
			if err != nil {
				t.Errorf("worker %d: isolated cache getOrBuild failed: %v", workerIdx, err)
				return
			}
			if len(snap.files) == 0 {
				t.Errorf("worker %d: expected non-empty snapshot", workerIdx)
				return
			}

			root := t.TempDir()
			if err := BootstrapRoot(root, modRoot); err != nil {
				t.Errorf("worker %d: BootstrapRoot failed: %v", workerIdx, err)
				return
			}
			checkPath := filepath.Join(root, paths.ProcessInternalLifecyclesDir, "decision_lifecycle.yaml")
			if _, err := fileutil.Stat(checkPath); err != nil {
				t.Errorf("worker %d: missing projected pack lifecycle %s: %v", workerIdx, checkPath, err)
			}
		})
	}
	wg.Wait()
}

func TestBootstrapRoot_IsolationAndMutationBoundary(t *testing.T) {
	t.Parallel()

	modRoot := findModuleRootForCacheTest(t)
	testRoot := t.TempDir()
	if err := BootstrapRoot(testRoot, modRoot); err != nil {
		t.Fatalf("BootstrapRoot failed: %v", err)
	}

	relTarget := filepath.Join(paths.ProcessInternalLifecyclesDir, "kernel", "account_lifecycle.yaml")
	srcPath := filepath.Join(modRoot, relTarget)
	dstPath := filepath.Join(testRoot, relTarget)

	srcBefore, err := fileutil.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("ReadFile source failed: %v", err)
	}
	srcInfo, err := fileutil.Stat(srcPath)
	if err != nil {
		t.Fatalf("Stat source failed: %v", err)
	}
	dstInfo, err := fileutil.Stat(dstPath)
	if err != nil {
		t.Fatalf("Stat destination failed: %v", err)
	}
	if fileutil.SameFile(srcInfo, dstInfo) {
		t.Fatal("destination fixture must be an independent copy, not a hardlink to repo source")
	}

	mutated := append(bytes.Clone(srcBefore), []byte("\n# isolated test mutation\n")...)
	if err := fileutil.WriteFile(dstPath, mutated, paths.FilePerm600); err != nil {
		t.Fatalf("mutating destination fixture failed: %v", err)
	}

	srcAfter, err := fileutil.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("re-reading source failed: %v", err)
	}
	if !bytes.Equal(srcBefore, srcAfter) {
		t.Fatal("mutating copied fixture in testRoot unexpectedly altered source file in projectRoot")
	}
}

func TestBootstrapRoot_TempProjectBypassesCacheAndReflectsUpdates(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	mustWriteFixture(t, filepath.Join(projectRoot, moduleMarkerFile), "module example.com/synthetic\n")

	if _, ok := cacheableProjectRoot(projectRoot); ok {
		t.Fatalf("temp project root %s must bypass cache even when go.mod exists", projectRoot)
	}
	canonicalTemp := resolveCanonicalPath(projectRoot)
	if _, ok := cacheableProjectRoot(canonicalTemp); ok {
		t.Fatalf("canonical temp project root %s must bypass cache", canonicalTemp)
	}
	if _, ok := cacheableProjectRoot(filepath.Join(filepath.Dir(fileutil.TempDir()), "nonexistent-zqk-mod-dir")); ok {
		t.Fatal("nonexistent root without go.mod must not be cacheable")
	}

	specPath := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir, "custom.yaml")
	overlapCore := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir, "shared.yaml")
	overlapPack := filepath.Join(projectRoot, packsDirName, "alpha", packSpecsSubdir, "shared.yaml")
	packLC := filepath.Join(projectRoot, packsDirName, "alpha", packLifecycleDir, "alpha_lc.yaml")
	packOther := filepath.Join(projectRoot, packsDirName, "alpha", "notes", "meta.yaml")

	mustWriteFixture(t, specPath, "version: 1\n")
	mustWriteFixture(t, overlapCore, "source: core\n")
	mustWriteFixture(t, overlapPack, "source: pack\n")
	mustWriteFixture(t, packLC, "lifecycle: v1\n")
	mustWriteFixture(t, packOther, "note: kept-in-packs-only\n")

	dst1 := t.TempDir()
	if err := BootstrapRoot(dst1, projectRoot); err != nil {
		t.Fatalf("BootstrapRoot v1 failed: %v", err)
	}
	gotV1, err := fileutil.ReadFile(filepath.Join(dst1, paths.ProcessInternalObjectSpecsDir, "custom.yaml"))
	if err != nil || string(gotV1) != "version: 1\n" {
		t.Fatalf("expected v1 spec copy, got %q (err=%v)", string(gotV1), err)
	}
	gotOverlap, err := fileutil.ReadFile(filepath.Join(dst1, paths.ProcessInternalObjectSpecsDir, "shared.yaml"))
	if err != nil || string(gotOverlap) != "source: pack\n" {
		t.Fatalf("expected pack projection to win on overlap, got %q (err=%v)", string(gotOverlap), err)
	}

	mustWriteFixture(t, specPath, "version: 2\n")
	dst2 := t.TempDir()
	if err := BootstrapRoot(dst2, projectRoot); err != nil {
		t.Fatalf("BootstrapRoot v2 failed: %v", err)
	}
	gotV2, err := fileutil.ReadFile(filepath.Join(dst2, paths.ProcessInternalObjectSpecsDir, "custom.yaml"))
	if err != nil || string(gotV2) != "version: 2\n" {
		t.Fatalf("expected updated v2 spec copy without stale cache, got %q (err=%v)", string(gotV2), err)
	}
}

func makeUnreadableFile(t *testing.T, path, content string) {
	t.Helper()
	mustWriteFixture(t, path, content)
	if err := fileutil.Chmod(path, 0000); err != nil {
		t.Fatalf("Chmod(%s) failed: %v", path, err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(path, paths.FilePerm644); err != nil {
			t.Logf("cleanup chmod(%s) failed: %v", path, err)
		}
	})
}

func TestBootstrapRoot_MissingAndFailureBoundaries(t *testing.T) {
	t.Parallel()

	// Empty projectRoot with missing .zqk/specs and packs dirs succeeds cleanly.
	if err := BootstrapRoot(t.TempDir(), t.TempDir()); err != nil {
		t.Fatalf("BootstrapRoot with missing source dirs should succeed: %v", err)
	}

	// File collision on target YAML path fails closed.
	srcProject := t.TempDir()
	mustWriteFixture(t, filepath.Join(srcProject, paths.ProcessInternalObjectSpecsDir, "collide.yaml"), "kind: test\n")
	collideDst := t.TempDir()
	if _, err := Setup(collideDst); err != nil {
		t.Fatalf("Setup collideDst failed: %v", err)
	}
	if err := fileutil.EnsureDir(filepath.Join(collideDst, paths.ProcessInternalObjectSpecsDir, "collide.yaml")); err != nil {
		t.Fatalf("EnsureDir collision failed: %v", err)
	}
	if err := BootstrapRoot(collideDst, srcProject); err == nil {
		t.Fatal("expected BootstrapRoot to fail when target YAML path is an existing directory")
	}

	// Unreadable source YAML in packs fails closed during snapshot collection.
	unreadablePackProject := t.TempDir()
	makeUnreadableFile(t, filepath.Join(unreadablePackProject, packsDirName, "broken", packSpecsSubdir, "secret.yaml"), "kind: secret\n")
	if err := BootstrapRoot(t.TempDir(), unreadablePackProject); err == nil {
		t.Fatal("expected BootstrapRoot to fail on unreadable pack fixture")
	}

	// Unreadable spec_index.json fails closed during snapshot collection.
	unreadableIndexProject := t.TempDir()
	makeUnreadableFile(t, filepath.Join(unreadableIndexProject, paths.ProcessInternalDir, specIndexFileName), "{}\n")
	if err := BootstrapRoot(t.TempDir(), unreadableIndexProject); err == nil {
		t.Fatal("expected BootstrapRoot to fail on unreadable spec_index.json")
	}

	// Unreadable internal YAML fails closed through cache getOrBuild as well.
	unreadableInternalProject := t.TempDir()
	makeUnreadableFile(t, filepath.Join(unreadableInternalProject, paths.ProcessInternalObjectSpecsDir, "locked.yaml"), "kind: locked\n")
	errCache := &bootstrapSnapshotCache{snapshots: make(map[string]*bootstrapSnapshot)}
	if _, err := errCache.getOrBuild(unreadableInternalProject); err == nil {
		t.Fatal("expected snapshot cache getOrBuild to fail on unreadable internal YAML")
	}
}

func TestBootstrapRoot_TempExactMatchAndPackSubdirErrors(t *testing.T) {
	t.Parallel()

	// Exact os.TempDir() match must bypass cache.
	if _, ok := cacheableProjectRoot(fileutil.TempDir()); ok {
		t.Fatal("exact temp dir root must not be cacheable")
	}

	// Unreadable packs root propagates error from copyPackSubdirYAML.
	unreadablePacksProject := t.TempDir()
	unreadablePacksDir := filepath.Join(unreadablePacksProject, packsDirName)
	if err := fileutil.EnsureDir(unreadablePacksDir); err != nil {
		t.Fatalf("EnsureDir unreadablePacksDir failed: %v", err)
	}
	if err := fileutil.Chmod(unreadablePacksDir, 0000); err != nil {
		t.Fatalf("Chmod unreadablePacksDir failed: %v", err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(unreadablePacksDir, paths.DirPerm755); err != nil {
			t.Logf("cleanup chmod failed: %v", err)
		}
	})
	if err := copyPackSubdirYAML(t.TempDir(), unreadablePacksProject, packSpecsSubdir, paths.ProcessInternalObjectSpecsDir); err == nil {
		t.Fatal("expected copyPackSubdirYAML to fail on unreadable packs directory")
	}

	// Blocked destination pack directory propagates copyYAMLFiles error from copyPackSubdirYAML.
	blockedPackProject := t.TempDir()
	mustWriteFixture(t, filepath.Join(blockedPackProject, packsDirName, "alpha", packSpecsSubdir, "item.yaml"), "kind: item\n")
	blockedDst := t.TempDir()
	mustWriteFixture(t, filepath.Join(blockedDst, paths.ProcessInternalObjectSpecsDir, "alpha"), "blocker")
	if err := copyPackSubdirYAML(blockedDst, blockedPackProject, packSpecsSubdir, paths.ProcessInternalObjectSpecsDir); err == nil {
		t.Fatal("expected copyPackSubdirYAML to fail when target pack directory is blocked by a file")
	}

	// Parallel snapshot writer fails closed when any target path collides with a directory.
	parallelDst := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(parallelDst, "collide.yaml")); err != nil {
		t.Fatalf("EnsureDir parallel collision failed: %v", err)
	}
	parallelSnap := &bootstrapSnapshot{
		files: []fixtureFile{{relPath: "collide.yaml", data: []byte("k: v\n")}},
	}
	if err := applyBootstrapSnapshotParallel(parallelDst, parallelSnap); err == nil {
		t.Fatal("expected applyBootstrapSnapshotParallel to fail on target directory collision")
	}
}
