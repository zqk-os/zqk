package object

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type plan372G05ErrWriter struct {
	err   error
	calls int
}

func (w *plan372G05ErrWriter) Write(_ []byte) (int, error) {
	w.calls++
	return 0, w.err
}

func (w *plan372G05ErrWriter) WriteString(_ string) (int, error) {
	w.calls++
	return 0, w.err
}

func TestPlan372G05Wave2LoggingAndWriters(t *testing.T) {
	wave2LogBestEffortErr(nil)
	wave2LogBestEffortErr(errors.New("best effort error"))

	var buf bytes.Buffer
	wave2Fprintf(&buf, "hello %s", "world")
	assert.Equal(t, "hello world", buf.String())

	ew := &plan372G05ErrWriter{err: errors.New("write fail")}
	wave2Fprintf(ew, "ignored %d", 1)
	assert.Equal(t, 1, ew.calls)

	buf.Reset()
	wave2WriteString(&buf, "direct")
	assert.Equal(t, "direct", buf.String())

	wave2WriteString(ew, "ignored")
	assert.Equal(t, 2, ew.calls)
}

func newPlan372G05FlagTestCmd(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Bool("bflag", false, "bool flag")
	cmd.Flags().String("sflag", "", "string flag")
	cmd.Flags().StringArray("aflag", nil, "array flag")
	require.NoError(t, cmd.Flags().Set("bflag", "true"))
	require.NoError(t, cmd.Flags().Set("sflag", "val"))
	require.NoError(t, cmd.Flags().Set("aflag", "one"))
	require.NoError(t, cmd.Flags().Set("aflag", "two"))
	return cmd
}

func TestPlan372G05Wave2FlagHelpers(t *testing.T) {
	cmd := newPlan372G05FlagTestCmd(t)
	compFn := func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	wave2RegisterFlagCompletion(cmd, "sflag", compFn)
	wave2RegisterFlagCompletion(cmd, "missing-flag", compFn)
	wave2MarkFlagRequired(cmd, "sflag")
	wave2MarkFlagRequired(cmd, "missing-flag")

	assert.False(t, wave2OptionalBoolFlag(nil, "bflag"))
	assert.False(t, wave2OptionalBoolFlag(cmd, "missing"))
	assert.False(t, wave2OptionalBoolFlag(cmd, "sflag"))
	assert.True(t, wave2OptionalBoolFlag(cmd, "bflag"))

	assert.Empty(t, wave2OptionalStringFlag(nil, "sflag"))
	assert.Empty(t, wave2OptionalStringFlag(cmd, "missing"))
	assert.Empty(t, wave2OptionalStringFlag(cmd, "bflag"))
	assert.Equal(t, "val", wave2OptionalStringFlag(cmd, "sflag"))

	assert.Nil(t, wave2OptionalStringArrayFlag(nil, "aflag"))
	assert.Nil(t, wave2OptionalStringArrayFlag(cmd, "missing"))
	assert.Nil(t, wave2OptionalStringArrayFlag(cmd, "bflag"))
	assert.Equal(t, []string{"one", "two"}, wave2OptionalStringArrayFlag(cmd, "aflag"))
}

func TestPlan372G05Wave2Heartbeat(t *testing.T) {
	stop := wave2StartActivityHeartbeat("plan372-g05-hb", "unit test heartbeat")
	require.NotNil(t, stop)
	stop()
}

func TestPlan372G05CleanupAndLinkOrCopy(t *testing.T) {
	origDir := sharedCLIBinDir
	t.Cleanup(func() { sharedCLIBinDir = origDir })

	sharedCLIBinDir = ""
	CleanupSharedCLIBinary()

	tempBinDir := t.TempDir()
	sharedCLIBinDir = tempBinDir
	CleanupSharedCLIBinary()
	assert.Empty(t, sharedCLIBinDir)
	_, statErr := fileutil.Stat(tempBinDir)
	assert.True(t, fileutil.IsNotExist(statErr))

	workDir := t.TempDir()
	src := filepath.Join(workDir, "src-bin")
	require.NoError(t, fileutil.WriteExecutableFile(src, []byte("binary-v1")))

	dstLink := filepath.Join(workDir, "dst-link")
	linkOrCopySharedCLIBinary(t, src, dstLink)
	gotLink, err := fileutil.ReadFile(dstLink)
	require.NoError(t, err)
	assert.Equal(t, "binary-v1", string(gotLink))

	dstCopy := filepath.Join(workDir, "dst-copy")
	require.NoError(t, fileutil.WriteStandardFile(dstCopy, []byte("stale")))
	linkOrCopySharedCLIBinary(t, src, dstCopy)
	gotCopy, err := fileutil.ReadFile(dstCopy)
	require.NoError(t, err)
	assert.Equal(t, "binary-v1", string(gotCopy))
}

