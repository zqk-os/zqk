package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestSchedulerHealthCheck_FormatJSONYAMLTableAndExitCodes(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{ForceRemoveRootOnCleanup: true})
	t.Cleanup(func() {
		cli.UnregisterStorageForProjectRoot(proj.Root)
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	schedDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerDir)
	require.NoError(t, fileutil.MkdirAll(schedDir, paths.DirPerm755))
	pidPath := paths.SchedulerPIDFilePath(proj.Root)
	keepAlivePath := filepath.Join(schedDir, paths.SchedulerKeepAliveFile)

	// 1. Daemon stopped with no enabled timer jobs -> exit 0, valid JSON + YAML + table stdout.
	require.NoError(t, fileutil.WriteSecureFile(pidPath, []byte("999999\n")))

	jsonOut, err := executeSchedulerCmd(t, NewHealthCheckCmd(), []string{"--format", "json"}, proj.Root)
	require.NoError(t, err)
	var healthyStopped healthCheckReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &healthyStopped))
	assert.Equal(t, "healthy", healthyStopped.Status)
	assert.True(t, healthyStopped.Healthy)
	assert.Equal(t, 0, healthyStopped.ExitCode)
	assert.False(t, healthyStopped.Alive)
	assert.Equal(t, 0, healthyStopped.EnabledTimerJobs)
	assert.Contains(t, healthyStopped.Message, "no enabled timer jobs")

	yamlOut, err := executeSchedulerCmd(t, NewHealthCheckCmd(), []string{"--format", "yaml"}, proj.Root)
	require.NoError(t, err)
	var yamlReport healthCheckReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlReport))
	assert.Equal(t, "healthy", yamlReport.Status)
	assert.True(t, yamlReport.Healthy)

	tableOut, err := executeSchedulerCmd(t, NewHealthCheckCmd(), []string{}, proj.Root)
	require.NoError(t, err)
	assert.Contains(t, tableOut, "HEALTHY:")
	assert.NotEmpty(t, tableOut)

	// 2. Daemon alive and fresh keep-alive -> exit 0, valid JSON.
	require.NoError(t, fileutil.WriteSecureFile(pidPath, []byte(fmt.Sprintf("%d", os.Getpid()))))
	require.NoError(t, fileutil.WriteSecureFile(keepAlivePath, []byte(time.Now().UTC().Format(time.RFC3339))))

	aliveOut, err := executeSchedulerCmd(t, NewHealthCheckCmd(), []string{"--format", "json"}, proj.Root)
	require.NoError(t, err)
	var aliveReport healthCheckReport
	require.NoError(t, json.Unmarshal([]byte(aliveOut), &aliveReport))
	assert.Equal(t, "healthy", aliveReport.Status)
	assert.True(t, aliveReport.Healthy)
	assert.True(t, aliveReport.Alive)
	assert.NotEmpty(t, aliveReport.LastKeepAlive)

	// 3. Enabled timer job present while daemon is stopped -> exit code 1 + parseable JSON on stdout.
	secCtx := pkgctx.NewSystemSecurityContext()
	jobObj := map[string]any{
		objects.FieldKeyID:                 "SCH-job-health-json",
		objects.FieldKeyKind:               schedulerKindJob,
		objects.FieldKeyTitle:              "Health JSON Test Job",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyEnabled:            true,
		objects.FieldKeyTriggerType:        schedulerTriggerTimer,
		objects.FieldKeyScheduleExpression: "*/5 * * * *",
	}
	require.NoError(t, proj.FileStorage.Create(context.Background(), secCtx, jobObj))
	require.NoError(t, fileutil.WriteSecureFile(pidPath, []byte("999999\n")))

	unhealthyOut, err := executeSchedulerCmd(t, NewHealthCheckCmd(), []string{"--format", "json"}, proj.Root)
	require.Error(t, err)
	var exitCoder interface{ ExitCode() int }
	require.ErrorAs(t, err, &exitCoder)
	assert.Equal(t, 1, exitCoder.ExitCode())

	var unhealthyReport healthCheckReport
	require.NoError(t, json.Unmarshal([]byte(unhealthyOut), &unhealthyReport))
	assert.Equal(t, "unhealthy", unhealthyReport.Status)
	assert.False(t, unhealthyReport.Healthy)
	assert.Equal(t, 1, unhealthyReport.ExitCode)
	assert.Equal(t, "daemon_not_running", unhealthyReport.Reason)
	assert.Equal(t, 1, unhealthyReport.EnabledTimerJobs)
	assert.NotEmpty(t, unhealthyReport.RemediationCommand)

	// 4. Storage factory error (.zqk is a regular file, not a directory) -> exit code 2 + parseable JSON.
	errRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(errRoot, paths.ProjectDataDir), []byte("not-a-dir"), paths.FilePerm600))
	t.Setenv(zqkenv.ProjectRoot().Name(), errRoot)

	errOut, err := executeSchedulerCmd(t, NewHealthCheckCmd(), []string{"--format", "json"}, errRoot)
	require.Error(t, err)
	var errExitCoder interface{ ExitCode() int }
	require.True(t, errors.As(err, &errExitCoder))
	assert.Equal(t, 2, errExitCoder.ExitCode())

	var errReport healthCheckReport
	require.NoError(t, json.Unmarshal([]byte(errOut), &errReport))
	assert.Equal(t, "error", errReport.Status)
	assert.False(t, errReport.Healthy)
	assert.Equal(t, 2, errReport.ExitCode)
}
