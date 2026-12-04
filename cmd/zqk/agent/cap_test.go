// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func TestCAPCommand_StartStatusStopLifecycle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_cmd_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed active priority plan
	pri := map[string]any{
		objects.FieldKeyID:            "PRI-CAP-CMD-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "CAP CLI Plan",
		objects.FieldKeyDescription:   "Test CAP CLI status reporting",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	// Seed a last heartbeat snapshot
	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	hbPath := filepath.Join(stateDir, community.CAPHeartbeatLastFileName)
	require.NoError(t, fileutil.WriteFile(hbPath, []byte(`{"tick":42,"decision":"dispatched"}`+"\n"), paths.FilePerm644))

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	// 1. Status before start must be read-only (does not create cap_loop_active)
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.False(t, st.Enabled)
		assert.False(t, st.OperatorEngaged)
		assert.False(t, st.MarkerPresent, "status must not mutate cap_loop_active")
		assert.Equal(t, "PRI-CAP-CMD-001", st.ActivePlanID)
		hbMap, ok := st.LastHeartbeat.(map[string]any)
		require.True(t, ok, "last_heartbeat should be decoded from cap_heartbeat_last.json")
		assert.Equal(t, float64(42), hbMap["tick"])
		assert.Equal(t, "dispatched", hbMap["decision"])
	}

	// 2. Start CAP gate with flags (JSON output)
	{
		cmd := NewCAPStartCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagVendor, "claude_code"))
		require.NoError(t, cmd.Flags().Set(capFlagAgentID, "claude-seat-1"))
		require.NoError(t, cmd.Flags().Set(capFlagSessionID, "sess-999"))
		require.NoError(t, cmd.Flags().Set(capFlagDispatchMode, "headless"))
		require.NoError(t, cmd.Flags().Set(capFlagBy, "lance"))
		require.NoError(t, cmd.Flags().Set(capFlagReason, "nightly loop"))
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStart(cmd, nil, proc))

		var state community.CAPGateState
		require.NoError(t, json.Unmarshal(out.Bytes(), &state))
		assert.True(t, state.Enabled)
		assert.False(t, state.OperatorEngaged)
		assert.Equal(t, "claude_code", state.Vendor)
		assert.Equal(t, "claude-seat-1", state.AgentID)
		assert.Equal(t, "sess-999", state.SessionID)
		assert.Equal(t, "headless", state.DispatchMode)
		assert.Equal(t, "lance", state.StartedBy)
		assert.Equal(t, "nightly loop", state.Reason)
	}

	// 3. Status after start (text + yaml formats)
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatText))
		require.NoError(t, runCAPStatus(cmd, nil, proc))
		txt := out.String()
		assert.Contains(t, txt, "enabled:          true")
		assert.Contains(t, txt, "marker_present:   true")
		assert.Contains(t, txt, "vendor:           claude_code")
		assert.Contains(t, txt, "session_id:       sess-999")
		assert.Contains(t, txt, "active_plan_id:   PRI-CAP-CMD-001")
		assert.Contains(t, txt, "last_heartbeat:")

		cmdYAML := NewCAPStatusCmd()
		var yamlOut bytes.Buffer
		cmdYAML.SetOut(&yamlOut)
		require.NoError(t, cmdYAML.Flags().Set(capFlagFormat, capFormatYAML))
		require.NoError(t, runCAPStatus(cmdYAML, nil, proc))
		assert.Contains(t, yamlOut.String(), "enabled: true")
		assert.Contains(t, yamlOut.String(), "active_plan_id: PRI-CAP-CMD-001")
	}

	// 4. Stop CAP gate with --operator-engaged
	{
		cmd := NewCAPStopCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagBy, "lance"))
		require.NoError(t, cmd.Flags().Set(capFlagReason, "human takeover"))
		require.NoError(t, cmd.Flags().Set(capFlagOperatorEngaged, "true"))
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStop(cmd, nil, proc))

		var state community.CAPGateState
		require.NoError(t, json.Unmarshal(out.Bytes(), &state))
		assert.False(t, state.Enabled)
		assert.True(t, state.OperatorEngaged)
		assert.Equal(t, "lance", state.StoppedBy)
		assert.Equal(t, "human takeover", state.Reason)
		assert.Equal(t, "sess-999", state.SessionID)
	}

	// 5. Status confirms marker removed and operator_engaged=true
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.False(t, st.Enabled)
		assert.True(t, st.OperatorEngaged)
		assert.False(t, st.MarkerPresent)
	}
}

