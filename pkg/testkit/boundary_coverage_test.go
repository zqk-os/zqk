package testkit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type fatalCatchSentinel struct{}

type fatalCatchTB struct {
	testing.TB
	fatalMsg string
}

func (f *fatalCatchTB) Helper() {}

func (f *fatalCatchTB) Fatal(args ...any) {
	f.fatalMsg = fmt.Sprint(args...)
	panic(fatalCatchSentinel{})
}

func (f *fatalCatchTB) Fatalf(format string, args ...any) {
	f.fatalMsg = fmt.Sprintf(format, args...)
	panic(fatalCatchSentinel{})
}

func catchFatal(t *testing.T, fn func(tb testing.TB)) (msg string, panicked bool) {
	t.Helper()
	fake := &fatalCatchTB{TB: t}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(fatalCatchSentinel); ok {
				msg = fake.fatalMsg
				panicked = true
				return
			}
			panic(r)
		}
	}()
	fn(fake)
	return "", false
}

func assertFatalContains(t *testing.T, wantSubstr string, fn func(tb testing.TB)) {
	t.Helper()
	msg, ok := catchFatal(t, fn)
	require.True(t, ok, "expected Fatal containing %q", wantSubstr)
	assert.Contains(t, msg, wantSubstr)
}

func resetEnsureZqkBinaryCache(t *testing.T) {
	t.Helper()
	ensureZqkBinaryMu.Lock()
	origPath := ensureZqkBinaryPath
	origErr := ensureZqkBinaryErr
	ensureZqkBinaryPath = ""
	ensureZqkBinaryErr = nil
	ensureZqkBinaryMu.Unlock()
	t.Cleanup(func() {
		ensureZqkBinaryMu.Lock()
		ensureZqkBinaryPath = origPath
		ensureZqkBinaryErr = origErr
		ensureZqkBinaryMu.Unlock()
	})
}

func TestEnsureZqkBinaryAndSubprocessEnv_HermeticBoundaries(t *testing.T) {
	resetEnsureZqkBinaryCache(t)

	// Build a minimal hermetic cmd/zqk module inside t.TempDir() so EnsureZqkBinary exercises real build + cache hit.
	modRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(modRoot, "go.mod"), []byte("module example.com/fakezqk\n\ngo 1.24\n"), paths.FilePerm644))
	cmdDir := filepath.Join(modRoot, "cmd", "zqk")
	require.NoError(t, fileutil.MkdirAll(cmdDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cmdDir, "main.go"), []byte("package main\nfunc main() {}\n"), paths.FilePerm644))

	builtPath := EnsureZqkBinary(t, modRoot)
	assert.Equal(t, filepath.Join(modRoot, "bin", "zqk"), builtPath)
	assert.True(t, fileutil.IsRegularFile(builtPath))

	// Second invocation hits the cached executable fast path.
	cachedPath := EnsureZqkBinary(t, modRoot)
	assert.Equal(t, builtPath, cachedPath)

	// SubprocessEnvWithZqkBinary replaces existing ZQK_BIN and handles nil base env.
	envReplaced := SubprocessEnvWithZqkBinary(t, modRoot, []string{"FOO=1", "ZQK_BIN=/stale/zqk", "BAR=2"})
	assert.Contains(t, envReplaced, "FOO=1")
	assert.Contains(t, envReplaced, "BAR=2")
	assert.Contains(t, envReplaced, "ZQK_BIN="+builtPath)
	assert.NotContains(t, envReplaced, "ZQK_BIN=/stale/zqk")

	envDefault := SubprocessEnvWithZqkBinary(t, modRoot, nil)
	found := false
	for _, kv := range envDefault {
		if kv == "ZQK_BIN="+builtPath {
			found = true
			break
		}
	}
	assert.True(t, found)
}

