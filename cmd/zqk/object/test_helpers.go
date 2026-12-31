package object

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	_ "github.com/zqk-os/zqk/pkg/specbuilder/bldr_v2" // Register spec builders (was via pkg/testing)
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// testEnvMu serializes tests that mutate process-wide env vars (notably ZQK_TEST_ROOT)
// so parallel tests don't race and load specs/lifecycles from the wrong temp root.
var testEnvMu sync.Mutex

var (
	sharedCLIBinary   string
	sharedCLIBinDir   string
	sharedCLIBuildErr error
	sharedCLIOnce     sync.Once
	prewarmOnce       sync.Once
)

// CleanupSharedCLIBinary removes the temporary directory created by getSharedCLIBinary
// when ZQK_SHARED_TEST_BIN was not supplied externally. Call from TestMain in packages
// that invoke SetupTestEnvironment so shared ~75 MB test binaries are not leaked in TMPDIR.
func CleanupSharedCLIBinary() {
	if sharedCLIBinDir != "" {
		if err := fileutil.RemoveAll(sharedCLIBinDir); err != nil {
			logging.LogSwallowedError(err)
		}
		sharedCLIBinDir = ""
	}
}

func prewarmGlobalsOnce(projectRoot string) {
	prewarmOnce.Do(func() {
		objects.PrewarmGlobalsForProjectRoot(projectRoot)
	})
}

func lookupSharedTestBinFromEnv() string {
	if envBin := zqkenv.SharedTestBin().Get(); envBin != "" {
		if _, err := fileutil.Stat(envBin); err == nil {
			return envBin
		}
	}
	return ""
}

func buildSharedCLIBinary(projectRoot string) (string, string, error) {
	tmpBinDir, err := fileutil.MkdirTemp("", "zqk-shared-bin-*")
	if err != nil {
		return "", "", fmt.Errorf("failed to create global temp dir: %w", err)
	}
	binPath := filepath.Join(tmpBinDir, "zqk-admin")
	buildCmd := execwrap.Command("go", "build", "-o", binPath, "./cmd/zqk")
	buildCmd.Dir = projectRoot
	buildCmd.Env = os.Environ()
	output, err := buildCmd.CombinedOutput()
	if err != nil {
		if rmErr := fileutil.RemoveAll(tmpBinDir); rmErr != nil {
			logging.LogSwallowedError(rmErr)
		}
		return "", "", fmt.Errorf("failed to build CLI: %v\n%s", err, string(output))
	}
	return binPath, tmpBinDir, nil
}

func getSharedCLIBinary(t *testing.T, projectRoot string) string {
	sharedCLIOnce.Do(func() {
		if envBin := lookupSharedTestBinFromEnv(); envBin != "" {
			sharedCLIBinary = envBin
			return
		}
		binPath, tmpBinDir, err := buildSharedCLIBinary(projectRoot)
		if err != nil {
			sharedCLIBuildErr = err
			return
		}
		sharedCLIBinary = binPath
		sharedCLIBinDir = tmpBinDir
	})
	if sharedCLIBuildErr != nil {
		t.Fatalf("global build failure: %v", sharedCLIBuildErr)
	}
	return sharedCLIBinary
}

// linkOrCopySharedCLIBinary places the shared CLI binary at targetPath without duplicating
// ~75 MB per temp test project: hard-links on the same filesystem (0 extra bytes, preserves
// executable basename for zqk-admin checks), falling back to copying across filesystems.
func linkOrCopySharedCLIBinary(t *testing.T, sharedBin, targetPath string) {
	t.Helper()
	if err := fileutil.Link(sharedBin, targetPath); err == nil {
		return
	}
	data, err := fileutil.ReadFile(sharedBin)
	if err != nil {
		t.Fatalf("failed to read shared CLI binary: %v", err)
	}
	if err := fileutil.WriteExecutableFile(targetPath, data); err != nil { //nolint:gosec // test binary needs execution permissions
		t.Fatalf("failed to write CLI binary to temp dir: %v", err)
	}
}

// TestEnvironment holds the test environment configuration
type TestEnvironment struct {
	TestRoot    string // The test root directory (ZQK_TEST_ROOT)
	CLIBinary   string // Path to the compiled CLI binary
	ProjectRoot string // The actual project root (for copying specs, etc.)
}

