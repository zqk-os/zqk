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
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// TestCAPCommand_StartAndStopSyncBothSchedulerJobs_Issue2949 verifies GH-2949:
// - `zqk agent cap start` re-enables both SCH-cap-heartbeat and SCH-cap-orchestrator.
// - `zqk agent cap stop` disables both SCH-cap-heartbeat and SCH-cap-orchestrator.
func TestCAPCommand_StartAndStopSyncBothSchedulerJobs_Issue2949(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_cmd_issue_2949",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	// Seed both CAP scheduler jobs in a disabled state.
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                 scheduler.CapHeartbeatJobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:              scheduler.CapHeartbeatJobTitle,
		objects.FieldKeyDescription:        scheduler.CapHeartbeatJobDescription,
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            scheduler.JobTypeCapHeartbeat,
		"trigger_type":                     "timer",
		objects.FieldKeyScheduleExpression: scheduler.DefaultCapHeartbeatScheduleExpr,
		objects.FieldKeyMaxRuntimeSeconds:  scheduler.DefaultCapHeartbeatMaxRuntimeSeconds,
		"enabled":                          false,
		"execution_mode":                   "reusable",
		"category":                         scheduler.CapHeartbeatJobCategory,
		objects.FieldKeyNamespaceID:        scheduler.CapHeartbeatJobNamespaceID,
	}))
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                 scheduler.CapOrchestratorJobID,
		objects.FieldKeyKind:               objects.KindSchedulerJob,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyTitle:              "CAP Orchestrator",
		objects.FieldKeyDescription:        "Continuous CAP orchestrator job",
		objects.FieldKeyStatus:             objects.ObjectStatusActive,
		objects.FieldKeyJobType:            scheduler.JobTypeCapOrchestrator,
		"trigger_type":                     "timer",
		objects.FieldKeyScheduleExpression: "*/15 * * * *",
		"enabled":                          false,
		"execution_mode":                   "reusable",
		"category":                         "automation",
		objects.FieldKeyNamespaceID:        scheduler.CapHeartbeatJobNamespaceID,
	}))

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	// 1. Both disabled -> cap start must re-enable BOTH jobs.
	{
		startCmd := NewCAPStartCmd()
		var out bytes.Buffer
		startCmd.SetOut(&out)
		require.NoError(t, startCmd.Flags().Set(capFlagVendor, "claude_code"))
		require.NoError(t, startCmd.Flags().Set(capFlagDispatchMode, "headless"))
		require.NoError(t, runCAPStart(startCmd, nil, proc))

		hbObj, err := fs.Read(ctx, secCtx, scheduler.CapHeartbeatJobID)
		require.NoError(t, err)
		assert.Equal(t, true, hbObj["enabled"], "cap start must re-enable SCH-cap-heartbeat")

		orchObj, err := fs.Read(ctx, secCtx, scheduler.CapOrchestratorJobID)
		require.NoError(t, err)
		assert.Equal(t, true, orchObj["enabled"], "cap start must re-enable SCH-cap-orchestrator")

		statusCmd := NewCAPStatusCmd()
		var statusOut bytes.Buffer
		statusCmd.SetOut(&statusOut)
		require.NoError(t, statusCmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(statusCmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(statusOut.Bytes(), &st))
		assert.True(t, st.Enabled)
		assert.True(t, st.HeartbeatJobEnabled)
		assert.True(t, st.OrchestratorJobEnabled)
		assert.Equal(t, scheduler.CAPStageDriverOrchestrator, st.StageDriver)
	}

	// 2. cap stop must disable BOTH jobs.
	{
		stopCmd := NewCAPStopCmd()
		var out bytes.Buffer
		stopCmd.SetOut(&out)
		require.NoError(t, stopCmd.Flags().Set(capFlagBy, "operator"))
		require.NoError(t, stopCmd.Flags().Set(capFlagReason, "pause autonomous loop"))
		require.NoError(t, runCAPStop(stopCmd, nil, proc))

		hbObj, err := fs.Read(ctx, secCtx, scheduler.CapHeartbeatJobID)
		require.NoError(t, err)
		assert.Equal(t, false, hbObj["enabled"], "cap stop must disable SCH-cap-heartbeat")

		orchObj, err := fs.Read(ctx, secCtx, scheduler.CapOrchestratorJobID)
		require.NoError(t, err)
		assert.Equal(t, false, orchObj["enabled"], "cap stop must disable SCH-cap-orchestrator")

		statusCmd := NewCAPStatusCmd()
		var statusOut bytes.Buffer
		statusCmd.SetOut(&statusOut)
		require.NoError(t, statusCmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(statusCmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(statusOut.Bytes(), &st))
		assert.False(t, st.Enabled)
		assert.False(t, st.HeartbeatJobEnabled)
		assert.False(t, st.OrchestratorJobEnabled)
		assert.Equal(t, scheduler.CAPStageDriverNone, st.StageDriver)
	}
}

// TestCAPCommand_MissingSchedulerJobsHandledGracefully_Issue2949 verifies that cap start
// and cap stop do not panic or error when CAP scheduler jobs have not been seeded.
func TestCAPCommand_MissingSchedulerJobsHandledGracefully_Issue2949(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_cmd_issue_2949_missing",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	// 1. cap stop before any CAP jobs are seeded must succeed cleanly.
	{
		stopCmd := NewCAPStopCmd()
		var out bytes.Buffer
		stopCmd.SetOut(&out)
		require.NoError(t, runCAPStop(stopCmd, nil, proc))
	}

	// 2. cap start without SCH-cap-orchestrator seeded must succeed (seeding SCH-cap-heartbeat only).
	{
		startCmd := NewCAPStartCmd()
		var out bytes.Buffer
		startCmd.SetOut(&out)
		require.NoError(t, startCmd.Flags().Set(capFlagVendor, "claude_code"))
		require.NoError(t, startCmd.Flags().Set(capFlagDispatchMode, "headless"))
		require.NoError(t, runCAPStart(startCmd, nil, proc))

		hbObj, err := fs.Read(ctx, secCtx, scheduler.CapHeartbeatJobID)
		require.NoError(t, err)
		assert.Equal(t, true, hbObj["enabled"])

		_, err = fs.Read(ctx, secCtx, scheduler.CapOrchestratorJobID)
		assert.Error(t, err, "cap start must not unexpectedly fabricate SCH-cap-orchestrator when absent")
	}

	// 3. cap stop with only SCH-cap-heartbeat present must disable heartbeat and ignore missing orchestrator.
	{
		stopCmd := NewCAPStopCmd()
		var out bytes.Buffer
		stopCmd.SetOut(&out)
		require.NoError(t, runCAPStop(stopCmd, nil, proc))

		hbObj, err := fs.Read(ctx, secCtx, scheduler.CapHeartbeatJobID)
		require.NoError(t, err)
		assert.Equal(t, false, hbObj["enabled"])
	}
}