func TestEnsureZqkBinary_FailClosedBoundaries(t *testing.T) {
	resetEnsureZqkBinaryCache(t)

	assertFatalContains(t, "moduleRoot required", func(tb testing.TB) {
		EnsureZqkBinary(tb, "")
	})
	assertFatalContains(t, "moduleRoot required", func(tb testing.TB) {
		EnsureZqkBinary(tb, ".")
	})

	// Blocking bin/ with a regular file fails EnsureDir closed.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, "bin"), []byte("blocker"), paths.FilePerm644))
	assertFatalContains(t, "ensure bin dir", func(tb testing.TB) {
		EnsureZqkBinary(tb, blockedRoot)
	})

	// Invalid Go source fails go build closed.
	brokenRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(brokenRoot, "go.mod"), []byte("module example.com/broken\n\ngo 1.24\n"), paths.FilePerm644))
	brokenCmd := filepath.Join(brokenRoot, "cmd", "zqk")
	require.NoError(t, fileutil.MkdirAll(brokenCmd, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(brokenCmd, "main.go"), []byte("package main\nfunc main( {\n"), paths.FilePerm644))
	assertFatalContains(t, "go build ./cmd/zqk", func(tb testing.TB) {
		EnsureZqkBinary(tb, brokenRoot)
	})
}

func TestTestPipelineMetricsAndHelpers_HermeticBoundaries(t *testing.T) {
	t.Parallel()

	var m noopTestPipelineMetrics
	m.RecordStage(context.Background(), "test.demo", "step1", time.Millisecond, nil)
	m.RecordStageWithBuckets(context.Background(), "test.demo", "step1", time.Millisecond, nil, map[string]string{"k": "v"})

	assert.NotEmpty(t, canonicalHarnessRoot(""))
	tmp := t.TempDir()
	assert.NotEmpty(t, canonicalHarnessRoot(tmp))
	missingChild := filepath.Join(tmp, "not-created-yet")
	assert.Equal(t, filepath.Clean(missingChild), canonicalHarnessRoot(missingChild))

	assert.GreaterOrEqual(t, ApplyHostFriendlyTestBudget(), 1)
	assert.NotEmpty(t, getPackageName())

	// EventuallyWithContext propagates condition error and context cancellation cleanly.
	boom := errors.New("poll boom")
	require.ErrorIs(t, EventuallyWithContext(context.Background(), time.Millisecond, func(context.Context) (bool, error) {
		return false, boom
	}), boom)
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	require.Error(t, EventuallyWithContext(cancelCtx, time.Millisecond, func(context.Context) (bool, error) {
		return false, nil
	}))

	called := false
	require.NoError(t, RunNamedTestSteps(context.Background(), "", NamedTestStep{
		Name: "nil-fn",
		Fn:   nil,
	}, NamedTestStep{
		Name: "mark-called",
		Fn: func() error {
			called = true
			return nil
		},
	}))
	assert.True(t, called)
	assert.True(t, strings.HasPrefix(testPipelineKindPrefix, "test."))
}