func TestCAPCommand_NegativeBoundaries(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cap_cmd_neg_test",
	})
	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(proj.Root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	// Invalid dispatch mode
	startCmd := NewCAPStartCmd()
	require.NoError(t, startCmd.Flags().Set(capFlagDispatchMode, "invalid_mode"))
	err = runCAPStart(startCmd, nil, proc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported CAP dispatch mode")

	// Invalid format
	statusCmd := NewCAPStatusCmd()
	require.NoError(t, statusCmd.Flags().Set(capFlagFormat, "xml"))
	err = runCAPStatus(statusCmd, nil, proc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")

	// Nil processor
	err = runCAPStatus(NewCAPStatusCmd(), nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root is required")
}

func TestCAPCommand_TableFormatAndHeartbeatSeed(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_cmd_seed_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	// 1. Start with root default "table" format (no -f override) + permission posture flags.
	{
		cmd := NewCAPStartCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatTable))
		require.NoError(t, cmd.Flags().Set(capFlagVendor, "claude_code"))
		require.NoError(t, cmd.Flags().Set(capFlagDispatchMode, "headless"))
		require.NoError(t, cmd.Flags().Set(capFlagPermissionMode, "acceptEdits"))
		require.NoError(t, cmd.Flags().Set(capFlagAllowedTools, "Read,Edit"))
		require.NoError(t, runCAPStart(cmd, nil, proc))
		assert.Contains(t, out.String(), "CAP gate started")
		assert.Contains(t, out.String(), "permission_mode:  acceptEdits")
		assert.Contains(t, out.String(), "allowed_tools:    Read,Edit")
	}

	// 2. Verify SCH-cap-heartbeat was seeded in storage with canonical fields.
	{
		obj, err := fs.Read(context.Background(), secCtx, scheduler.CapHeartbeatJobID)
		require.NoError(t, err, "SCH-cap-heartbeat must be seeded in storage on cap start")
		assert.Equal(t, scheduler.CapHeartbeatJobID, obj[objects.FieldKeyID])
		assert.Equal(t, objects.KindSchedulerJob, obj[objects.FieldKeyKind])
		assert.Equal(t, scheduler.JobTypeCapHeartbeat, obj[objects.FieldKeyJobType])
		assert.Equal(t, "timer", obj["trigger_type"])
		assert.Equal(t, scheduler.DefaultCapHeartbeatScheduleExpr, obj[objects.FieldKeyScheduleExpression])
		assert.Equal(t, true, obj["enabled"])
		assert.Equal(t, "reusable", obj["execution_mode"])
		assert.Equal(t, objects.ObjectStatusActive, obj[objects.FieldKeyStatus])
		assert.Equal(t, scheduler.CapHeartbeatJobNamespaceID, obj[objects.FieldKeyNamespaceID])
	}

	// 3. Status reports heartbeat_job_id, heartbeat_job_enabled, heartbeat_job_schedule, and posture.
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.Equal(t, scheduler.CapHeartbeatJobID, st.HeartbeatJobID)
		assert.True(t, st.HeartbeatJobEnabled)
		assert.Equal(t, scheduler.DefaultCapHeartbeatScheduleExpr, st.HeartbeatJobSchedule)
		assert.Equal(t, "acceptEdits", st.PermissionMode)
		assert.Equal(t, []string{"Read", "Edit"}, st.AllowedTools)

		// Also verify table format succeeds on status.
		cmdTable := NewCAPStatusCmd()
		var tableOut bytes.Buffer
		cmdTable.SetOut(&tableOut)
		require.NoError(t, cmdTable.Flags().Set(capFlagFormat, capFormatTable))
		require.NoError(t, runCAPStatus(cmdTable, nil, proc))
		assert.Contains(t, tableOut.String(), "heartbeat_job_id:       SCH-cap-heartbeat")
		assert.Contains(t, tableOut.String(), "heartbeat_job_enabled:  true")
	}

	// 4. Customize schedule_expression and disable job; re-running cap start must preserve schedule_expression and re-enable.
	{
		require.NoError(t, fs.Update(context.Background(), secCtx, scheduler.CapHeartbeatJobID, map[string]any{
			objects.FieldKeyScheduleExpression: "*/15 * * * *",
			"enabled":                          false,
		}))

		cmd := NewCAPStartCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatTable))
		require.NoError(t, runCAPStart(cmd, nil, proc))

		obj, err := fs.Read(context.Background(), secCtx, scheduler.CapHeartbeatJobID)
		require.NoError(t, err)
		assert.Equal(t, "*/15 * * * *", obj[objects.FieldKeyScheduleExpression], "user schedule_expression must be preserved")
		assert.Equal(t, true, obj["enabled"], "disabled SCH-cap-heartbeat must be re-enabled")
	}

	// 5. Stop with root default "table" format succeeds with exit 0.
	{
		cmd := NewCAPStopCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatTable))
		require.NoError(t, runCAPStop(cmd, nil, proc))
		assert.Contains(t, out.String(), "CAP gate stopped")
	}
}

