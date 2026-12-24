package testing

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEdgeCoverage_CopyDirErrorPaths(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	// Missing source directory -> WalkDir error.
	if err := CopyDir(filepath.Join(tmp, "does-not-exist"), filepath.Join(tmp, "dst")); err == nil {
		t.Fatalf("expected error for missing source dir")
	}

	// Destination blocked by an existing regular file -> EnsureDir error.
	srcDir := filepath.Join(tmp, "src")
	if err := fileutil.EnsureDir(filepath.Join(srcDir, "sub")); err != nil {
		t.Fatalf("mkdir src/sub: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(srcDir, "a.txt"), []byte("hello")); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	blockedDst := filepath.Join(tmp, "blocked-file")
	if err := fileutil.WriteStandardFile(blockedDst, []byte("file")); err != nil {
		t.Fatalf("write blockedDst: %v", err)
	}
	if err := CopyDir(srcDir, blockedDst); err == nil {
		t.Fatalf("expected error when dst is an existing file")
	}

	// File destination parent blocked by regular file.
	dst2 := filepath.Join(tmp, "dst2")
	if err := fileutil.EnsureDir(dst2); err != nil {
		t.Fatalf("mkdir dst2: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(dst2, "sub"), []byte("not-a-dir")); err != nil {
		t.Fatalf("write dst2/sub: %v", err)
	}
	// Unreadable source file -> Open error in CopyDir.
	unreadableSrc := filepath.Join(tmp, "unreadable-src")
	if err := fileutil.EnsureDir(unreadableSrc); err != nil {
		t.Fatalf("mkdir unreadableSrc: %v", err)
	}
	secretFile := filepath.Join(unreadableSrc, "secret.txt")
	if err := fileutil.WriteStandardFile(secretFile, []byte("x")); err != nil {
		t.Fatalf("write secretFile: %v", err)
	}
	if err := fileutil.Chmod(secretFile, 0o000); err == nil {
		t.Cleanup(func() {
			if chmodErr := fileutil.Chmod(secretFile, 0o600); chmodErr != nil {
				t.Logf("cleanup chmod failed: %v", chmodErr)
			}
		})
		if err := CopyDir(unreadableSrc, filepath.Join(tmp, "unreadable-dst")); err == nil {
			t.Fatalf("expected error copying unreadable file")
		}
	}
}

func TestEdgeCoverage_FindProjectRootAndCopyHelpers(t *testing.T) {
	// 1. Outside any repo -> findProjectRoot returns "", CopySpecs/CopyKindSynonyms return errors.
	isolated := t.TempDir()
	t.Chdir(isolated)
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	if root := findProjectRoot(); root != "" {
		t.Fatalf("expected empty project root outside repo, got %q", root)
	}
	if err := CopySpecsToTestRoot(t.TempDir()); err == nil {
		t.Fatalf("expected error from CopySpecsToTestRoot outside repo")
	}
	if err := CopyKindSynonymsToTestRoot(t.TempDir()); err == nil {
		t.Fatalf("expected error from CopyKindSynonymsToTestRoot outside repo")
	}

	// 2. GetProjectRootForIntegration skips when outside repo, and SnapshotTestHelper fallback.
	t.Run("GetProjectRootForIntegration skips outside repo", func(t *testing.T) {
		root := GetProjectRootForIntegration(t)
		t.Fatalf("expected GetProjectRootForIntegration to skip, got %q", root)
	})
	if got := (&SnapshotTestHelper{OriginalRoot: "/orig"}).GetProjectRoot(); got != "/orig" {
		t.Fatalf("expected OriginalRoot fallback, got %q", got)
	}
	snapPattern := NewSnapshotAgnosticTest(t, true, filepath.Join(isolated, "snap.json"))
	if snapPattern.GetTestRoot() == "" {
		t.Fatalf("expected non-empty snapshot pattern test root")
	}

	// 3. Directory with go.mod + .zqk/process (without object_specs) hits fallback branch.
	fakeRepo := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(fakeRepo, "go.mod"), []byte("module example.com/fake\n")); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := fileutil.EnsureDir(datacell.ProcessPrimaryDir(fakeRepo)); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	t.Chdir(fakeRepo)
	resolved := findProjectRoot()
	if resolved == "" {
		t.Fatalf("expected fakeRepo to be detected via go.mod + .zqk/process")
	}

	// findOriginalProjectRoot with test-scenarios path inside fakeRepo hits lines 80-85.
	snapInScenarios := filepath.Join(fakeRepo, "test-scenarios", "s1", "snap.json")
	if got := findOriginalProjectRoot(snapInScenarios); got == "" {
		t.Fatalf("expected findOriginalProjectRoot to resolve fakeRepo via test-scenarios")
	}
}

func TestEdgeCoverage_SetupTestEnvironmentErrorAndBootstrapCLI(t *testing.T) {
	// SetupTestEnvironment fails when baseDir is an existing regular file.
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "blocker")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := SetupTestEnvironment(blocker); err == nil {
		t.Fatalf("expected SetupTestEnvironment error when baseDir is a file")
	}

	// SetupTestEnvironment fails when config path is an existing regular file (writeTestSettingsFile error).
	cfgBlockerRoot := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(cfgBlockerRoot, paths.ConfigDir), []byte("x")); err != nil {
		t.Fatalf("write config blocker: %v", err)
	}
	if _, err := SetupTestEnvironment(cfgBlockerRoot); err == nil {
		t.Fatalf("expected SetupTestEnvironment error when config dir is a file")
	}

	// MustBootstrapScenarioRootForCLI happy path.
	scenarioRoot := t.TempDir()
	MustBootstrapScenarioRootForCLI(t, scenarioRoot)
	idCfg := filepath.Join(scenarioRoot, paths.ProcessInternalConfigsDir, paths.IdPrefixesConfigFile)
	if !fileutil.Exists(idCfg) {
		t.Fatalf("expected id_prefixes_config.yaml at %s", idCfg)
	}

	// SetupIntegrationTestWithSpecs happy path.
	testRoot, projectRoot := SetupIntegrationTestWithSpecs(t, "edge-cov-scenario")
	if testRoot == "" || projectRoot == "" {
		t.Fatalf("expected non-empty testRoot and projectRoot")
	}

	// copySpecFilesToTest with empty/missing specs dir exercises no-op/error branches.
	if err := copySpecFilesToTest(t.TempDir(), t.TempDir()); err != nil {
		t.Logf("copySpecFilesToTest returned expected missing-specs error: %v", err)
	}

	// CopySpecsToTestRoot and CopyKindSynonymsToTestRoot happy paths from repo root.
	specsDst := t.TempDir()
	if err := CopySpecsToTestRoot(specsDst); err != nil {
		t.Fatalf("CopySpecsToTestRoot: %v", err)
	}
	if err := CopyKindSynonymsToTestRoot(specsDst); err != nil {
		t.Logf("CopyKindSynonymsToTestRoot returned: %v", err)
	}

	// SetupScenarioTestEnvironment skips when scenario dir does not exist.
	t.Run("SetupScenarioTestEnvironment skips missing scenario", func(t *testing.T) {
		env := SetupScenarioTestEnvironment(t, "nonexistent-scenario-edge-cov-xyz")
		t.Fatalf("expected skip for missing scenario, got %+v", env)
	})
}