func TestResourceGuardAndCIEnv_HermeticBoundaries(t *testing.T) {
	assert.Equal(t, 1, ComputeHostFriendlyProcs(-1))
	assert.Equal(t, 1, ComputeHostFriendlyProcs(0))
	assert.Equal(t, 1, ComputeHostFriendlyProcs(1))
	assert.Equal(t, 1, ComputeHostFriendlyProcs(2))
	assert.Equal(t, 1, ComputeHostFriendlyProcs(3))
	assert.Equal(t, 3, ComputeHostFriendlyProcs(6))
	assert.Equal(t, DefaultHostFriendlyMaxProcsCap, ComputeHostFriendlyProcs(32))

	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	assert.False(t, isDedicatedCIRunner())

	t.Setenv("CI", "true")
	assert.True(t, isDedicatedCIRunner())

	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "1")
	assert.True(t, isDedicatedCIRunner())

	// Exercise ApplyHostFriendlyTestBudget branches hermetically via sync.Once reset.
	t.Setenv("CI", "")
	t.Setenv("GITHUB_ACTIONS", "")
	t.Setenv("ZQK_TEST_UNBOUNDED_RESOURCES", "1")
	hostFriendlyBudgetOnce = sync.Once{}
	assert.GreaterOrEqual(t, ApplyHostFriendlyTestBudget(), 1)

	t.Setenv("ZQK_TEST_UNBOUNDED_RESOURCES", "")
	t.Setenv("CI", "true")
	hostFriendlyBudgetOnce = sync.Once{}
	assert.GreaterOrEqual(t, ApplyHostFriendlyTestBudget(), 1)

	t.Setenv("CI", "")
	t.Setenv("GOMAXPROCS", "2")
	hostFriendlyBudgetOnce = sync.Once{}
	assert.GreaterOrEqual(t, ApplyHostFriendlyTestBudget(), 1)

	// Invalid ZQK_TEST_MAX_PROCS fails closed to host-friendly cap rather than panicking or zeroing.
	t.Setenv("GOMAXPROCS", "")
	t.Setenv(EnvTestMaxProcs, "not-a-number")
	hostFriendlyBudgetOnce = sync.Once{}
	assert.GreaterOrEqual(t, ApplyHostFriendlyTestBudget(), 1)

	t.Setenv(EnvTestMaxProcs, "0")
	hostFriendlyBudgetOnce = sync.Once{}
	assert.GreaterOrEqual(t, ApplyHostFriendlyTestBudget(), 1)

	t.Setenv(EnvTestMaxProcs, "2")
	hostFriendlyBudgetOnce = sync.Once{}
	assert.Equal(t, 2, ApplyHostFriendlyTestBudget())

	RegisterTempProjectTeardown(t, "", nil)
	RegisterTempProjectTeardown(t, t.TempDir(), nil)
}

func TestHarnessAuth_FailClosedBoundaries(t *testing.T) {
	t.Parallel()

	_, err := EnsureTestHarnessAPIKey("")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")

	_, err = EnsureTestHarnessAPIKey("   ")
	require.Error(t, err)

	// Blocked keystore parent path fails EnsureDir closed.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, ".zqk"), []byte("blocker"), paths.FilePerm644))
	_, err = EnsureTestHarnessAPIKey(blockedRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ensure keystore dir")

	// Key file path occupied by a directory fails WriteSecureFile closed.
	dirCollisionRoot := t.TempDir()
	keyPath := filepath.Join(paths.KeystoreDirPath(canonicalHarnessRoot(dirCollisionRoot)), testHarnessKeyID+testHarnessKeyFileExt)
	require.NoError(t, fileutil.MkdirAll(keyPath, paths.DirPerm755))
	_, err = EnsureTestHarnessAPIKey(dirCollisionRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write harness keystore entry")

	// SubprocessEnvWithHarnessKey fails closed on invalid testRoot without injecting an API key.
	stripped := SubprocessEnvWithHarnessKey("")
	for _, kv := range stripped {
		assert.False(t, strings.HasPrefix(kv, zqkenv.DefaultBrandKey("API_KEY")+"="))
	}
}

func TestObjectHelpersAndScheduler_FailClosedBoundaries(t *testing.T) {
	t.Parallel()

	assertFatalContains(t, "Failed to parse test object YAML", func(tb testing.TB) {
		WriteTestObject(tb, nil, ":\tinvalid: [yaml")
	})
	assertFatalContains(t, "Failed to parse test object YAML", func(tb testing.TB) {
		WriteTestObjectStandalone(tb, t.TempDir(), ":\tinvalid: [yaml")
	})

	validYAML := "id: GOAL-BOUNDARY-1\nkind: goal\ntitle: Boundary\nstatus: originated\n"
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, ".zqk"), []byte("blocker"), paths.FilePerm644))
	assertFatalContains(t, "Failed to create kind directory", func(tb testing.TB) {
		WriteTestObjectStandalone(tb, blockedRoot, validYAML)
	})

	collisionRoot := t.TempDir()
	collisionFile := filepath.Join(collisionRoot, paths.ProcessDir, "goal", "GOAL-BOUNDARY-1.yaml")
	require.NoError(t, fileutil.MkdirAll(collisionFile, paths.DirPerm755))
	assertFatalContains(t, "Failed to write test object", func(tb testing.TB) {
		WriteTestObjectStandalone(tb, collisionRoot, validYAML)
	})

	assertFatalContains(t, "CLIBinary is required", func(tb testing.TB) {
		StartBoundCLIScheduler(tb, BoundCLISchedulerOpts{ProjectRoot: t.TempDir()})
	})
	assertFatalContains(t, "ProjectRoot is required", func(tb testing.TB) {
		StartBoundCLIScheduler(tb, BoundCLISchedulerOpts{CLIBinary: "/nonexistent/zqk"})
	})
	assertFatalContains(t, "scheduler start", func(tb testing.TB) {
		StartBoundCLIScheduler(tb, BoundCLISchedulerOpts{
			CLIBinary:   filepath.Join(t.TempDir(), "missing-zqk-bin"),
			ProjectRoot: t.TempDir(),
			MaxLifetime: time.Second,
		})
	})
}