func TestPlan372G05TestEnvironmentMethods(t *testing.T) {
	emptyEnv := &TestEnvironment{}
	var gotRoot string
	assert.Panics(t, func() { gotRoot = emptyEnv.GetTestRoot() })
	assert.Empty(t, gotRoot)

	rootDir := t.TempDir()
	te := &TestEnvironment{TestRoot: rootDir, CLIBinary: "/bin/echo"}
	assert.Equal(t, rootDir, te.GetTestRoot())

	cases := []struct {
		name         string
		args         []string
		wantDegraded bool
	}{
		{name: "empty args", args: nil, wantDegraded: true},
		{name: "regular cmd", args: []string{"list"}, wantDegraded: true},
		{name: "explicit flag", args: []string{"list", "--allow-degraded"}, wantDegraded: true},
		{name: "scheduler", args: []string{"scheduler", "status"}, wantDegraded: false},
		{name: "version", args: []string{"version"}, wantDegraded: false},
		{name: "help", args: []string{"help"}, wantDegraded: false},
		{name: "new", args: []string{"new", "goal"}, wantDegraded: false},
		{name: "workflow", args: []string{"workflow", "whats-next"}, wantDegraded: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := te.CreateCLICommand(tc.args...)
			if tc.wantDegraded {
				assert.Contains(t, cmd.Args, "--allow-degraded")
			} else {
				assert.NotContains(t, cmd.Args, "--allow-degraded")
			}
			assert.Contains(t, cmd.Env, "ZQK_TEST_ROOT="+rootDir)
		})
	}
}

func TestPlan372G05CopySpecFilesAndErrors(t *testing.T) {
	base := t.TempDir()
	require.NoError(t, copySpecFiles(filepath.Join(base, "missing"), filepath.Join(base, "out")))

	src := filepath.Join(base, "src")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(src, "nested")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(src, "a.yaml"), []byte("a: 1")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(src, "b.yml"), []byte("b: 2")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(src, "c.json"), []byte("{}")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(src, "skip.txt"), []byte("skip")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(src, "nested", "d.yaml"), []byte("d: 4")))

	dst := filepath.Join(base, "dst")
	require.NoError(t, copySpecFiles(src, dst))
	for _, rel := range []string{"a.yaml", "b.yml", "c.json", filepath.Join("nested", "d.yaml")} {
		_, err := fileutil.Stat(filepath.Join(dst, rel))
		assert.NoError(t, err)
	}
	_, skipErr := fileutil.Stat(filepath.Join(dst, "skip.txt"))
	assert.True(t, fileutil.IsNotExist(skipErr))

	assert.Error(t, copyFileToTarget(filepath.Join(base, "no-such-file"), filepath.Join(dst, "x")))
	blocker := filepath.Join(base, "blocker")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("file")))
	assert.Error(t, copyFileToTarget(filepath.Join(src, "a.yaml"), filepath.Join(blocker, "child", "a.yaml")))
}

func TestPlan372G05CopyCliSpecsTreeAndSymlinks(t *testing.T) {
	base := t.TempDir()
	require.NoError(t, copyCliSpecsTree(filepath.Join(base, "missing"), filepath.Join(base, "out")))

	src := filepath.Join(base, "cli-src")
	dst := filepath.Join(base, "cli-dst")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(src, "sub")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(src, "spec.yaml"), []byte("k: v")))
	require.NoError(t, os.Symlink("spec.yaml", filepath.Join(src, "sub", "link.yaml")))

	require.NoError(t, fileutil.EnsureDir(filepath.Join(dst, "sub")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(dst, "sub", "link.yaml"), []byte("old")))
	require.NoError(t, copyCliSpecsTree(src, dst))

	info, err := os.Lstat(filepath.Join(dst, "sub", "link.yaml"))
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&fs.ModeSymlink)

	unreadable := filepath.Join(src, "locked")
	require.NoError(t, fileutil.EnsureDir(unreadable))
	require.NoError(t, os.Chmod(unreadable, 0o000))
	t.Cleanup(func() {
		if chErr := os.Chmod(unreadable, 0o755); chErr != nil {
			t.Logf("restore chmod: %v", chErr)
		}
	})
	assert.Error(t, copyCliSpecsTree(src, dst))
	assert.Error(t, copySpecFiles(src, dst))
	copyOptionalSpecDir(t, src, dst)
}