func TestCAPCommand_StartAtomicOnStaleSchedulerJobSpec(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_cmd_atomic_stale_spec",
		SeedSchemaPlane: true,
	})
	root := proj.Root

	// Downgrade scheduler_job.yaml to simulate a stale v0.9.3 project lacking `cap_heartbeat`.
	schedSpecPath := filepath.Join(root, paths.ProcessInternalDir, "objects", "kernel", "scheduler_job.yaml")
	origBytes, err := fileutil.ReadFile(schedSpecPath)
	require.NoError(t, err)
	require.Contains(t, string(origBytes), scheduler.JobTypeCapHeartbeat)

	stale := strings.ReplaceAll(string(origBytes), "        - cap_heartbeat\n", "")
	stale = strings.ReplaceAll(stale, "cap_heartbeat", "")
	require.NotContains(t, stale, scheduler.JobTypeCapHeartbeat)
	require.NoError(t, fileutil.WriteFile(schedSpecPath, []byte(stale), paths.FilePerm600))

	// Create processor AFTER downgrading the spec so schema validation loads the stale enum.
	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	startCmd := NewCAPStartCmd()
	var out bytes.Buffer
	startCmd.SetOut(&out)
	require.NoError(t, startCmd.Flags().Set(capFlagVendor, "claude_code"))
	require.NoError(t, startCmd.Flags().Set(capFlagDispatchMode, "headless"))

	err = runCAPStart(startCmd, nil, proc)
	require.Error(t, err, "cap start must fail when SCH-cap-heartbeat validation fails on stale specs")
	assert.Contains(t, err.Error(), "zqk system sync-specs", "error must suggest actionable spec sync remediation")

	// Atomicity check: gate MUST NOT be armed and legacy marker MUST NOT be created.
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	require.NoError(t, err)
	gateState, present, err := gov.LoadGateState()
	require.NoError(t, err)
	assert.False(t, present, "cap_gate.json must not be created when cap start fails")
	assert.False(t, gateState.Enabled, "CAP gate must remain unarmed on failure")
	assert.False(t, gov.IsActive(), "cap_loop_active marker must not be created when cap start fails")
}