type nilCleanupStub struct{}

func (nilCleanupStub) GetTestCleanup() func() { return nil }

func TestIsolatedTempProjectAndRegister_HermeticBoundaries(t *testing.T) {
	origWD, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		if chErr := os.Chdir(origWD); chErr != nil {
			t.Errorf("restore cwd %s: %v", origWD, chErr)
		}
	})

	fakeMod := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(fakeMod, "go.mod"), []byte("module example.com/fake\n\ngo 1.24\n"), paths.FilePerm644))
	binDir := filepath.Join(fakeMod, "bin")
	require.NoError(t, fileutil.MkdirAll(binDir, paths.DirPerm755))
	fakeBin := filepath.Join(binDir, "zqk")
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\n"), paths.FilePerm755))
	require.NoError(t, os.Chdir(fakeMod))

	var boundKey, boundVal string
	bindRepositoryCLIBinary(func(k, v string) {
		boundKey, boundVal = k, v
	})
	assert.Equal(t, zqkenv.Bin().Name(), boundKey)
	assert.True(t, strings.HasSuffix(boundVal, filepath.Join("bin", "zqk")))

	noModDir := t.TempDir()
	require.NoError(t, os.Chdir(noModDir))
	called := false
	bindRepositoryCLIBinary(func(_, _ string) { called = true })
	assert.False(t, called)
	require.Error(t, seedSchemaPlaneStep(t.TempDir()).Fn())

	require.NoError(t, os.Chdir(origWD))

	stepBoom := errors.New("stage failure")
	assertFatalContains(t, "stage failure", func(tb testing.TB) {
		runIsolatedTempProjectPipeline(tb, t.TempDir(), &IsolatedTempProjectOptions{
			SkipSetupTestEnvironment: true,
			SkipFileStorage:          true,
			AppendStagesBeforeStorage: func(string) []NamedTestStep {
				return []NamedTestStep{{
					Name: "fail-stage",
					Fn:   func() error { return stepBoom },
				}}
			},
		})
	})

	RegisterStorageTestCleanup(t, "", nil)
	RegisterStorageTestCleanup(t, t.TempDir(), nilCleanupStub{})
	RegisterStorageTestCleanup(t, t.TempDir(), struct{}{})
}

func TestSignTestCaseCompletion_FailClosedBoundaries(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	err := SignTestCaseCompletion(context.Background(), "TST-MISSING-ROOT", []string{"a.txt"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not set")

	tmpRoot := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", tmpRoot)

	err = SignTestCaseCompletion(context.Background(), "TST-MISSING-ART", []string{"does-not-exist.txt"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open artifact")

	dirArt := filepath.Join(tmpRoot, "dir-artifact")
	require.NoError(t, fileutil.MkdirAll(dirArt, paths.DirPerm755))
	err = SignTestCaseCompletion(context.Background(), "TST-DIR-ART", []string{dirArt})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to hash artifact")

	validArt := filepath.Join(tmpRoot, "proof.txt")
	require.NoError(t, fileutil.WriteFile(validArt, []byte("proof-data"), paths.FilePerm644))
	err = SignTestCaseCompletion(context.Background(), "TST-NONEXISTENT-999", []string{"proof.txt"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update test_case")
}
