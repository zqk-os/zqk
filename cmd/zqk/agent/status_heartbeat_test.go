package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAgentStatusHeartbeat_StaticFloorComplianceHelpers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	freshHB := map[string]any{"timestamp": now.Add(-2 * time.Minute).Format(time.RFC3339)}

	// Disabled CAP returns empty so callers fall back to agent tasks.
	assert.Equal(t, "", HeartbeatComplianceFromCAPStatus(capStatusPayload{
		Enabled:          false,
		HeartbeatOverdue: true,
	}))
	// Enabled + overdue always reports heartbeat_stale even with a timestamp.
	assert.Equal(t, policyHeartbeatStale, HeartbeatComplianceFromCAPStatus(capStatusPayload{
		Enabled:          true,
		HeartbeatOverdue: true,
		LastHeartbeat:    freshHB,
	}))
	// Enabled + not overdue + heartbeat timestamp reports heartbeat_ok even if scheduler flag is false.
	assert.Equal(t, policyHeartbeatOK, HeartbeatComplianceFromCAPStatus(capStatusPayload{
		Enabled:          true,
		HeartbeatOverdue: false,
		HeartbeatStale:   true,
		LastHeartbeat:    freshHB,
	}))
	// Enabled + not overdue + no timestamp + scheduler stopped reports heartbeat_stale.
	assert.Equal(t, policyHeartbeatStale, HeartbeatComplianceFromCAPStatus(capStatusPayload{
		Enabled:          true,
		HeartbeatOverdue: false,
		HeartbeatStale:   true,
		SchedulerRunning: false,
	}))
	// Enabled + not overdue + no timestamp + scheduler running reports no_activity.
	assert.Equal(t, policyNoActivity, HeartbeatComplianceFromCAPStatus(capStatusPayload{
		Enabled:          true,
		HeartbeatOverdue: false,
		HeartbeatStale:   false,
		SchedulerRunning: true,
	}))

	// pending_verification staleness boundaries.
	assert.False(t, isStalePendingVerification(objects.ObjectStatusInProgress, now.Add(-2*time.Hour), now))
	assert.False(t, isStalePendingVerification(objects.ObjectStatusPendingVerification, now.Add(-14*time.Minute), now))
	assert.True(t, isStalePendingVerification(objects.ObjectStatusPendingVerification, now.Add(-15*time.Minute), now))
	assert.True(t, isStalePendingVerification(objects.ObjectStatusPendingVerification, now.Add(-2*time.Hour), now))
	assert.True(t, isStalePendingVerification(objects.ObjectStatusPendingVerification, time.Time{}, now))
}

func runAgentStatusJSONForTest(t *testing.T, root string) (map[string]any, error) {
	t.Helper()
	cmd := NewStatusCmd()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs([]string{"--format", "json"})
	var buf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	err := cmd.Execute()
	if err != nil {
		return nil, err
	}
	var out map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &out), "raw output: %s", buf.String())
	return out, nil
}

func seedAgentTaskForHeartbeatTest(t *testing.T, store storage.ObjectStorageProvider, root, id, status string, updatedAt time.Time, includeUpdatedAt bool) {
	t.Helper()
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	personaID := "PER-HB-" + id
	persona := map[string]any{
		objects.FieldKeyID:            personaID,
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:         "HB Persona " + id,
		objects.FieldKeyName:          "HB Persona " + id,
		objects.FieldKeyRole:          "agent",
		objects.FieldKeyStatus:        objects.ObjectStatusImplemented,
	}
	storage.CreateCASVisible(t, store, ctx, sec, persona, objects.ObjectStatusImplemented)

	task := map[string]any{
		objects.FieldKeyID:                 id,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:             status,
		objects.FieldKeyTitle:              "Task " + id,
		objects.FieldKeyAssigneePersonaRef: personaID,
		objects.FieldKeyEstimatedEffort:    "1h",
	}
	if includeUpdatedAt {
		task[objects.FieldKeyUpdatedAt] = updatedAt.UTC().Format(time.RFC3339)
	}
	storage.CreateCASVisible(t, store, ctx, sec, task, status)
	flushCtx, cancel := storage.DurabilityFlushContext()
	require.NoError(t, storage.EnsureCLIObjectMutationVisibleForProvider(flushCtx, store, root, []string{objects.KindAgentTask}))
	cancel()
}

func writeCAPHeartbeatLast(t *testing.T, root string, ts time.Time) {
	t.Helper()
	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	hbPath := filepath.Join(stateDir, community.CAPHeartbeatLastFileName)
	payload := `{"timestamp":"` + ts.UTC().Format(time.RFC3339) + `","outcome":"dispatched"}` + "\n"
	require.NoError(t, fileutil.WriteFile(hbPath, []byte(payload), paths.FilePerm644))
}

func armCAPGateForHeartbeatTest(t *testing.T, store storage.ObjectStorageProvider, root string) {
	t.Helper()
	_, err := scheduler.EnsureCapHeartbeatJob(context.Background(), pkgctx.NewSystemSecurityContext(), store, root)
	require.NoError(t, err)
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:       "codex",
		AgentID:      "tpm",
		DispatchMode: "headless",
	})
	require.NoError(t, err)
}