func TestCAPCommand_StatusStageTelemetry(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_cmd_stage_telemetry",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	// 1. Before cap start, stage_driver must be "none".
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.Equal(t, scheduler.CAPStageDriverNone, st.StageDriver)
		assert.Equal(t, whatsnext.CapStages[0], st.Stage)
		assert.Nil(t, st.LastAdvance)
	}

	// 2. Start CAP gate (seeds SCH-cap-heartbeat -> stage_driver becomes "cap_heartbeat").
	{
		startCmd := NewCAPStartCmd()
		var out bytes.Buffer
		startCmd.SetOut(&out)
		require.NoError(t, startCmd.Flags().Set(capFlagVendor, "claude_code"))
		require.NoError(t, startCmd.Flags().Set(capFlagDispatchMode, community.CAPDispatchModeAgentFeed))
		require.NoError(t, runCAPStart(startCmd, nil, proc))
	}

	// 3. Record a stage advance in cap_advance_journal.jsonl, pending attempts, and quarantine state.
	whatsnext.EnsureCAPStage(root, "cap_stage_grooming")
	nextStage := whatsnext.AdvanceCAPStageWithSource(root, "cap_stage_grooming", "CVS-TELEM-001", "", []string{"BLI-1"}, scheduler.CAPStageDriverHeartbeat)
	require.Equal(t, "cap_stage_orchestrating", nextStage)

	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	pendingBytes, err := json.Marshal(scheduler.CapStagePending{
		Stage:     "cap_stage_orchestrating",
		EnteredAt: "2026-12-03T10:00:00Z",
		PlanID:    "PRI-TELEM-001",
		CvsID:     "CVS-TELEM-001",
		Attempts:  3,
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(filepath.Join(stateDir, scheduler.CapStagePendingFile), pendingBytes, paths.FilePerm644))

	quarantineBytes, err := json.Marshal(map[string]any{
		"stage":   "cap_stage_orchestrating",
		"plan_id": "PRI-TELEM-001",
		"cvs_id":  "CVS-TELEM-001",
		"status":  "quarantined",
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(filepath.Join(stateDir, "cap_quarantine.json"), quarantineBytes, paths.FilePerm644))

	// 4. Verify JSON status includes stage, stage_driver, attempts, quarantined, and last_advance.
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.Equal(t, "cap_stage_orchestrating", st.Stage)
		assert.Equal(t, scheduler.CAPStageDriverHeartbeat, st.StageDriver)
		assert.Equal(t, 3, st.Attempts)
		assert.True(t, st.Quarantined)
		require.NotNil(t, st.LastAdvance)
		assert.Equal(t, "cap_stage_grooming", st.LastAdvance.CompletedStage)
		assert.Equal(t, "cap_stage_orchestrating", st.LastAdvance.NextStage)
		assert.Equal(t, scheduler.CAPStageDriverHeartbeat, st.LastAdvance.Source)
		assert.NotEmpty(t, st.LastAdvance.Timestamp)
	}

	// 5. Verify text status includes stage, stage_driver, attempts, quarantined, and last_advance.
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatText))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		txt := out.String()
		assert.Contains(t, txt, "stage:            cap_stage_orchestrating")
		assert.Contains(t, txt, "stage_driver:     cap_heartbeat")
		assert.Contains(t, txt, "attempts:         3")
		assert.Contains(t, txt, "quarantined:      true")
		assert.Contains(t, txt, "last_advance:")
		assert.Contains(t, txt, "cap_stage_grooming -> cap_stage_orchestrating via cap_heartbeat")
	}

	// 6. When SCH-cap-orchestrator is present & enabled, stage_driver switches to "cap_orchestrator".
	{
		require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
			objects.FieldKeyID:                 scheduler.CapOrchestratorJobID,
			objects.FieldKeyKind:               objects.KindSchedulerJob,
			objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
			objects.FieldKeyTitle:              "CAP Orchestrator",
			objects.FieldKeyDescription:        "Continuous CAP orchestrator job",
			objects.FieldKeyStatus:             objects.ObjectStatusActive,
			objects.FieldKeyJobType:            scheduler.JobTypeCapOrchestrator,
			"trigger_type":                     "timer",
			objects.FieldKeyScheduleExpression: "*/15 * * * *",
			"enabled":                          true,
			"execution_mode":                   "reusable",
			"category":                         "automation",
			objects.FieldKeyNamespaceID:        scheduler.CapHeartbeatJobNamespaceID,
		}))

		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.Equal(t, scheduler.CAPStageDriverOrchestrator, st.StageDriver)
		assert.Equal(t, scheduler.CapOrchestratorJobID, st.OrchestratorJobID)
		assert.True(t, st.OrchestratorJobEnabled)
	}
}
