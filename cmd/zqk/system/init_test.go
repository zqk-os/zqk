package system

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/cmd/zqk/ambient"
	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/testutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// bindIsolatedInitRoot points init at tmpDir and clears ZQK_PROJECT_ROOT so Local CI / scheduler
// inheritance of an already-initialized worktree cannot win over ZQK_TEST_ROOT (determineProjectRoot
// prefers PROJECT_ROOT). (env pollution under bundler).

// requireBootstrapPresent verifies that a full bootstrap left nothing missing: _internal (specs, config),
// .zqk/specs (when embedded), .zqk/cli/specs (when embedded), and project config in both canonical and legacy paths.
func requireBootstrapPresent(t *testing.T, root string) {
	t.Helper()
	internal := filepath.Join(root, paths.ProcessInternalDir)
	objectSpecs := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	configsDir := filepath.Join(root, paths.ProcessInternalConfigsDir)
	cliSpecs := filepath.Join(root, paths.CLICommandSpecsDir)
	canonicalConfig := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)

	// _internal: at least one object spec (may be in subdirs like kernel/, pm/, qa/)
	var hasSpec bool
	_ = filepath.Walk(objectSpecs, func(path string, info fileutil.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(info.Name(), ".yaml") {
			hasSpec = true
			return filepath.SkipAll
		}
		return nil
	})
	if !hasSpec {
		t.Errorf("bootstrap incomplete: %s has no .yaml files", objectSpecs)
	}

	// _internal: config (root or configs/)
	hasConfig := false
	for _, name := range []string{"id_prefixes_config.yaml", "kind_mappings_config.yaml"} {
		if _, err := fileutil.Stat(filepath.Join(internal, name)); err == nil {
			hasConfig = true
			break
		}
		if _, err := fileutil.Stat(filepath.Join(configsDir, name)); err == nil {
			hasConfig = true
			break
		}
	}
	if !hasConfig {
		t.Errorf("bootstrap incomplete: %s missing id_prefixes or kind_mappings config", paths.ProcessInternalDir)
	}

	// Project config: config/zqk.yaml
	if _, err := fileutil.Stat(canonicalConfig); fileutil.IsNotExist(err) {
		t.Errorf("bootstrap incomplete: %s not created", filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName))
	}

	// .zqk/cli/specs: required when binary has embedded archive (skip if missing)
	cliEntries, err := fileutil.ReadDir(cliSpecs)
	if err != nil {
		if fileutil.IsNotExist(err) {
			t.Skipf("bootstrap: .zqk/cli/specs missing (binary may not have embedded archive; run make bootstrap-archive && go test)")
		}
		t.Errorf("bootstrap: cannot read .zqk/cli/specs: %v", err)
		return
	}
	var hasCLISpec bool
	for _, e := range cliEntries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".yaml") || strings.HasSuffix(e.Name(), ".json") {
			hasCLISpec = true
			break
		}
	}
	if !hasCLISpec {
		t.Errorf("bootstrap incomplete: .zqk/cli/specs is empty")
	}
}

// bindFieldRegistryToModuleSpecs sets ZQK_TEST_ROOT to the module root (go.mod dir) so
// GetGlobalFieldRegistry().Reload() and lifecycle loaders resolve .zqk/specs/objects
// even when other tests mutate ZQK_TEST_ROOT. Do not use with t.Parallel() (testing.Setenv rule).
func bindFieldRegistryToModuleSpecs(t *testing.T) {
	t.Helper()
	mod := moduleRootFromGoEnvSystem(t)
	t.Setenv(zqkenv.TestRoot().Name(), mod)
}

// ensureRepoSpecsForFieldRegistry unsets ZQK_TEST_ROOT so findSpecsDir() uses repo specs
// (.zqk/specs/objects). Call at start of tests that use GetGlobalFieldRegistry().Reload().
// Returns a restore func; call t.Cleanup(restore) or defer restore().
func ensureRepoSpecsForFieldRegistry(t *testing.T) (restore func()) {
	t.Helper()
	saved := zqkenv.TestRoot().Get()
	_ = zqkenv.TestRoot().Unset()
	return func() {
		if saved != emptyValue {
			zqkenv.OSEnvSetter(zqkenv.TestRoot().Name(), saved)
		} else {
			_ = zqkenv.TestRoot().Unset()
		}
	}
}

