package scheduler

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

var errCov85SchedulerWriter = errors.New("cov85 scheduler writer closed")

type cov85FailingWriter struct{}

func (cov85FailingWriter) Write([]byte) (int, error) { return 0, errCov85SchedulerWriter }

func TestCov85ParseCallbackTestFailures_SkipsMalformedEntries(t *testing.T) {
	t.Parallel()
	var got []string
	collect := func(pkg, name string) { got = append(got, pkg+"#"+name) }

	parseCallbackTestFailures(map[string]any{objects.FieldKeyEventType: schedulerStateFailed}, "", collect)
	parseCallbackTestFailures(map[string]any{
		objects.FieldKeyEventType: schedulerStateError,
		"test_failures": []any{
			42,
			"NoDotSeparator",
			"github.com/zqk-os/zqk/pkg/storage.TestSkippedByFilter",
			"github.com/zqk-os/zqk/pkg/scheduler.TestKept",
			"./cmd/zqk/scheduler.TestAlreadyRelative",
		},
	}, "scheduler", collect)

	assert.Equal(t, []string{"./pkg/scheduler#TestKept", "./cmd/zqk/scheduler#TestAlreadyRelative"}, got)
}

func TestCov85ParseTestFailuresFilterConfig_MissingFlagsAndBadSince(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir)))
	t.Setenv(zqkenv.ProjectRoot().Name(), root)

	cfg, err := parseTestFailuresFilterConfig(nil, &cobra.Command{Use: "list"})
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), `invalid duration ""`)
}

func TestCov85ParseTestFailuresFilterConfig_ParsesSince(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir)))
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	cmd := &cobra.Command{Use: "list"}
	cmd.Flags().String("package", "", "")
	cmd.Flags().String("since", "", "")
	require.NoError(t, cmd.Flags().Set("package", "storage"))
	require.NoError(t, cmd.Flags().Set("since", "2h"))

	before := time.Now()
	cfg, err := parseTestFailuresFilterConfig(nil, cmd)
	require.NoError(t, err)
	assert.Equal(t, "storage", cfg.PackageFilter)
	assert.Equal(t, 2*time.Hour, cfg.Since)
	assert.WithinDuration(t, before.Add(-2*time.Hour), cfg.CutoffTime, time.Minute)
	assert.NotEmpty(t, cfg.ProjectRoot)
}

func TestCov85WalkLogFileLines_StatAndCutoffBranches(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("file")))
	err := walkLogFileLines(filepath.Join(blocker, "logs"), time.Time{}, []string{".log"}, func(string) {})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stat log dir")

	logs := filepath.Join(dir, "logs")
	require.NoError(t, fileutil.EnsureDir(logs))
	oldLog := filepath.Join(logs, "old.log")
	newLog := filepath.Join(logs, "new.log")
	require.NoError(t, fileutil.WriteStandardFile(oldLog, []byte("stale line\n")))
	require.NoError(t, fileutil.WriteStandardFile(newLog, []byte("  fresh line  \n\nsecond\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(logs, "skip.txt"), []byte("ignored\n")))
	past := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(oldLog, past, past))

	var lines []string
	require.NoError(t, walkLogFileLines(logs, time.Now().Add(-time.Hour), []string{".log"}, func(l string) { lines = append(lines, l) }))
	assert.Equal(t, []string{"fresh line", "second"}, lines)
}

func TestCov85ReadTestBundleHealthTailForCLI_MissingFileWriteFailure(t *testing.T) {
	t.Parallel()
	cmd := &cobra.Command{Use: "health"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), cov85FailingWriter{}))

	lines, err := readTestBundleHealthTailForCLI(cmd, t.TempDir(), 10)
	require.ErrorIs(t, err, errCov85SchedulerWriter)
	assert.Nil(t, lines)
}

func TestCov85ReadTestBundleHealthTailForCLI_MissingFileMessage(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "health"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))

	lines, err := readTestBundleHealthTailForCLI(cmd, t.TempDir(), 10)
	require.ErrorIs(t, err, errTestBundleHealthFileHandled)
	assert.Nil(t, lines)
	assert.Equal(t, msgTestBundleHealthFileMissing, buf.String())
}

func TestCov85ReadTestBundleHealthTailForCLI_ReadErrorWrapped(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(schedpkg.TestBundlesHealthFilePath(root)))

	lines, err := readTestBundleHealthTailForCLI(&cobra.Command{Use: "health"}, root, 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read health log")
	assert.Nil(t, lines)
}
