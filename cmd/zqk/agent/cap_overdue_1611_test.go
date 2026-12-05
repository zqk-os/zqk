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
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvaluateCAPHeartbeatOverdue_Issue1611(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	hbJob5m := scheduler.CAPHeartbeatJobInfo{
		ID:           scheduler.CapHeartbeatJobID,
		Enabled:      true,
		ScheduleExpr: "*/5 * * * *",
		Present:      true,
	}

	// Disabled CAP gate is never overdue.
	overdue, warn := evaluateCAPHeartbeatOverdue(false, hbJob5m, nil, now.Add(-30*time.Minute), true, now)
	assert.False(t, overdue)
	assert.Empty(t, warn)

	// Fresh heartbeat (4m ago <= 2*5m=10m) is NOT overdue.
	freshHB := map[string]any{"timestamp": now.Add(-4 * time.Minute).Format(time.RFC3339)}
	overdue, warn = evaluateCAPHeartbeatOverdue(true, hbJob5m, freshHB, time.Time{}, false, now)
	assert.False(t, overdue)
	assert.Empty(t, warn)

	// Exactly 2*interval (10m ago) is at boundary, not strictly > 2*interval.
	boundaryHB := map[string]any{"timestamp": now.Add(-10 * time.Minute).Format(time.RFC3339)}
	overdue, warn = evaluateCAPHeartbeatOverdue(true, hbJob5m, boundaryHB, time.Time{}, false, now)
	assert.False(t, overdue)
	assert.Empty(t, warn)

	// Overdue heartbeat (11m ago > 2*5m=10m) flags heartbeat_overdue=true with remediation hint.
	overdueHB := map[string]any{"timestamp": now.Add(-11 * time.Minute).Format(time.RFC3339)}
	overdue, warn = evaluateCAPHeartbeatOverdue(true, hbJob5m, overdueHB, time.Time{}, false, now)
	assert.True(t, overdue)
	assert.Contains(t, warn, "CAP heartbeat is overdue")
	assert.Contains(t, warn, "agent cap start")
	assert.Contains(t, warn, "daemon recycle")

	// Overdue via diagnostics.jsonl scheduler_job_started (20m ago).
	overdue, warn = evaluateCAPHeartbeatOverdue(true, hbJob5m, nil, now.Add(-20*time.Minute), true, now)
	assert.True(t, overdue)
	assert.Contains(t, warn, "CAP heartbeat is overdue")

	// Overdue via next_run_at stuck > 2*interval in the past.
	staleNextJob := hbJob5m
	staleNextJob.NextRunAt = now.Add(-12 * time.Minute).Format(time.RFC3339)
	overdue, warn = evaluateCAPHeartbeatOverdue(true, staleNextJob, nil, time.Time{}, false, now)
	assert.True(t, overdue)
	assert.Contains(t, warn, "next_run_at")

	// Custom 15m schedule: 20m ago (< 30m) is NOT overdue; 31m ago (> 30m) IS overdue.
	hbJob15m := hbJob5m
	hbJob15m.ScheduleExpr = "*/15 * * * *"
	hb20m := map[string]any{"timestamp": now.Add(-20 * time.Minute).Format(time.RFC3339)}
	overdue, warn = evaluateCAPHeartbeatOverdue(true, hbJob15m, hb20m, time.Time{}, false, now)
	assert.False(t, overdue)
	assert.Empty(t, warn)

	hb31m := map[string]any{"timestamp": now.Add(-31 * time.Minute).Format(time.RFC3339)}
	overdue, warn = evaluateCAPHeartbeatOverdue(true, hbJob15m, hb31m, time.Time{}, false, now)
	assert.True(t, overdue)
	assert.Contains(t, warn, "CAP heartbeat is overdue")
}

func TestCAPStatus_Issue1611_SurfacesHeartbeatOverdueInJSONYAMLAndText(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_overdue_1611_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// Arm CAP gate and seed SCH-cap-heartbeat (*/5 * * * *).
	_, err := scheduler.EnsureCapHeartbeatJob(context.Background(), secCtx, fs, root)
	require.NoError(t, err)
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:       "claude_code",
		AgentID:      "tpm",
		DispatchMode: "headless",
	})
	require.NoError(t, err)

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	hbPath := filepath.Join(stateDir, community.CAPHeartbeatLastFileName)

	// 1. Fresh heartbeat (2m ago) -> heartbeat_overdue: false across JSON, YAML, and text.
	freshTS := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	require.NoError(t, fileutil.WriteFile(hbPath, []byte(`{"timestamp":"`+freshTS+`","outcome":"dispatched"}`+"\n"), paths.FilePerm644))

	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))
		assert.Contains(t, out.String(), `"heartbeat_overdue": false`)

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.False(t, st.HeartbeatOverdue)
	}

	// 2. Overdue heartbeat (12m ago > 2*5m) -> heartbeat_overdue: true across JSON, YAML, and text.
	overdueTS := time.Now().UTC().Add(-12 * time.Minute).Format(time.RFC3339)
	require.NoError(t, fileutil.WriteFile(hbPath, []byte(`{"timestamp":"`+overdueTS+`","outcome":"dispatched"}`+"\n"), paths.FilePerm644))

	{
		cmdJSON := NewCAPStatusCmd()
		var outJSON bytes.Buffer
		cmdJSON.SetOut(&outJSON)
		require.NoError(t, cmdJSON.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmdJSON, nil, proc))
		assert.Contains(t, outJSON.String(), `"heartbeat_overdue": true`)

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(outJSON.Bytes(), &st))
		assert.True(t, st.HeartbeatOverdue)
		assert.NotEmpty(t, st.HealthWarning)

		cmdYAML := NewCAPStatusCmd()
		var outYAML bytes.Buffer
		cmdYAML.SetOut(&outYAML)
		require.NoError(t, cmdYAML.Flags().Set(capFlagFormat, capFormatYAML))
		require.NoError(t, runCAPStatus(cmdYAML, nil, proc))
		assert.Contains(t, outYAML.String(), "heartbeat_overdue: true")

		cmdText := NewCAPStatusCmd()
		var outText bytes.Buffer
		cmdText.SetOut(&outText)
		require.NoError(t, cmdText.Flags().Set(capFlagFormat, capFormatText))
		require.NoError(t, runCAPStatus(cmdText, nil, proc))
		assert.Contains(t, outText.String(), "heartbeat_overdue: true")
		assert.Contains(t, outText.String(), "health_warning:")
	}
}