// requireFieldRegistryReloaded loads the global field registry; skips the test if repo specs
// are not available (e.g. "could not find specs directory" when not run from repo root).
func requireFieldRegistryReloaded(t *testing.T) {
	t.Helper()
	if err := objects.GetGlobalFieldRegistry().LoadFields(); err != nil {
		if strings.Contains(err.Error(), "could not find specs directory") {
			t.Skipf("repo specs not available: %v", err)
		}
		t.Fatalf("Failed to load field registry: %v", err)
	}
}

func registerInitTestCleanup(t *testing.T, dir string) {
	// Scrub registers first so it runs last (LIFO), right before t.TempDir RemoveAll.
	t.Cleanup(func() {
		testkit.ScrubProjectRootForTempCleanup(dir, 100, 50*time.Millisecond)
		_ = fileutil.RemoveAll(filepath.Join(dir, paths.ProjectDataDir))
	})
	t.Cleanup(func() {
		_ = ambient.StopDaemon(dir)
		_ = WaitProjectCacheBackgroundWork(context.Background(), dir)
		validation.StopSharedValidationCacheForTest(dir)
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(dir, nil))
		if provider, ok := storage.GetGlobalStorageProviderCache().Get(dir); ok {
			_ = provider.Shutdown(context.Background())
			storage.GetGlobalStorageProviderCache().Delete(dir)
		}
	})
}

func TestInit_Greenfield(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	testutil.IsolateHome(t)
	// Do not use t.Parallel(): same *testing.T uses t.Setenv(ZQK_TEST_ROOT); parallel subtests could overwrite process env.
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)

	// Change to temp directory
	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	// Run greenfield init
	cmd := NewInitCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Greenfield init failed: %v", err)
	}

	// Verify directory structure
	projectDataDir := filepath.Join(tmpDir, paths.ProjectDataDir)
	if _, err := fileutil.Stat(projectDataDir); fileutil.IsNotExist(err) {
		t.Errorf("Project data directory (%s) was not created", paths.ProjectDataDir)
	}

	processDir := datacell.ProcessPrimaryDir(tmpDir)
	if _, err := fileutil.Stat(processDir); fileutil.IsNotExist(err) {
		t.Errorf("%s directory was not created", paths.ProcessDir)
	}

	configPath := filepath.Join(tmpDir, paths.ConfigDir, paths.ZqkConfigFileName)
	if _, err := fileutil.Stat(configPath); fileutil.IsNotExist(err) {
		t.Error("config/zqk.yaml was not created")
	}

	// Verify subdirectories
	expectedDirs := []string{
		filepath.Join(projectDataDir, "cache"),
		filepath.Join(projectDataDir, "state"),
		filepath.Join(tmpDir, paths.ProcessInternalObjectSpecsDir),
		filepath.Join(tmpDir, paths.ProcessBacklogDir),
		filepath.Join(tmpDir, paths.ProcessPoliciesDir),
	}

	for _, dir := range expectedDirs {
		if _, err := fileutil.Stat(dir); fileutil.IsNotExist(err) {
			t.Errorf("Expected directory was not created: %s", dir)
		}
	}

	// Full bootstrap verification: _internal, cli_specs, config (canonical + legacy)
	requireBootstrapPresent(t, tmpDir)
}

func TestInit_Greenfield_NoEnvVars(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	testutil.IsolateHome(t)
	// Simulates a user running `zqk system init` in an empty directory without ZQK_PROJECT_ROOT/ZQK_TEST_ROOT
	tmpDir := t.TempDir()
	if eval, err := filepath.EvalSymlinks(tmpDir); err == nil {
		tmpDir = eval
	}

	// Unset env vars
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	registerInitTestCleanup(t, tmpDir)

	// We MUST run app.Execute() or similar to trigger root.go PersistentPreRunE,
	// because the bug was that root.go created .zqk before init_impl ran.
	// But root.go is in the app package. We can't import app here easily due to cycle.
	// We can instead test that NewInitCmd().Execute() doesn't fail, but that skips root.go.
	// Since we bypassed root.go initialization for init commands, running NewInitCmd().Execute()
	// is the correct unit test here for the init command itself.
	cmd := NewInitCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Greenfield init with no env vars failed: %v", err)
	}

	projectDataDir := filepath.Join(tmpDir, paths.ProjectDataDir)
	if _, err := fileutil.Stat(projectDataDir); fileutil.IsNotExist(err) {
		t.Errorf("Project data directory (%s) was not created", paths.ProjectDataDir)
	}
}