// SetupTestEnvironment creates a fully isolated test environment with:
// - Temporary directory for test data
// - ZQK_TEST_ROOT environment variable set
// - Test config initialized
// - Spec files copied
// - CLI binary built
// - Proper cleanup on test completion
func SetupTestEnvironment(t *testing.T) *TestEnvironment {
	testEnvMu.Lock()
	defer testEnvMu.Unlock()

	tmpDir, err := fileutil.MkdirTemp("", "zqk-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	isolateTestEnvVars(t, tmpDir)
	t.Cleanup(func() {
		cleanupTestEnvironmentRoot(t, tmpDir)
	})

	if _, err := setupObjectTestEnvironmentRoot(tmpDir); err != nil {
		t.Fatalf("failed to setup test environment: %v", err)
	}

	projectRoot := findProjectRoot(t)
	copyTestEnvironmentSpecs(t, projectRoot, tmpDir)
	ensureTestEnvironmentKindDirs(t, tmpDir)

	// Always build/link CLI from projectRoot. Scheduler-injected ZQK_TEST_CLI_BINARY can point at a
	// daemon binary that predates the Local CI workdir checkout (e.g. template --output - semantics).
	// draft-plane / Local CI binary-SHA parity.
	sharedBin := getSharedCLIBinary(t, projectRoot)
	cliBinary := filepath.Join(tmpDir, "zqk-admin")
	linkOrCopySharedCLIBinary(t, sharedBin, cliBinary)

	// Stream-backed kinds and segment resolution use path alias cache (prefix:streams/<kind>).
	storage.BuildPathAliasCacheForProject(tmpDir)

	// Prewarm globals once using the project root, rather than resetting/re-prewarming on every temp root.
	prewarmGlobalsOnce(projectRoot)

	return &TestEnvironment{
		TestRoot:    tmpDir,
		CLIBinary:   cliBinary,
		ProjectRoot: projectRoot,
	}
}

type testEnvOverride struct {
	envVar  zqkenv.EnvVar
	val     string
	orig    string
	hadOrig bool
}

func isolateTestEnvVars(t *testing.T, tmpDir string) {
	t.Helper()
	overrides := []testEnvOverride{
		{envVar: zqkenv.TestRoot(), val: tmpDir},
		{envVar: zqkenv.RawMockGraph(), val: "false"},
		{envVar: zqkenv.AdminMockGraph(), val: "false"},
		{envVar: zqkenv.RawGraphEnabled(), val: "false"},
		{envVar: zqkenv.AdminGraphEnabled(), val: "false"},
	}
	for i := range overrides {
		orig, had := os.LookupEnv(overrides[i].envVar.Name())
		overrides[i].orig = orig
		overrides[i].hadOrig = had
		if err := overrides[i].envVar.Set(overrides[i].val); err != nil {
			t.Fatalf("failed to set %s: %v", overrides[i].envVar.Name(), err)
		}
	}
	t.Cleanup(func() {
		for _, ov := range overrides {
			if ov.hadOrig {
				if err := ov.envVar.Set(ov.orig); err != nil {
					t.Logf("failed to restore %s: %v", ov.envVar.Name(), err)
				}
			} else if err := ov.envVar.Unset(); err != nil {
				t.Logf("failed to unset %s: %v", ov.envVar.Name(), err)
			}
		}
	})
}

func cleanupTestEnvironmentRoot(t *testing.T, tmpDir string) {
	t.Helper()
	cliBinary := zqkenv.TestCLIBinary().Get()
	if cliBinary == "" {
		cliBinary = sharedCLIBinary
	}
	if cliBinary != "" {
		stopCmd := execwrap.Command(cliBinary, "scheduler", "stop", "--force")
		zqkenv.WireExecForIsolatedProject(stopCmd, tmpDir)
		if err := stopCmd.Run(); err != nil {
			t.Logf("best-effort scheduler stop during test cleanup: %v", err)
		}
	}
	if err := testkit.RunStandardTeardown(testkit.TempProjectTeardown(tmpDir, nil)); err != nil {
		t.Logf("testkit storage teardown: %v", err)
	}
	if err := fileutil.RemoveAll(tmpDir); err != nil {
		t.Logf("failed to remove test temp dir %s: %v", tmpDir, err)
	}
}

func copyTestEnvironmentSpecs(t *testing.T, projectRoot, tmpDir string) {
	t.Helper()
	requiredDirs := []struct {
		rel   string
		label string
	}{
		{rel: paths.ProcessInternalObjectSpecsDir, label: "specs"},
		{rel: paths.ProcessInternalConfigsDir, label: "config"},
		{rel: paths.ProcessInternalLifecyclesDir, label: "lifecycle"},
	}
	for _, dir := range requiredDirs {
		targetDir := filepath.Join(tmpDir, dir.rel)
		if err := fileutil.EnsureDir(targetDir); err != nil {
			t.Fatalf("failed to create %s dir: %v", dir.label, err)
		}
		if err := copySpecFiles(filepath.Join(projectRoot, dir.rel), targetDir); err != nil {
			t.Fatalf("failed to copy %s files: %v", dir.label, err)
		}
	}

	specsDir := filepath.Join(tmpDir, paths.ProcessInternalObjectSpecsDir)
	lifecyclesDir := filepath.Join(tmpDir, paths.ProcessInternalLifecyclesDir)
	copyOptionalSpecDir(t, filepath.Join(projectRoot, paths.ProjectDataDir, "specs", "lifecycles"), lifecyclesDir)

	packsDir := filepath.Join(projectRoot, "packs")
	if packEntries, err := fileutil.ReadDir(packsDir); err == nil {
		for _, pe := range packEntries {
			if pe.IsDir() {
				copyOptionalSpecDir(t, filepath.Join(packsDir, pe.Name(), "lifecycles"), lifecyclesDir)
				copyOptionalSpecDir(t, filepath.Join(packsDir, pe.Name(), "specs"), specsDir)
			}
		}
	}

	sourceCLISpecs := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CLISpecsDir)
	targetCLISpecs := filepath.Join(tmpDir, paths.ProjectDataDir, paths.CLISpecsDir)
	if err := copyCliSpecsTree(sourceCLISpecs, targetCLISpecs); err != nil {
		t.Fatalf("failed to copy CLI specs tree: %v", err)
	}

	sourceProcessInternalDir := filepath.Join(projectRoot, paths.ProcessInternalDir)
	targetProcessInternalDir := filepath.Join(tmpDir, paths.ProcessInternalDir)
	copyOptionalSpecDir(t, sourceProcessInternalDir, targetProcessInternalDir)

	sourceSpecIndex := filepath.Join(sourceProcessInternalDir, "spec_index.json")
	targetSpecIndex := filepath.Join(targetProcessInternalDir, "spec_index.json")
	if data, err := fileutil.ReadFile(sourceSpecIndex); err == nil {
		if ensureErr := fileutil.EnsureDir(targetProcessInternalDir); ensureErr != nil {
			t.Logf("failed to ensure process internal dir: %v", ensureErr)
		} else if writeErr := fileutil.WriteStandardFile(targetSpecIndex, data); writeErr != nil {
			t.Logf("failed to write spec_index.json: %v", writeErr)
		}
	}
}