func TestAgentStatusHeartbeat_OperationalAndNegativeBoundaries(t *testing.T) {
	oldBudget := goroutinelabels.DefaultBudget()
	t.Cleanup(func() { goroutinelabels.SetDefaultBudget(oldBudget) })
	goroutinelabels.SetDefaultBudget(nil)

	t.Run("cap_disabled_old_pending_verification_excluded_and_not_stale", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind:            "agent_status_hb_disabled",
			SeedSchemaPlane: true,
		})
		seedAgentTaskForHeartbeatTest(t, proj.FileStorage, proj.Root, "ATK-PV-OLD", objects.ObjectStatusPendingVerification, time.Now().UTC().Add(-2*time.Hour), true)

		out, err := runAgentStatusJSONForTest(t, proj.Root)
		require.NoError(t, err)
		assert.Equal(t, policyNoActivity, out["policy_compliance"])
		assert.Equal(t, heartbeatSourceTasks, out["heartbeat_source"])
		assert.Equal(t, []any{noActiveWorkersLabel}, out["active_sub_agents"])
	})

	t.Run("cap_enabled_fresh_heartbeat_overrides_old_tasks_and_filters_old_pending_verification", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind:            "agent_status_hb_cap_fresh",
			SeedSchemaPlane: true,
		})
		armCAPGateForHeartbeatTest(t, proj.FileStorage, proj.Root)
		writeCAPHeartbeatLast(t, proj.Root, time.Now().UTC().Add(-2*time.Minute))

		seedAgentTaskForHeartbeatTest(t, proj.FileStorage, proj.Root, "ATK-IP-OLD", objects.ObjectStatusInProgress, time.Now().UTC().Add(-2*time.Hour), true)
		seedAgentTaskForHeartbeatTest(t, proj.FileStorage, proj.Root, "ATK-PV-OLD2", objects.ObjectStatusPendingVerification, time.Now().UTC().Add(-2*time.Hour), true)
		seedAgentTaskForHeartbeatTest(t, proj.FileStorage, proj.Root, "ATK-PV-FRESH", objects.ObjectStatusPendingVerification, time.Now().UTC().Add(-2*time.Minute), true)

		// Verify cap status itself reports heartbeat_overdue: false.
		seedCmd := &cobra.Command{}
		cli.SetContext(seedCmd, cli.ContextForProjectRoot(proj.Root))
		proc, err := cli.NewProcessor(seedCmd)
		require.NoError(t, err)
		capPayload, err := buildCAPStatusPayload(proc.OperationContext(), proc.SecurityContext(), proc.Storage(), proj.Root)
		require.NoError(t, err)
		require.True(t, capPayload.Enabled)
		require.False(t, capPayload.HeartbeatOverdue)

		out, err := runAgentStatusJSONForTest(t, proj.Root)
		require.NoError(t, err)
		assert.Equal(t, policyHeartbeatOK, out["policy_compliance"])
		assert.Equal(t, heartbeatSourceCAP, out["heartbeat_source"])
		assert.Equal(t, false, out["cap_heartbeat_overdue"])

		active, ok := out["active_sub_agents"].([]any)
		require.True(t, ok)
		var joined string
		for _, item := range active {
			joined += item.(string) + "\n"
		}
		assert.Contains(t, joined, "ATK-IP-OLD")
		assert.Contains(t, joined, "ATK-PV-FRESH")
		assert.NotContains(t, joined, "ATK-PV-OLD2")
	})

	t.Run("cap_enabled_overdue_heartbeat_reports_stale_despite_fresh_task", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind:            "agent_status_hb_cap_overdue",
			SeedSchemaPlane: true,
		})
		armCAPGateForHeartbeatTest(t, proj.FileStorage, proj.Root)
		writeCAPHeartbeatLast(t, proj.Root, time.Now().UTC().Add(-20*time.Minute))
		seedAgentTaskForHeartbeatTest(t, proj.FileStorage, proj.Root, "ATK-IP-NEW", objects.ObjectStatusInProgress, time.Now().UTC().Add(-10*time.Second), true)

		out, err := runAgentStatusJSONForTest(t, proj.Root)
		require.NoError(t, err)
		assert.Equal(t, policyHeartbeatStale, out["policy_compliance"])
		assert.Equal(t, heartbeatSourceCAP, out["heartbeat_source"])
		assert.Equal(t, true, out["cap_heartbeat_overdue"])
	})

	t.Run("corrupt_cap_gate_fails_closed", func(t *testing.T) {
		proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
			Kind:            "agent_status_hb_corrupt_gate",
			SeedSchemaPlane: true,
		})
		gateDir := filepath.Join(proj.Root, paths.ProjectDataDir, "state")
		require.NoError(t, fileutil.MkdirAll(gateDir, paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(filepath.Join(gateDir, "cap_gate.json"), []byte("{corrupt"), paths.FilePerm644))

		_, err := runAgentStatusJSONForTest(t, proj.Root)
		require.Error(t, err)
	})
}
