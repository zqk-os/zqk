package testkit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubTestObjectFileStore struct {
	root      string
	createErr error
	created   int
}

func (s *stubTestObjectFileStore) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	s.created++
	return s.createErr
}

func (s *stubTestObjectFileStore) GetProjectRoot() string { return s.root }

func runWithIsolatedT(t *testing.T, name string, timeout time.Duration, fn func(subT *testing.T)) *testing.T {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	subT := &testing.T{}
	done := make(chan struct{})
	goroutinelabels.NewGoroutine(name, "execute isolated testing.T boundary case").
		WithContext(ctx).
		StartSimple(func() {
			defer close(done)
			fn(subT)
		})

	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for isolated testing.T case %q", name)
	}
	return subT
}

func TestTestkitCoverageElevation_HarnessAuthCustomBrandAndResourceGuard(t *testing.T) {
	// Serial: temporarily adjusts process-wide brand executable name and resource-guard state.
	origExec := brand.ExecutableName()
	t.Cleanup(func() {
		brand.SetExecutableName(origExec)
	})
	brand.SetExecutableName("acme-cli")

	root := t.TempDir()
	env := SubprocessEnvWithHarnessKey(root)
	var foundBrandKey bool
	for _, kv := range env {
		if strings.HasPrefix(kv, "ACME_CLI_API_KEY=") {
			foundBrandKey = true
			break
		}
	}
	assert.True(t, foundBrandKey, "expected custom brand API key env entry for acme-cli")

	// ApplyHostFriendlyTestBudget exits early when os.Args[0] is not a Go *.test binary.
	origArgs := append([]string(nil), os.Args...)
	t.Cleanup(func() {
		os.Args = origArgs
		hostFriendlyBudgetOnce = sync.Once{}
	})
	os.Args = []string{"/usr/local/bin/zqk"}
	hostFriendlyBudgetOnce = sync.Once{}
	assert.GreaterOrEqual(t, ApplyHostFriendlyTestBudget(), 1)
}

func TestTestkitCoverageElevation_ObjectHelpersAndTimingSaveBoundaries(t *testing.T) {
	// Serial: mutates TimingJSONRelativePath during saveTimings error-path check.
	root := t.TempDir()
	validYAML := "id: GOAL-ELEV-1\nkind: goal\ntitle: Elevation\nstatus: originated\n"

	// WriteTestObject fails closed when fileStorage.Create returns an error.
	failingStore := &stubTestObjectFileStore{
		root:      root,
		createErr: errors.New("synthetic create failure"),
	}
	assertFatalContains(t, "Failed to create test object", func(tb testing.TB) {
		WriteTestObject(tb, failingStore, validYAML)
	})
	assert.Equal(t, 1, failingStore.created)

	// WriteTestObject falls back to raw kind name when objects.GetDirectoryFromKind returns empty.
	okStore := &stubTestObjectFileStore{root: root}
	unmappedYAML := "id: CUSTOM-ELEV-1\nkind: custom_unmapped_kind_elev\ntitle: Custom\nstatus: originated\n"
	outPath := WriteTestObject(t, okStore, unmappedYAML)
	assert.Equal(t, filepath.Join(root, paths.ProcessDir, "custom_unmapped_kind_elev", "CUSTOM-ELEV-1.yaml"), outPath)

	// WriteTestObjectStandalone logs registry Load error and fatals on Save error when .<kind>.hashes is a directory.
	hashCollisionRoot := t.TempDir()
	hashFileDir := filepath.Join(hashCollisionRoot, paths.ProcessDir, "goal", ".goal.hashes")
	require.NoError(t, fileutil.MkdirAll(hashFileDir, paths.DirPerm755))
	assertFatalContains(t, "Failed to save CAS registry", func(tb testing.TB) {
		WriteTestObjectStandalone(tb, hashCollisionRoot, validYAML)
	})

	// saveTimings swallows WriteSecureFile errors cleanly when TimingJSONRelativePath points to a directory.
	origTimingPath := TimingJSONRelativePath
	t.Cleanup(func() {
		TimingJSONRelativePath = origTimingPath
	})
	TimingJSONRelativePath = t.TempDir()
	saveTimings()
}

func TestTestkitCoverageElevation_EventuallyTimeoutAndRegisterStorageCleanup(t *testing.T) {
	// Isolated &testing.T{} captures Eventually's t.Fatalf call without failing the real test.
	fakeT := runWithIsolatedT(t, "testkit_eventually_timeout", 2*time.Second, func(subT *testing.T) {
		Eventually(subT, 5*time.Millisecond, time.Millisecond, func() bool {
			return false
		})
	})
	assert.True(t, fakeT.Failed(), "expected Eventually timeout to mark testing.T failed")

	// RegisterStorageTestCleanup takes the *storage.FileObjectStorage branch on an isolated temp project.
	proj := PrepareIsolatedTempProject(t, &IsolatedTempProjectOptions{
		Kind: "register-storage-cleanup",
	})
	require.NotNil(t, proj.FileStorage)
	RegisterStorageTestCleanup(t, proj.Root, proj.FileStorage)

	// runIsolatedTempProjectPipeline fails closed when FileObjectStorage initialization fails.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, ".zqk"), []byte("blocker"), paths.FilePerm644))
	assertFatalContains(t, "isolated temp project file storage", func(tb testing.TB) {
		runIsolatedTempProjectPipeline(tb, blockedRoot, &IsolatedTempProjectOptions{
			SkipSetupTestEnvironment: true,
			SkipFileStorage:          false,
		})
	})

	// SignTestCaseCompletion fails closed when storage provider resolution fails on a blocked root.
	artRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(artRoot, ".zqk"), []byte("blocker"), paths.FilePerm644))
	artFile := filepath.Join(artRoot, "evidence.txt")
	require.NoError(t, fileutil.WriteFile(artFile, []byte("ok"), paths.FilePerm644))
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", artRoot)
	signErr := SignTestCaseCompletion(context.Background(), "TST-ELEV-BLOCKED", []string{"evidence.txt"})
	require.Error(t, signErr)
	assert.Contains(t, signErr.Error(), "failed to resolve storage provider")
}

