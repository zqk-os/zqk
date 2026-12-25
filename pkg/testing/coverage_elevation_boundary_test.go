package testing

import (
	"errors"
	"os"
	"path/filepath"
	stdtesting "testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storagetesting"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingFlushAuditBuffer struct {
	enabled bool
}

func (f *failingFlushAuditBuffer) SetEnabled(enabled bool) {
	f.enabled = enabled
}

func (f *failingFlushAuditBuffer) Flush() error {
	return errors.New("simulated flush failure")
}

type fatalSentinel struct{}

type fatalCapturingTB struct {
	stdtesting.TB
	fatalCalled bool
	fatalArgs   []any
}

func (f *fatalCapturingTB) Helper() {}

func (f *fatalCapturingTB) Fatal(args ...any) {
	f.fatalCalled = true
	f.fatalArgs = args
	panic(fatalSentinel{})
}

func runExpectingFatal(fn func(fakeT *stdtesting.T)) bool {
	fakeT := &stdtesting.T{}
	done := make(chan struct{})
	goroutinelabels.NewGoroutine("testing", "expect fatal boundary").StartSimple(func() {
		defer close(done)
		fn(fakeT)
	})
	<-done
	return fakeT.Failed()
}

func TestCoverageElevation_SnapshotRootAndMustMkdirFatal(t *stdtesting.T) {
	// 1. From filesystem root (no .zqk ancestors), SetupSnapshotTestEnvironment returns error and findOriginalProjectRoot returns "".
	t.Chdir(string(filepath.Separator))
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	helper, err := SetupSnapshotTestEnvironment(t, filepath.Join(t.TempDir(), "snap.tar"))
	require.Error(t, err)
	assert.Nil(t, helper)
	assert.Empty(t, findOriginalProjectRoot(filepath.Join(t.TempDir(), "snap.tar")))

	// 2. Inside a repo with .zqk/process (without "test-scenarios" in snapshot path), findOriginalProjectRoot finds process dir.
	fakeRepo := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(datacell.ProcessPrimaryDir(fakeRepo)))
	subDir := filepath.Join(fakeRepo, "nested", "dir")
	require.NoError(t, fileutil.EnsureDir(subDir))
	t.Chdir(subDir)
	gotRoot := findOriginalProjectRoot(filepath.Join(t.TempDir(), "other", "snap.tar"))
	assert.NotEmpty(t, gotRoot)

	// 3. MustMkdirAll invokes t.Fatal when target path is blocked by a regular file.
	blocker := filepath.Join(t.TempDir(), "file-blocker")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	tb := &fatalCapturingTB{TB: t}
	func() {
		defer func() {
			r := recover()
			if r != nil {
				_, ok := r.(fatalSentinel)
				require.True(t, ok, "unexpected panic: %v", r)
			}
		}()
		MustMkdirAll(tb, filepath.Join(blocker, "child"), paths.DirPerm755)
	}()
	assert.True(t, tb.fatalCalled)
	assert.NotEmpty(t, tb.fatalArgs)
}

func TestCoverageElevation_TestSetupOptionsAndSpecCopyBoundaries(t *stdtesting.T) {
	// 1. SetupCompleteTestEnvironment with nil options exercises DefaultTestEnvironmentOptions branch.
	factory := storagetesting.NewMockIsolationFactory().
		WithCreateFileStorage(func(string) (any, error) {
			return struct{}{}, nil
		})
	envDefault := SetupCompleteTestEnvironment(t, nil, factory)
	require.NotNil(t, envDefault)
	assert.NotEmpty(t, envDefault.TestRoot)

	// 2. DisableAuditBuffer=false with non-nil factory returns early before flushing,
	//    and CopySpecs=true with empty ProjectRoot logs warning without failing.
	opts := &TestEnvironmentOptions{
		CopySpecs:           true,
		GenerateSpecs:       false,
		DisableAuditBuffer:  false,
		ProjectRoot:         t.TempDir(),
		SkipStorageCreation: true,
	}
	envEarly := SetupCompleteTestEnvironment(t, opts, factory)
	require.NotNil(t, envEarly)
	assert.Nil(t, envEarly.Storage)

	// 3. Failing audit buffer flush logs warning cleanly.
	failBuf := &failingFlushAuditBuffer{enabled: true}
	flushFactory := storagetesting.NewMockIsolationFactory().WithAuditBuffer(failBuf)
	configureFactoryGlobalsAndBuffer(t, &TestEnvironmentOptions{DisableAuditBuffer: true}, flushFactory)
	assert.False(t, failBuf.enabled)

	// 4. provisionTestSpecs logs warning when GenerateAllSpecs fails due to a directory blocking a spec file.
	genBlockRoot := t.TempDir()
	genSpecsDir := filepath.Join(genBlockRoot, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(genSpecsDir, "goal.yaml")))
	provisionTestSpecs(t, genBlockRoot, &TestEnvironmentOptions{
		CopySpecs:     false,
		GenerateSpecs: true,
	})

	// 5. copySpecFilesToTest surfaces write error when target YAML path is an existing directory.
	srcProj := t.TempDir()
	srcSpecs := filepath.Join(srcProj, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.EnsureDir(srcSpecs))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(srcSpecs, "alpha.yaml"), []byte("kind: alpha\n")))

	dstRoot := t.TempDir()
	dstSpecs := filepath.Join(dstRoot, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(dstSpecs, "alpha.yaml")))
	err := copySpecFilesToTest(dstRoot, srcProj)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to write target file")

	// 6. copySpecFilesToTest surfaces read error when source YAML is a dangling symlink.
	badSrcProj := t.TempDir()
	badSrcSpecs := filepath.Join(badSrcProj, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.EnsureDir(badSrcSpecs))
	require.NoError(t, os.Symlink(filepath.Join(badSrcSpecs, "missing-target.yaml"), filepath.Join(badSrcSpecs, "broken.yaml")))
	err = copySpecFilesToTest(t.TempDir(), badSrcProj)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read source file")
}