func copyOptionalSpecDir(t *testing.T, sourceDir, targetDir string) {
	t.Helper()
	if err := copySpecFiles(sourceDir, targetDir); err != nil {
		t.Logf("optional spec copy from %s failed: %v", sourceDir, err)
	}
}

func ensureTestEnvironmentKindDirs(t *testing.T, tmpDir string) {
	t.Helper()
	fieldRegistry := objects.GetGlobalFieldRegistry()
	if err := fieldRegistry.LoadFields(); err != nil {
		t.Logf("best-effort field registry load: %v", err)
	}
	if kinds, err := fieldRegistry.GetAllKinds(); err == nil {
		for _, kind := range kinds {
			dirName := objects.GetDirectoryFromKind(kind)
			if dirName != "" {
				kindDir := datacell.CellCASPrimaryDir(tmpDir, dirName)
				if err := fileutil.EnsureDir(kindDir); err != nil {
					t.Fatalf("failed to create kind dir %s for kind %s: %v", kindDir, kind, err)
				}
			}
		}
		return
	}

	if err := createLegacyKindDirs(tmpDir); err != nil {
		t.Fatalf("%v", err)
	}
}

func createLegacyKindDirs(tmpDir string) error {
	legacyDirs := []string{
		"backlog", "goals", "milestones", "workstreams", "priority_plans",
		objects.KindCriteria, "requirements", "components", "accounts", "decisions",
		"audit", "change_journal", "metrics", "kind_synonyms", "code_references",
		"command_metrics", "context_refresh_policies", "corporate_initiatives",
		"displays", "doc_entries", "extensible_objects", "integrity_manifests",
		"metadata_packages", "personas", "releases", "resolvers", "risk_blockers",
		"roles", "rollback_reports", "rules", "scenarios", "scheduler_jobs",
		"templates", "questions", "technical_debt", "field_registry",
	}
	for _, dirName := range legacyDirs {
		kindDir := datacell.CellCASPrimaryDir(tmpDir, dirName)
		if err := fileutil.EnsureDir(kindDir); err != nil {
			return fmt.Errorf("failed to create legacy kind dir %s: %w", kindDir, err)
		}
	}
	return nil
}