func TestTestkitCoverageElevation_StartBoundCLISchedulerWatchdogAndEnv(t *testing.T) {
	t.Parallel()

	binDir := t.TempDir()
	projRoot := t.TempDir()
	markerPath := filepath.Join(binDir, "watchdog-stop-invoked")
	fakeBin := filepath.Join(binDir, "fake-zqk-scheduler")
	script := "#!/bin/sh\nif [ \"$2\" = \"stop\" ]; then\n  printf 'stopped' > \"" + markerPath + "\"\n  exit 1\nfi\nexit 0\n"
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte(script), paths.FilePerm755))

	handle := StartBoundCLIScheduler(t, BoundCLISchedulerOpts{
		CLIBinary:   fakeBin,
		ProjectRoot: projRoot,
		Env:         append(os.Environ(), "ZQK_TEST_BOUND_SCHED_ENV=1"),
		MaxLifetime: 40 * time.Millisecond,
	})
	require.NotNil(t, handle)

	select {
	case <-handle.BoundCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bound scheduler deadline")
	}
	assert.ErrorIs(t, handle.BoundCtx.Err(), context.DeadlineExceeded)

	require.Eventually(t, func() bool {
		return fileutil.IsRegularFile(markerPath)
	}, 2*time.Second, 5*time.Millisecond, "expected watchdog to execute scheduler stop on deadline")
}

func TestTestkitCoverageElevation_PrepareGraphConnectionHermeticBoundaries(t *testing.T) {
	// Serial: sets ZQK_GRAPH_ENABLED and PATH to fake/empty docker shims for hermetic testing.
	t.Setenv("ZQK_GRAPH_ENABLED", "true")

	// Case 1: Empty PATH -> docker unavailable -> PrepareGraphConnectionForTest skips cleanly.
	t.Setenv("PATH", t.TempDir())
	skipT := runWithIsolatedT(t, "testkit_graph_no_docker", 5*time.Second, func(subT *testing.T) {
		PrepareGraphConnectionForTest(subT)
	})
	assert.True(t, skipT.Skipped(), "expected PrepareGraphConnectionForTest to skip when docker is unavailable")

	// Case 2: Fake docker reports available (info succeeds) but fails container start -> Fatalf path.
	failDockerDir := t.TempDir()
	failDockerPath := filepath.Join(failDockerDir, "docker")
	failDockerScript := "#!/bin/sh\nif [ \"$1\" = \"info\" ]; then\n  exit 0\nfi\nif [ \"$1\" = \"ps\" ]; then\n  exit 0\nfi\nexit 1\n"
	require.NoError(t, fileutil.WriteFile(failDockerPath, []byte(failDockerScript), paths.FilePerm755))
	t.Setenv("PATH", failDockerDir)

	fatalT := runWithIsolatedT(t, "testkit_graph_start_fail", 5*time.Second, func(subT *testing.T) {
		PrepareGraphConnectionForTest(subT)
	})
	assert.True(t, fatalT.Failed(), "expected PrepareGraphConnectionForTest to fail when service startup fails")

	// Case 3: Fake docker reports MemGraph container already running -> proceeds past SetupTestServices into CreatePool.
	runningDockerDir := t.TempDir()
	runningDockerPath := filepath.Join(runningDockerDir, "docker")
	runningDockerScript := "#!/bin/sh\ncase \"$1\" in\n  info) exit 0 ;;\n  ps) printf 'zqk-test-memgraph\\n'; exit 0 ;;\n  stop) exit 1 ;;\n  *) exit 0 ;;\nesac\n"
	require.NoError(t, fileutil.WriteFile(runningDockerPath, []byte(runningDockerScript), paths.FilePerm755))
	t.Setenv("PATH", runningDockerDir)

	poolT := runWithIsolatedT(t, "testkit_graph_create_pool", 10*time.Second, func(subT *testing.T) {
		pool := PrepareGraphConnectionForTest(subT)
		if pool != nil {
			if closeErr := pool.Close(); closeErr != nil {
				subT.Errorf("close pool: %v", closeErr)
			}
		}
	})
	assert.True(t, poolT.Failed() || !poolT.Skipped(), "expected CreatePool path to execute without skipping")
}

func TestTestkitCoverageElevation_RegisterAuditResetAndStandardTeardownErrorLog(t *testing.T) {
	t.Parallel()

	// Exercise RegisterAuditResetTeardown and RegisterStandardTeardown with nil storageRef.
	var nilRef *storage.FileObjectStorage
	root := t.TempDir()
	RegisterAuditResetTeardown(t, TeardownOptions{
		ProjectRoot: root,
	}, &nilRef)
	RegisterStandardTeardown(t, TeardownOptions{
		ProjectRoot: root,
	})
}
