package scheduler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func setupJobControlsTestProject(t *testing.T) (string, storagepkg.ObjectStorageProvider) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)

	sp, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), proj.Root)
	require.NoError(t, err)
	return proj.Root, sp
}

func readJobEnabled(t *testing.T, sp storagepkg.ObjectStorageProvider, jobID string) bool {
	t.Helper()
	obj, err := sp.Read(context.Background(), pkgctx.NewSystemSecurityContext(), jobID)
	require.NoError(t, err)
	require.NotNil(t, obj)
	return getBool(obj, objects.FieldKeyEnabled)
}

func TestSchedulerToggleCmd_FlipsAndPersists(t *testing.T) {
	projRoot, sp := setupJobControlsTestProject(t)
	jobID := "SCH-toggle-001"
	createTestSchedulerJob(t, sp, jobID)
	require.True(t, readJobEnabled(t, sp, jobID))

	// Flip enabled -> disabled (text)
	out, err := executeSchedulerCmd(t, NewToggleCmd(), []string{jobID}, projRoot)
	require.NoError(t, err)
	assert.Contains(t, out, "Scheduler job "+jobID+": enabled -> disabled")
	assert.False(t, readJobEnabled(t, sp, jobID))

	// Flip disabled -> enabled (JSON)
	out, err = executeSchedulerCmd(t, NewToggleCmd(), []string{jobID, "--format", "json"}, projRoot)
	require.NoError(t, err)
	var res jobToggleResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.Equal(t, jobID, res.ID)
	assert.False(t, res.PreviousEnabled)
	assert.True(t, res.Enabled)
	assert.Equal(t, "disabled", res.PreviousState)
	assert.Equal(t, "enabled", res.State)
	assert.Equal(t, "disabled -> enabled", res.Transition)
	assert.True(t, res.Changed)
	assert.True(t, readJobEnabled(t, sp, jobID))

	// Explicit --disable via toggle, then --format yaml
	out, err = executeSchedulerCmd(t, NewToggleCmd(), []string{jobID, "--disable", "--format", "yaml"}, projRoot)
	require.NoError(t, err)
	assert.Contains(t, out, "transition: enabled -> disabled")
	assert.False(t, readJobEnabled(t, sp, jobID))

	// Explicit --enable via toggle
	out, err = executeSchedulerCmd(t, NewToggleCmd(), []string{jobID, "--enable"}, projRoot)
	require.NoError(t, err)
	assert.Contains(t, out, "Scheduler job "+jobID+": disabled -> enabled")
	assert.True(t, readJobEnabled(t, sp, jobID))

	// Conflicting flags
	_, err = executeSchedulerCmd(t, NewToggleCmd(), []string{jobID, "--enable", "--disable"}, projRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot specify both --enable and --disable")
}

func TestSchedulerEnableDisableCmd_ExecutionAndIdempotency(t *testing.T) {
	projRoot, sp := setupJobControlsTestProject(t)
	jobID := "SCH-ctrl-001"
	createTestSchedulerJob(t, sp, jobID)

	// Disable enabled job
	out, err := executeSchedulerCmd(t, NewDisableCmd(), []string{jobID}, projRoot)
	require.NoError(t, err)
	assert.Contains(t, out, "Scheduler job "+jobID+": enabled -> disabled")
	assert.False(t, readJobEnabled(t, sp, jobID))

	// Disable again -> unchanged
	out, err = executeSchedulerCmd(t, NewDisableCmd(), []string{jobID}, projRoot)
	require.NoError(t, err)
	assert.Contains(t, out, "Scheduler job "+jobID+": disabled -> disabled (unchanged)")
	assert.False(t, readJobEnabled(t, sp, jobID))

	// Enable disabled job (JSON)
	out, err = executeSchedulerCmd(t, NewEnableCmd(), []string{jobID, "--format", "json"}, projRoot)
	require.NoError(t, err)
	var res jobToggleResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.True(t, res.Enabled)
	assert.False(t, res.PreviousEnabled)
	assert.Equal(t, "disabled -> enabled", res.Transition)
	assert.True(t, res.Changed)
	assert.True(t, readJobEnabled(t, sp, jobID))

	// Enable again (JSON) -> unchanged
	out, err = executeSchedulerCmd(t, NewEnableCmd(), []string{jobID, "--format", "json"}, projRoot)
	require.NoError(t, err)
	res = jobToggleResult{}
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.True(t, res.Enabled)
	assert.True(t, res.PreviousEnabled)
	assert.Equal(t, "enabled -> enabled", res.Transition)
	assert.False(t, res.Changed)
}

func TestSchedulerJobControls_ErrorsAndRegistration(t *testing.T) {
	projRoot, sp := setupJobControlsTestProject(t)

	// Missing job ID
	_, err := executeSchedulerCmd(t, NewToggleCmd(), []string{"SCH-does-not-exist"}, projRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	_, err = executeSchedulerCmd(t, NewEnableCmd(), []string{"SCH-does-not-exist"}, projRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	_, err = executeSchedulerCmd(t, NewDisableCmd(), []string{"SCH-does-not-exist"}, projRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// Non-scheduler_job object
	nonJobID := "GOAL-not-a-job-001"
	err = sp.Create(context.Background(), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:        nonJobID,
		objects.FieldKeyKind:      objects.KindGoal,
		objects.FieldKeyStatus:    objects.ObjectStatusProposed,
		objects.FieldKeyTitle:     "Not a scheduler job",
		objects.FieldKeyCreatedAt: zqktime.NowRFC3339UTC(),
		objects.FieldKeyCreatedBy: "ACC-TEST",
		objects.FieldKeyUpdatedAt: zqktime.NowRFC3339UTC(),
		objects.FieldKeyUpdatedBy: "ACC-TEST",
	})
	require.NoError(t, err)

	_, err = executeSchedulerCmd(t, NewToggleCmd(), []string{nonJobID}, projRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expected scheduler_job")

	// Registered on NewSchedulerCmd()
	names := subcommandNames(NewSchedulerCmd())
	assert.True(t, names["toggle"], "toggle should be registered on scheduler command")
	assert.True(t, names["enable"], "enable should be registered on scheduler command")
	assert.True(t, names["disable"], "disable should be registered on scheduler command")
}