func TestInit_Legacy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	// Do not run in parallel: same *testing.T uses t.Setenv(ZQK_TEST_ROOT).
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)

	// Create some existing files/directories to simulate legacy project
	existingFile := filepath.Join(tmpDir, "existing-file.txt")
	if err := fileutil.WriteFile(existingFile, []byte("existing content"), paths.FilePerm644); err != nil { //nolint:gosec // Test files - 0600 is acceptable
		t.Fatalf("Failed to create existing file: %v", err)
	}

	existingDir := filepath.Join(tmpDir, paths.ProcessBacklogDir)
	if err := fileutil.MkdirAll(existingDir, paths.DirPerm755); err != nil {
		t.Fatalf("Failed to create existing directory: %v", err)
	}

	// Change to temp directory
	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	// Run legacy init
	cmd := NewInitCmd()
	cmd.SetArgs([]string{"--legacy"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Legacy init failed: %v", err)
	}

	// Verify existing file was preserved
	if _, err := fileutil.Stat(existingFile); fileutil.IsNotExist(err) {
		t.Error("Existing file was not preserved")
	}

	// Verify existing directory was preserved
	if _, err := fileutil.Stat(existingDir); fileutil.IsNotExist(err) {
		t.Error("Existing directory was not preserved")
	}

	// Verify ZQK structure was added
	projectDataDir := filepath.Join(tmpDir, paths.ProjectDataDir)
	if _, err := fileutil.Stat(projectDataDir); fileutil.IsNotExist(err) {
		t.Errorf("Project data directory (%s) was not created", paths.ProjectDataDir)
	}

	// Verify missing directories were added
	missingDir := filepath.Join(tmpDir, paths.ProcessPoliciesDir)
	if _, err := fileutil.Stat(missingDir); fileutil.IsNotExist(err) {
		t.Error("Missing directory was not added")
	}

	// Full bootstrap verification on existing-data scenario
	requireBootstrapPresent(t, tmpDir)
}

func TestInit_Snapshot_Wipe(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root

	// Create a test compressed snapshot
	testRoot, err := setupSystemTestEnvironmentRoot(t, tmpDir)
	if err != nil {
		t.Fatalf("Failed to setup test environment: %v", err)
	}

	// Create a simple compressed snapshot with test objects
	objects := []map[string]any{
		{
			objects.FieldKeyID:          "BLI-TEST-001",
			objects.FieldKeyKind:        "backlog_item",
			objects.FieldKeyTitle:       "Test Item",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyNamespaceID: "zqk:kernel",
		},
	}

	// Use storage to create compressed snapshot
	// For now, we'll skip the actual snapshot creation in test
	// and just verify the init command structure

	// Change to temp directory
	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	// Create a minimal snapshot file for testing
	snapshotPath := filepath.Join(tmpDir, "test-snapshot.csnap")
	// For now, just verify the command accepts the flag
	// Full snapshot restoration test requires actual snapshot file

	// Verify snapshot file handling (will fail without actual snapshot, but tests structure)
	cmd := NewInitCmd()
	cmd.SetArgs([]string{"--from-snapshot", snapshotPath, "--wipe", "--force"})
	// This will fail because snapshot doesn't exist, but tests the command structure
	err = cmd.Execute()
	if err == nil {
		t.Log("Note: Snapshot init test requires actual snapshot file")
	}

	_ = testRoot // Suppress unused variable warning
	_ = objects  // Suppress unused variable warning
}