func TestCoverageElevation_FatalGuardPaths(t *stdtesting.T) {
	// 1. SetupScenarioTestEnvironment fails closed on invalid traversal scenario name.
	assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
		SetupScenarioTestEnvironment(fakeT, "../escape-attempt")
	}))

	// 2. SetupScenarioTestEnvironment fails closed when scenario path is a regular file.
	projRoot := findProjectRoot()
	require.NotEmpty(t, projRoot)
	scenDir := filepath.Join(projRoot, "test-scenarios")
	existed := fileutil.Exists(scenDir)
	require.NoError(t, fileutil.EnsureDir(scenDir))
	fileScen := filepath.Join(scenDir, "not-a-dir-boundary-fixture")
	require.NoError(t, fileutil.WriteStandardFile(fileScen, []byte("file")))
	t.Cleanup(func() {
		if rmErr := fileutil.RemoveFile(fileScen); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			t.Logf("cleanup fileScen: %v", rmErr)
		}
		if !existed {
			if rmErr := fileutil.RemoveAll(scenDir); rmErr != nil {
				t.Logf("cleanup scenDir: %v", rmErr)
			}
		}
	})
	assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
		SetupScenarioTestEnvironment(fakeT, "not-a-dir-boundary-fixture")
	}))

	// 3. SetupScenarioTestEnvironment fails closed when outside any repo.
	t.Run("scenario_outside_repo", func(t *stdtesting.T) {
		t.Chdir(t.TempDir())
		assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
			SetupScenarioTestEnvironment(fakeT, "any-scenario")
		}))
	})

	// 4. provisionTestSpecs fails closed when specs directory path is blocked by a file.
	blockedSpecsRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(blockedSpecsRoot, paths.ProcessInternalDir)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(blockedSpecsRoot, paths.ProcessInternalObjectSpecsDir), []byte("blocker")))
	assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
		provisionTestSpecs(fakeT, blockedSpecsRoot, &TestEnvironmentOptions{GenerateSpecs: true})
	}))

	// 5. SetupCompleteTestEnvironment fails closed when factory is nil and SkipStorageCreation is false.
	assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
		SetupCompleteTestEnvironment(fakeT, &TestEnvironmentOptions{
			CopySpecs:           false,
			GenerateSpecs:       false,
			DisableAuditBuffer:  false,
			SkipStorageCreation: false,
		}, nil)
	}))

	// 6. SetupCompleteTestEnvironment fails closed when CreateFileStorage returns an error.
	errFactory := storagetesting.NewMockIsolationFactory().
		WithCreateFileStorage(func(string) (any, error) {
			return nil, errors.New("storage init boom")
		})
	assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
		SetupCompleteTestEnvironment(fakeT, &TestEnvironmentOptions{
			CopySpecs:           false,
			GenerateSpecs:       false,
			DisableAuditBuffer:  false,
			SkipStorageCreation: false,
		}, errFactory)
	}))
}

func TestCoverageElevation_MustBootstrapScenarioRootForCLIFatalPaths(t *stdtesting.T) {
	// 1. BootstrapTestRoot fails when scenarioRoot is a regular file.
	fileRoot := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteStandardFile(fileRoot, []byte("blocker")))
	assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
		MustBootstrapScenarioRootForCLI(fakeT, fileRoot)
	}))

	// 2. EnsureDir for id_prefixes fails when configs dir path is a regular file.
	cfgBlockRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(cfgBlockRoot, paths.ProcessInternalDir)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(cfgBlockRoot, paths.ProcessInternalConfigsDir), []byte("blocker")))
	assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
		MustBootstrapScenarioRootForCLI(fakeT, cfgBlockRoot)
	}))

	// 3. WriteSecureFile for id_prefixes fails when destination config path is an existing directory.
	dstBlockRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(dstBlockRoot, paths.ProcessInternalConfigsDir, paths.IdPrefixesConfigFile)))
	assert.True(t, runExpectingFatal(func(fakeT *stdtesting.T) {
		MustBootstrapScenarioRootForCLI(fakeT, dstBlockRoot)
	}))
}
