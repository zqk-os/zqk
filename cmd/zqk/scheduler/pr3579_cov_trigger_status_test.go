package scheduler

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	pr3579StoredJobID  = "SCH-PR3579-STORED"
	pr3579MissingJobID = "SCH-PR3579-MISSING"
)

var pr3579DefinitionLineRE = regexp.MustCompile(`Definition revision: [0-9a-f]{12} \(updated_at \S+Z\)\n`)

// pr3579WriteOwnPIDFile makes getSchedulerStatus report a daemon running in another process.
func pr3579WriteOwnPIDFile(t *testing.T, root string) {
	t.Helper()
	pidFile := paths.SchedulerPIDFilePath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(pidFile), paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), paths.FilePerm600))
}

// pr3579RunningInProcessScheduler registers a scheduler that reports IsRunning without starting cron.
func pr3579RunningInProcessScheduler(t *testing.T, root string) *schedulerpkg.Scheduler {
	t.Helper()
	rollbackGlobalScheduler(t)
	provider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), root)
	require.NoError(t, err)
	iface := schedulerpkg.NewSchedulerWithProjectRoot(provider, objects.GetGlobalSpecLoader(), objects.GetGlobalLifecycleLoader(), root, nil)
	sched, ok := iface.(*schedulerpkg.Scheduler)
	require.True(t, ok)
	sched.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	sched.SetRunningForTest(true)
	t.Cleanup(func() {
		sched.SetRunningForTest(false)
		sched.Stop()
	})
	return sched
}

func pr3579CapturedCmd(cliCtx *cli.Context, base *cobra.Command) (*cobra.Command, *bytes.Buffer) {
	var buf bytes.Buffer
	base.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cli.SetContext(base, cliCtx)
	return base, &buf
}

func pr3579BlockTriggerQueueDir(t *testing.T, root string) {
	t.Helper()
	queueDir := filepath.Join(root, paths.ProjectDataDir, schedulerpkg.TriggerQueueDir)
	require.NoError(t, fileutil.RemoveAll(queueDir))
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(queueDir), paths.DirPerm750))
	require.NoError(t, fileutil.WriteFile(queueDir, []byte("not a directory"), paths.FilePerm600))
}

func pr3579CreateStoredJob(t *testing.T, root string) storagepkg.ObjectStorageProvider {
	t.Helper()
	provider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), root)
	require.NoError(t, err)
	createTestSchedulerJob(t, provider, pr3579StoredJobID)
	return provider
}

func pr3579MarkOneTimeJobSpent(t *testing.T, provider storagepkg.ObjectStorageProvider) {
	t.Helper()
	require.NoError(t, provider.Update(pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), pr3579StoredJobID, map[string]any{
		objects.FieldKeyExecutionMode: "one_time",
		objects.FieldKeyLastRunAt:     "2026-12-27T09:00:00Z",
	}))
}

func TestEnqueueJobTriggerRequest_QueuedOutputNamesStoredRevision(t *testing.T) {
	testRoot, cliCtx, cmd := setupTestEnvironment(t)
	provider := pr3579CreateStoredJob(t, testRoot)
	pr3579WriteOwnPIDFile(t, testRoot)
	cmd, buf := pr3579CapturedCmd(cliCtx, cmd)

	require.NoError(t, enqueueJobTriggerRequest(cliCtx, cmd, pr3579StoredJobID, false))
	assert.Contains(t, buf.String(), "Job trigger request for "+pr3579StoredJobID+" has been queued")
	line := triggerDefinitionLine(testRoot, pr3579StoredJobID)
	assert.Regexp(t, pr3579DefinitionLineRE, line)
	assert.Contains(t, buf.String(), line, "the queued output must name the stored definition revision")
	assert.Empty(t, triggerDefinitionLine(testRoot, pr3579MissingJobID), "unknown job has no definition line")

	pr3579MarkOneTimeJobSpent(t, provider)
	assert.Empty(t, triggerDefinitionLine(testRoot, pr3579StoredJobID), "a one-time job that already ran is never dispatched again")
}