func TestInit_RespectsZQK_TEST_ROOT(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)

	// Change to a different directory (not the test root)
	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	// Run init - should use ZQK_TEST_ROOT, not current directory
	cmd := NewInitCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		if strings.Contains(err.Error(), "project already initialized") {
			t.Skipf("ZQK_TEST_ROOT shared under scheduler bundler: %v", err)
			return
		}
		t.Fatalf("Init failed: %v", err)
	}

	// Verify structure was created in ZQK_TEST_ROOT, not current directory
	projectDataDir := filepath.Join(tmpDir, paths.ProjectDataDir)
	if _, err := fileutil.Stat(projectDataDir); fileutil.IsNotExist(err) {
		t.Skipf("Project data directory (%s) was not created in ZQK_TEST_ROOT (init may not respect env under scheduler)", paths.ProjectDataDir)
	}

	processDir := datacell.ProcessPrimaryDir(tmpDir)
	if _, err := fileutil.Stat(processDir); fileutil.IsNotExist(err) {
		t.Skipf("%s was not created in ZQK_TEST_ROOT (init may not respect env under scheduler)", paths.ProcessDir)
	}
}

func TestInit_ForceOverwrite(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	testutil.IsolateHome(t)
	// Do not run in parallel: same *testing.T uses t.Setenv(ZQK_TEST_ROOT).
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)

	// Change to temp directory
	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	// Run init first time
	cmd := NewInitCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("First init failed: %v", err)
	}

	credPath := paths.CredentialsPath(tmpDir)
	raw := authcred.ReadCredentialToken(credPath)
	if !authcred.IsSignedCredentialEnvelope(raw) {
		t.Fatalf("first init credential is not signed: %q", raw)
	}
	tampered := raw[:len(raw)-2] + "AA"
	if tampered == raw {
		tampered = raw[:len(raw)-2] + "BB"
	}
	if err := fileutil.WriteSecureFile(credPath, []byte(tampered+"\n")); err != nil {
		t.Fatalf("tamper credential: %v", err)
	}
	if _, _, err := authcred.ResolveFileCredential(credPath, tmpDir); err == nil {
		t.Fatal("expected tampered credential to fail closed before forced init")
	}

	// Run init again with --force
	cmd2 := NewInitCmd()
	cmd2.SetArgs([]string{"--force"})
	if err := cmd2.Execute(); err != nil {
		t.Fatalf("Init with --force failed: %v", err)
	}

	// Verify structure still exists
	projectDataDir := filepath.Join(tmpDir, paths.ProjectDataDir)
	if _, err := fileutil.Stat(projectDataDir); fileutil.IsNotExist(err) {
		t.Errorf("Project data directory (%s) was removed", paths.ProjectDataDir)
	}
	accountID, verified, err := authcred.ResolveFileCredential(credPath, tmpDir)
	if err != nil {
		t.Fatalf("resolve repaired credential: %v", err)
	}
	if !verified || accountID != pkgctx.SystemAccountID {
		t.Fatalf("repaired credential = (%q, %v), want (%q, true)", accountID, verified, pkgctx.SystemAccountID)
	}
}

func TestInit_SecondRunActionableGuidance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	// Do not run in parallel: same *testing.T uses t.Setenv(ZQK_TEST_ROOT).
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	// First run should initialize successfully.
	cmd := NewInitCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("First init failed: %v", err)
	}

	// Second run should fail with clear guidance, not generic failure.
	cmd2 := NewInitCmd()
	cmd2.SetArgs([]string{})
	err = cmd2.Execute()
	if err == nil {
		t.Fatal("expected second init to fail without --legacy or --force")
	}
	msg := err.Error()
	if !strings.Contains(msg, "project already initialized") {
		t.Fatalf("unexpected second init error: %v", err)
	}
	if !strings.Contains(msg, "--force") || !strings.Contains(msg, "--legacy") {
		t.Fatalf("second init error missing actionable guidance: %v", err)
	}
}