// GetTestRoot returns the test root directory, ensuring it's set
func (te *TestEnvironment) GetTestRoot() string {
	if te.TestRoot == emptyValue {
		panic("TestEnvironment not properly initialized")
	}
	return te.TestRoot
}

// CreateCLICommand creates an exec.Cmd with the correct environment variables set
// and working directory so the CLI resolves the isolated test root (not the host cwd).
func (te *TestEnvironment) CreateCLICommand(args ...string) *exec.Cmd {
	hasAllowDegraded := false
	for _, arg := range args {
		if arg == "--allow-degraded" {
			hasAllowDegraded = true
			break
		}
	}
	if !hasAllowDegraded {
		isSchedulerOrHelp := false
		if len(args) > 0 {
			first := args[0]
			if first == "scheduler" || first == "version" || first == "help" || first == "new" || first == "workflow" {
				isSchedulerOrHelp = true
			}
		}
		if !isSchedulerOrHelp {
			args = append(args, "--allow-degraded")
		}
	}
	//nolint:gosec // G204: Test helper - CLI binary path is controlled, args are test inputs
	cmd := execwrap.Command(te.CLIBinary, args...)
	// Isolating paths is not enough to isolate identity: WireExecForIsolatedProject passes HOME
	// through, so a child with no explicit key falls back to $HOME/.zqk/credentials and authenticates
	// as whichever developer is logged in, then fails resolving that session id against the
	// empty temp store. EnvWithTestRoot delegates to testkit.SubprocessEnvWithHarnessKey to mint
	// an ephemeral keystore-backed API key in te.TestRoot and strip bypass/session overrides.
	zqkenv.WireExecForIsolatedProject(cmd, te.TestRoot)
	cmd.Env = EnvWithTestRoot(te.TestRoot)
	return cmd
}

// EnvWithTestRoot returns an isolated subprocess environment rooted at testRoot with an
// ephemeral keystore-backed harness API key via [testkit.SubprocessEnvWithHarnessKey].
// Use this for any exec.Cmd that invokes the CLI so parallel tests do not share the wrong root.
func EnvWithTestRoot(testRoot string) []string {
	return testkit.SubprocessEnvWithHarnessKey(testRoot)
}

// findProjectRoot finds the project root by looking for go.mod
func findProjectRoot(t *testing.T) string {
	wd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("failed to get working directory: %v", err)
	}

	dir := wd
	for {
		if _, err := fileutil.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not find project root")
		}
		dir = parent
	}
}

// copySpecFiles copies spec files from source to target directory recursively
func copySpecFiles(sourceDir, targetDir string) error {
	// Check if source directory exists
	if _, err := fileutil.Stat(sourceDir); fileutil.IsNotExist(err) {
		// If source doesn't exist, that's okay - tests might work without it
		return nil
	}

	return filepath.WalkDir(sourceDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return fileutil.EnsureDir(targetDir)
		}
		out := filepath.Join(targetDir, rel)
		if d.IsDir() {
			return fileutil.EnsureDir(out)
		}
		ext := filepath.Ext(d.Name())
		if ext != ".yaml" && ext != ".yml" && ext != ".json" {
			return nil
		}
		return copyFileToTarget(path, out)
	})
}

// copyCliSpecsTree copies the entire `.zqk/cli/specs` tree so subprocess CLIs using CommandSpecBuilder
// resolve spec_ref files under isolated test roots (same layout as repository).
func copyCliSpecsTree(srcRoot, dstRoot string) error {
	if _, err := fileutil.Stat(srcRoot); fileutil.IsNotExist(err) {
		return nil
	}

	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return fileutil.EnsureDir(dstRoot)
		}
		out := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return fileutil.EnsureDir(out)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, readlinkErr := os.Readlink(path)
			if readlinkErr == nil {
				if rmErr := fileutil.Remove(out); rmErr != nil && !fileutil.IsNotExist(rmErr) {
					return rmErr
				}
				if err := fileutil.EnsureDir(filepath.Dir(out)); err != nil {
					return err
				}
				return os.Symlink(target, out) //nolint:gosec // G122: test fixture copy helper preserving symlinks inside isolated temp directory
			}
			info, statErr := fileutil.Stat(path)
			if statErr == nil && info.IsDir() {
				return fileutil.EnsureDir(out)
			}
		}
		return copyFileToTarget(path, out)
	})
}

func copyFileToTarget(path, out string) error {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return err
	}
	if err := fileutil.EnsureDir(filepath.Dir(out)); err != nil {
		return err
	}
	return fileutil.WriteStandardFile(out, data)
}