func TestEnqueueJobTriggerRequest_FailsWithoutDaemon(t *testing.T) {
	_, cliCtx, cmd := setupTestEnvironment(t)
	rollbackGlobalScheduler(t)
	schedulerpkg.RegisterGlobalScheduler(nil)

	err := enqueueJobTriggerRequest(cliCtx, cmd, pr3579StoredJobID, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scheduler daemon is not running")
}

func TestEnqueueJobTriggerRequest_QueueUnwritableReturnsError(t *testing.T) {
	testRoot, cliCtx, cmd := setupTestEnvironment(t)
	pr3579WriteOwnPIDFile(t, testRoot)
	pr3579BlockTriggerQueueDir(t, testRoot)

	err := enqueueJobTriggerRequest(cliCtx, cmd, pr3579StoredJobID, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to enqueue trigger request")
}

func TestTriggerJob_CrossProcessWithoutPreCommitFlagFails(t *testing.T) {
	testRoot, cliCtx, cmd := setupTestEnvironment(t)
	rollbackGlobalScheduler(t)
	schedulerpkg.RegisterGlobalScheduler(nil)
	pr3579WriteOwnPIDFile(t, testRoot)
	cmd, buf := pr3579CapturedCmd(cliCtx, cmd)

	err := triggerJob(cliCtx, cmd, pr3579StoredJobID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to parse 'pre-commit' flag")
	assert.Empty(t, buf.String(), "nothing may be queued when the flag cannot be read")
}

func TestTriggerJob_InProcessSchedulerReportsMissingJob(t *testing.T) {
	testRoot, cliCtx, cmd := setupTestEnvironment(t)
	pr3579RunningInProcessScheduler(t, testRoot)

	withFlag, flagOut := pr3579CapturedCmd(cliCtx, NewTriggerCmd())
	require.NoError(t, withFlag.Flags().Set(schedulerFlagPreCommit, "true"))
	err := triggerJob(cliCtx, withFlag, pr3579MissingJobID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to trigger job")
	assert.Contains(t, err.Error(), "job not found: "+pr3579MissingJobID)
	assert.NotContains(t, flagOut.String(), "has been queued", "an in-process trigger must not fall back to the queue")

	withoutFlag, plainOut := pr3579CapturedCmd(cliCtx, cmd)
	err = triggerJob(cliCtx, withoutFlag, pr3579MissingJobID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "job not found: "+pr3579MissingJobID)
	assert.NotContains(t, plainOut.String(), "has been queued")
}

func TestSchedulerStatus_InProcessSchedulerPaths(t *testing.T) {
	testRoot, cliCtx, cmd := setupTestEnvironment(t)
	sched := pr3579RunningInProcessScheduler(t, testRoot)

	status, err := getSchedulerStatus(cliCtx)
	require.NoError(t, err)
	assert.True(t, status.Running)
	assert.True(t, status.InProcess)
	assert.Zero(t, status.ProcessID)

	_, err = requireSchedulerNotRunning(cliCtx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already running in this process")

	got, _, err := getSchedulerInstance(cliCtx)
	require.NoError(t, err)
	assert.Same(t, sched, got)

	cmd, buf := pr3579CapturedCmd(cliCtx, cmd)
	require.NoError(t, showSchedulerStatus(cmd))
	assert.Contains(t, buf.String(), "Scheduler daemon: Running (in this process)")
}

func TestGetSchedulerStatus_FallsBackToContextProjectRoot(t *testing.T) {
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Chdir(string(filepath.Separator))
	root := t.TempDir()

	status, err := getSchedulerStatus(cli.ContextForProjectRoot(root))
	require.NoError(t, err)
	assert.Equal(t, root, status.ProjectRoot, "cwd outside any project must fall back to the CLI context root")
	assert.False(t, status.Running)

	status, err = getSchedulerStatus(nil)
	require.NoError(t, err)
	assert.Empty(t, status.ProjectRoot)
	assert.False(t, status.Running, "no project root means no daemon to report")
}