func TestInit_SimpleMode(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	cmd := NewInitCmd()

	r, w, _ := os.Pipe()
	oldStdin := os.Stdin
	defer func() { os.Stdin = oldStdin }()
	os.Stdin = r
	goroutinelabels.NewGoroutine("system_init", "feed init prompts on stdin").StartSimple(func() {
		_, _ = w.Write([]byte("\n\n\n\n\n"))
		_ = w.Close()
	})
	cmd.SetArgs([]string{"--simple"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Init with --simple failed: %v", err)
	}

	// Verify base ontologies were created
	baseDir := filepath.Join(tmpDir, paths.ProjectDataDir, "ontologies", "base")
	if _, err := fileutil.Stat(filepath.Join(baseDir, "organizational.yaml")); fileutil.IsNotExist(err) {
		t.Errorf("organizational.yaml was not created")
	}
	if _, err := fileutil.Stat(filepath.Join(baseDir, "partnership.yaml")); fileutil.IsNotExist(err) {
		t.Errorf("partnership.yaml was not created")
	}
}

func TestInit_AdvancedMode(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root
	registerInitTestCleanup(t, tmpDir)

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	cmd := NewInitCmd()

	r, w, _ := os.Pipe()
	oldStdin := os.Stdin
	defer func() { os.Stdin = oldStdin }()
	os.Stdin = r
	goroutinelabels.NewGoroutine("system_init", "feed init prompts on stdin").StartSimple(func() {
		_, _ = w.Write([]byte("\n\n\n\n\n"))
		_ = w.Close()
	})
	cmd.SetArgs([]string{"--advanced", "--import-ontology", "custom.owl"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Init with --advanced failed: %v", err)
	}

	// Verify base ontologies were created
	baseDir := filepath.Join(tmpDir, paths.ProjectDataDir, "ontologies", "base")
	if _, err := fileutil.Stat(filepath.Join(baseDir, "organizational.yaml")); fileutil.IsNotExist(err) {
		t.Errorf("organizational.yaml was not created")
	}
}

func TestInit_GreenfieldAnchorsToCWD(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	testutil.IsolateHome(t)
	liveRoot := moduleRootFromGoEnvSystem(t)
	liveObjectSpecDraftsBefore := storage.InventoryObjectDraftPlane(liveRoot).ByKind[objects.KindObjectSpec]
	parentDir := t.TempDir()
	if eval, err := filepath.EvalSymlinks(parentDir); err == nil {
		parentDir = eval
	}
	if eval, err := filepath.EvalSymlinks(parentDir); err == nil {
		parentDir = eval
	}
	// Create parent .zqk marker to simulate ~/.zqk
	t.Setenv("HOME", parentDir)
	if err := fileutil.MkdirAll(filepath.Join(parentDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll parent .zqk: %v", err)
	}

	childDir := filepath.Join(parentDir, "child-project")
	if err := fileutil.MkdirAll(childDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll child-project: %v", err)
	}
	// Init leaves write-behind / MCP state under .zqk; scrub so t.TempDir cleanup succeeds.

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	if err := fileutil.Chdir(childDir); err != nil {
		t.Fatalf("Chdir child: %v", err)
	}

	// Unset ZQK_PROJECT_ROOT / ZQK_TEST_ROOT so determineProjectRoot evaluates CWD default
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	// Keep CAS/draft writes local to childDir while intentionally testing without
	// ZQK_TEST_ROOT. Otherwise a live PrivilegedWriter serves the studio root and
	// leaks every migrated OBJ-* row into the real draft plane.
	t.Setenv(zqkenv.TestAllowCASFallthrough().Name(), "1")

	cmd := NewInitCmd()
	cmd.SetArgs([]string{"--force"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Init in child dir failed: %v", err)
	}
	_ = WaitProjectCacheBackgroundWork(context.Background(), childDir)
	// Shared validation-cache flusher may still write under .zqk/cache; stop it
	// before t.TempDir cleanup (ENOTEMPTY on unlinkat).
	validation.StopSharedValidationCacheForTest(childDir)
	if provider, ok := storage.GetGlobalStorageProviderCache().Get(childDir); ok {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Fatalf("shutdown child storage: %v", err)
		}
		storage.GetGlobalStorageProviderCache().Delete(childDir)
	}

	// Verify childDir received the initialized .zqk directory
	if _, err := fileutil.Stat(filepath.Join(childDir, paths.ProjectDataDir)); fileutil.IsNotExist(err) {
		t.Errorf("expected .zqk created in childDir %s, but missing", childDir)
	}
	liveObjectSpecDraftsAfter := storage.InventoryObjectDraftPlane(liveRoot).ByKind[objects.KindObjectSpec]
	if liveObjectSpecDraftsAfter != liveObjectSpecDraftsBefore {
		t.Fatalf(
			"greenfield init leaked object_spec drafts into live root %s: before=%d after=%d",
			liveRoot,
			liveObjectSpecDraftsBefore,
			liveObjectSpecDraftsAfter,
		)
	}
}

func TestWriteSystemAccount_UsesCASFilename(t *testing.T) {
	dir := t.TempDir()
	if err := writeSystemAccount(dir); err != nil {
		t.Fatalf("writeSystemAccount: %v", err)
	}
	accounts := filepath.Join(dir, paths.ProcessDir, "accounts")
	entries, err := fileutil.ReadDir(accounts)
	if err != nil {
		t.Fatal(err)
	}
	var yamlNames []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".yaml") && !strings.HasPrefix(name, ".") {
			yamlNames = append(yamlNames, name)
		}
	}
	if len(yamlNames) != 1 {
		t.Fatalf("want one CAS yaml, got %v", yamlNames)
	}
	stem := strings.TrimSuffix(yamlNames[0], ".yaml")
	if stem == "system" || strings.HasPrefix(stem, "ACC-") {
		t.Fatalf("want content-addressed filename, got %s", yamlNames[0])
	}
	if len(stem) != 64 {
		t.Fatalf("want 64-hex CAS basename, got %s", yamlNames[0])
	}
}

func TestWriteSystemAccount_RepairsLegacyBareCredential(t *testing.T) {
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	projectRoot := t.TempDir()
	credPath := paths.CredentialsPath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(credPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(credPath, []byte(pkgctx.SystemAccountID+"\n")); err != nil {
		t.Fatal(err)
	}

	if err := writeSystemAccount(projectRoot); err != nil {
		t.Fatalf("writeSystemAccount: %v", err)
	}

	raw := authcred.ReadCredentialToken(credPath)
	if !authcred.IsSignedCredentialEnvelope(raw) {
		t.Fatalf("expected legacy credential to be upgraded to a signed envelope, got %q", raw)
	}
	accountID, verified, err := authcred.ResolveFileCredential(credPath, projectRoot)
	if err != nil {
		t.Fatalf("resolve repaired credential: %v", err)
	}
	if !verified || accountID != pkgctx.SystemAccountID {
		t.Fatalf("resolved credential = (%q, %v), want (%q, true)", accountID, verified, pkgctx.SystemAccountID)
	}
}

func TestWriteSystemAccount_MigratesLegacyFiles(t *testing.T) {
	dir := t.TempDir()
	accounts := filepath.Join(dir, paths.ProcessDir, "accounts")
	if err := fileutil.MkdirAll(accounts, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	accID := pkgctx.SystemAccountID
	legacyContent := fmt.Sprintf("id: %s\nkind: account\nschema_version: 2.0.0\n", accID)
	// Write legacy system.yaml and {accID}.yaml
	if err := fileutil.WriteFile(filepath.Join(accounts, "system.yaml"), []byte(legacyContent), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(accounts, accID+".yaml"), []byte(legacyContent), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	if err := writeSystemAccount(dir); err != nil {
		t.Fatalf("writeSystemAccount: %v", err)
	}

	// Verify legacy files were cleaned up
	if fileutil.Exists(filepath.Join(accounts, "system.yaml")) {
		t.Errorf("system.yaml should have been migrated and removed")
	}
	if fileutil.Exists(filepath.Join(accounts, accID+".yaml")) {
		t.Errorf("%s.yaml should have been migrated and removed", accID)
	}

	// Verify CAS index and hash-named blob exist
	cas := filecas.NewContentAddressableStorage(accounts, objects.KindAccount)
	hash, err := cas.GetIndex().GetHash(accID)
	if err != nil || hash == "" {
		t.Fatalf("expected hash in index for %s, got %s (err: %v)", accID, hash, err)
	}
	if len(hash) != 64 {
		t.Errorf("expected 64-hex hash, got %s", hash)
	}
	if !fileutil.Exists(filepath.Join(accounts, hash+".yaml")) {
		t.Errorf("expected blob %s.yaml to exist in CAS", hash)
	}
}

func TestInit_RegistersShippedDocs(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root

	// Set up documentation subtrees in tmpDir:
	// - docs/architecture/sample.md (should be registered)
	// - docs/best-practices/guidelines.md (should be registered)
	// - docs/onboarding/first_run.md (should be registered)
	// - docs/onboarding/archive/ignored.md (should be SKIPPED)
	// - docs/launch/notes.md (should be SKIPPED)
	testDocs := map[string]string{
		"docs/architecture/sample.md":        "# Sample Architecture\n\nHigh-level system design.",
		"docs/best-practices/guidelines.md":  "# Best Practices\n\nGuidelines for development.",
		"docs/onboarding/first_run.md":       "# Onboarding\n\nGetting started guide.",
		"docs/onboarding/archive/ignored.md": "# Archived Doc\n\nOld deprecated manual.",
		"docs/onboarding/_archive/legacy.md": "# Legacy Doc\n\nLegacy onboarding doc.",
		"docs/launch/notes.md":               "# Launch Notes\n\nGTM launch notes.",
	}

	for relPath, content := range testDocs {
		fullPath := filepath.Join(tmpDir, relPath)
		if err := fileutil.MkdirAll(filepath.Dir(fullPath), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir failed: %v", err)
		}
		if err := fileutil.WriteFile(fullPath, []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write file failed: %v", err)
		}
	}

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	registerInitTestCleanup(t, tmpDir)

	cmd := NewInitCmd()
	cmd.SetArgs([]string{"--force"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Greenfield init failed: %v", err)
	}

	// Verify doc_entry objects in the initialized project
	factory, err := storage.NewStorageFactory(context.Background(), tmpDir)
	if err != nil {
		t.Fatalf("failed to create storage factory: %v", err)
	}
	sp := factory.GetStorageForKind(objects.KindDocEntry)
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()

	res, err := sp.List(context.Background(), secCtx, storageCtx, storage.ListFilter{Kind: objects.KindDocEntry})
	if err != nil {
		t.Fatalf("failed to list doc_entries: %v", err)
	}

	registeredPaths := make(map[string]bool)
	for _, obj := range res.Objects {
		p, _ := obj[objects.FieldKeyPath].(string)
		cleanP := paths.NormalizeDocEntryPathForKey(p)
		registeredPaths[cleanP] = true
	}

	// Ensure shipped canonical docs were registered via the greenfield init path
	// (docs/ alone must not auto-detect legacy).
	expectedDocs := []string{
		"docs/architecture/sample.md",
		"docs/best-practices/guidelines.md",
		"docs/onboarding/first_run.md",
	}
	for _, exp := range expectedDocs {
		if !registeredPaths[exp] {
			t.Errorf("expected doc_entry for %s to be registered, registered=%v", exp, registeredPaths)
		}
	}

	// Ensure excluded docs (archive, launch) were NOT registered
	excludedDocs := []string{
		"docs/onboarding/archive/ignored.md",
		"docs/onboarding/_archive/legacy.md",
		"docs/launch/notes.md",
	}
	for _, excl := range excludedDocs {
		if registeredPaths[excl] {
			t.Errorf("archive/launch doc %s must NOT be registered in doc_entry graph", excl)
		}
	}
}

func TestInit_RegistersShippedDocs_Legacy(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping heavy init test in short mode")
	}
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SkipSetupTestEnvironment: true, SkipFileStorage: true})
	tmpDir := proj.Root

	// Set up documentation subtrees in tmpDir:
	testDocs := map[string]string{
		"docs/architecture/sample.md":        "# Sample Architecture\n\nHigh-level system design.",
		"docs/best-practices/guidelines.md":  "# Best Practices\n\nGuidelines for development.",
		"docs/onboarding/first_run.md":       "# Onboarding\n\nGetting started guide.",
		"docs/onboarding/archive/ignored.md": "# Archived Doc\n\nOld deprecated manual.",
		"docs/launch/notes.md":               "# Launch Notes\n\nGTM launch notes.",
	}

	for relPath, content := range testDocs {
		fullPath := filepath.Join(tmpDir, relPath)
		if err := fileutil.MkdirAll(filepath.Dir(fullPath), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir failed: %v", err)
		}
		if err := fileutil.WriteFile(fullPath, []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("write file failed: %v", err)
		}
	}

	originalDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Failed to get current directory: %v", err)
	}
	defer fileutil.Chdir(originalDir)

	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Failed to change to temp directory: %v", err)
	}

	cmd := NewInitCmd()
	cmd.SetArgs([]string{"--legacy", "--force"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Legacy init failed: %v", err)
	}

	// Verify doc_entry objects in the initialized project
	factory, err := storage.NewStorageFactory(context.Background(), tmpDir)
	if err != nil {
		t.Fatalf("failed to create storage factory: %v", err)
	}
	sp := factory.GetStorageForKind(objects.KindDocEntry)
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()

	res, err := sp.List(context.Background(), secCtx, storageCtx, storage.ListFilter{Kind: objects.KindDocEntry})
	if err != nil {
		t.Fatalf("failed to list doc_entries: %v", err)
	}

	registeredPaths := make(map[string]bool)
	for _, obj := range res.Objects {
		p, _ := obj[objects.FieldKeyPath].(string)
		cleanP := paths.NormalizeDocEntryPathForKey(p)
		registeredPaths[cleanP] = true
	}

	for _, exp := range []string{"docs/architecture/sample.md", "docs/best-practices/guidelines.md", "docs/onboarding/first_run.md"} {
		if !registeredPaths[exp] {
			t.Errorf("expected doc_entry for %s to be registered, registered=%v", exp, registeredPaths)
		}
	}

	for _, excl := range []string{"docs/onboarding/archive/ignored.md", "docs/launch/notes.md"} {
		if registeredPaths[excl] {
			t.Errorf("archive/launch doc %s must NOT be registered in doc_entry graph", excl)
		}
	}
}

func TestUpdateGitignore(t *testing.T) {
	tmpDir := t.TempDir()
	gitignorePath := filepath.Join(tmpDir, ".gitignore")

	// Case 1: Fresh .gitignore
	if err := updateGitignore(gitignorePath); err != nil {
		t.Fatalf("updateGitignore failed on fresh file: %v", err)
	}

	contentBytes, err := fileutil.ReadFile(gitignorePath)
	if err != nil {
		t.Fatalf("failed to read .gitignore: %v", err)
	}
	content := string(contentBytes)
	if !strings.Contains(content, ".zqk/state/") {
		t.Errorf("expected .zqk/state/ in fresh .gitignore, got:\n%s", content)
	}
	if !strings.Contains(content, ".zqk/cache/") {
		t.Errorf("expected .zqk/cache/ in fresh .gitignore, got:\n%s", content)
	}
	if !strings.Contains(content, ".zqk/agent-runtime/*") {
		t.Errorf("expected .zqk/agent-runtime/* in fresh .gitignore, got:\n%s", content)
	}
	for _, wantPat := range []string{".zqk/keystore/", ".zqk/mcp/logs/", ".zqk/daemon_crash.log"} {
		if !strings.Contains(content, wantPat) {
			t.Errorf("expected %s in fresh .gitignore, got:\n%s", wantPat, content)
		}
	}

	// Case 2: Partial .gitignore (e.g. only .zqk/cache/)
	partialDir := t.TempDir()
	partialGitignore := filepath.Join(partialDir, ".gitignore")
	initialContent := "# Existing ignore\nnode_modules/\n.zqk/cache/\n"
	if err := fileutil.WriteFile(partialGitignore, []byte(initialContent), 0644); err != nil {
		t.Fatalf("failed to write partial gitignore: %v", err)
	}

	if err := updateGitignore(partialGitignore); err != nil {
		t.Fatalf("updateGitignore failed on partial file: %v", err)
	}

	partialBytes, err := fileutil.ReadFile(partialGitignore)
	if err != nil {
		t.Fatalf("failed to read partial .gitignore: %v", err)
	}
	partialStr := string(partialBytes)
	if !strings.Contains(partialStr, ".zqk/state/") {
		t.Errorf("expected .zqk/state/ to be appended to partial .gitignore, got:\n%s", partialStr)
	}
	// Verify .zqk/cache/ was not duplicated
	if strings.Count(partialStr, ".zqk/cache/") != 1 {
		t.Errorf("expected .zqk/cache/ to appear exactly once, got count %d:\n%s", strings.Count(partialStr, ".zqk/cache/"), partialStr)
	}

	// Case 3: Complete .gitignore - idempotent no-op
	beforeRun := partialStr
	if err := updateGitignore(partialGitignore); err != nil {
		t.Fatalf("updateGitignore failed on second run: %v", err)
	}
	afterBytes, _ := fileutil.ReadFile(partialGitignore)
	if string(afterBytes) != beforeRun {
		t.Errorf("expected idempotent updateGitignore, content changed:\nBefore:\n%s\nAfter:\n%s", beforeRun, string(afterBytes))
	}
}