func TestPlan372G05IsolateEnvVarsAndRootDiscovery(t *testing.T) {
	t.Setenv(zqkenv.TestRoot().Name(), "/tmp/original-root")
	tmpRoot := t.TempDir()
	t.Run("isolate", func(t *testing.T) {
		isolateTestEnvVars(t, tmpRoot)
		assert.Equal(t, tmpRoot, zqkenv.TestRoot().Get())
	})
	assert.Equal(t, "/tmp/original-root", zqkenv.TestRoot().Get())

	copyOptionalSpecDir(t, filepath.Join(tmpRoot, "missing-opt"), filepath.Join(tmpRoot, "opt-dst"))
	root := findProjectRoot(t)
	_, err := fileutil.Stat(filepath.Join(root, "go.mod"))
	assert.NoError(t, err)

	t.Setenv(zqkenv.TestCLIBinary().Name(), "/usr/bin/false")
	cleanDir := filepath.Join(tmpRoot, "clean-root")
	require.NoError(t, fileutil.EnsureDir(cleanDir))
	cleanupTestEnvironmentRoot(t, cleanDir)
	_, cleanErr := fileutil.Stat(cleanDir)
	assert.True(t, fileutil.IsNotExist(cleanErr))
}

func TestPlan372G05SharedBinLookupAndLegacyDirs(t *testing.T) {
	base := t.TempDir()
	binFile := filepath.Join(base, "zqk-shared")
	require.NoError(t, fileutil.WriteExecutableFile(binFile, []byte("bin")))

	t.Setenv(zqkenv.SharedTestBin().Name(), "")
	assert.Empty(t, lookupSharedTestBinFromEnv())

	t.Setenv(zqkenv.SharedTestBin().Name(), filepath.Join(base, "missing"))
	assert.Empty(t, lookupSharedTestBinFromEnv())

	t.Setenv(zqkenv.SharedTestBin().Name(), binFile)
	assert.Equal(t, binFile, lookupSharedTestBinFromEnv())

	legacyRoot := filepath.Join(base, "legacy")
	require.NoError(t, createLegacyKindDirs(legacyRoot))

	blockedRoot := filepath.Join(base, "blocked")
	require.NoError(t, fileutil.WriteStandardFile(blockedRoot, []byte("file")))
	assert.Error(t, createLegacyKindDirs(blockedRoot))

	_, _, buildErr := buildSharedCLIBinary(t.TempDir())
	assert.Error(t, buildErr)
}

func TestPlan372G05RemoveAndSymlinkErrorPaths(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	dst := filepath.Join(base, "dst")
	require.NoError(t, fileutil.EnsureDir(src))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(src, "a.yaml"), []byte("a: 1")))
	require.NoError(t, os.Symlink("a.yaml", filepath.Join(src, "link.yaml")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(dst, "link.yaml", "nonempty")))
	assert.Error(t, copyCliSpecsTree(src, dst))

	lockedParent := filepath.Join(base, "locked-parent")
	lockedChild := filepath.Join(lockedParent, "child")
	require.NoError(t, fileutil.EnsureDir(lockedChild))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(lockedChild, "f"), []byte("x")))
	require.NoError(t, os.Chmod(lockedChild, 0o555))
	require.NoError(t, os.Chmod(lockedParent, 0o555))
	t.Cleanup(func() {
		for _, p := range []string{lockedParent, lockedChild} {
			if err := os.Chmod(p, 0o755); err != nil {
				t.Logf("restore chmod %s: %v", p, err)
			}
		}
	})

	origDir := sharedCLIBinDir
	t.Cleanup(func() { sharedCLIBinDir = origDir })
	sharedCLIBinDir = lockedChild
	CleanupSharedCLIBinary()
	cleanupTestEnvironmentRoot(t, lockedChild)
}
