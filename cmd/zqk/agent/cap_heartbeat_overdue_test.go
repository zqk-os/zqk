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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvaluateCAPHeartbeatOverdue_1611(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)
	hbJob := scheduler.CAPHeartbeatJobInfo{
		ID:           scheduler.CapHeartbeatJobID,
		Enabled:      true,
		ScheduleExpr: scheduler.DefaultCapHeartbeatScheduleExpr, // */5 * * * * -> 2 intervals = 10m
		Present:      true,
	}

	// Disabled CAP never reports overdue even if last start is hours old.
	disabled := evaluateCAPHeartbeatOverdue(false, hbJob, now.Add(-2*time.Hour), nil, "", now)
	assert.False(t, disabled.Overdue)
	assert.Equal(t, now.Add(-2*time.Hour).Format(time.RFC3339), disabled.LastStartedAt)
	assert.Empty(t, disabled.Warning)

	// Fresh start (6m ago <= 10m threshold) is NOT overdue.
	fresh := evaluateCAPHeartbeatOverdue(true, hbJob, now.Add(-6*time.Minute), nil, "", now)
	assert.False(t, fresh.Overdue)
	assert.Equal(t, int64(0), fresh.OverdueSeconds)
	assert.Empty(t, fresh.Warning)

	// Stalled start (20m ago > 10m threshold) IS overdue with seconds + actionable warning.
	overdue := evaluateCAPHeartbeatOverdue(true, hbJob, now.Add(-20*time.Minute), nil, "", now)
	assert.True(t, overdue.Overdue)
	assert.Equal(t, now.Add(-20*time.Minute).Format(time.RFC3339), overdue.LastStartedAt)
	assert.Equal(t, int64(1200), overdue.OverdueSeconds)
	assert.Contains(t, overdue.Warning, "CAP heartbeat is overdue")
	assert.Contains(t, overdue.Warning, "agent cap start")

	// Custom schedule (*/2 * * * * -> 2 intervals = 4m): 5m ago IS overdue.
	customJob := hbJob
	customJob.ScheduleExpr = "*/2 * * * *"
	customOverdue := evaluateCAPHeartbeatOverdue(true, customJob, now.Add(-5*time.Minute), nil, "", now)
	assert.True(t, customOverdue.Overdue)
	assert.Equal(t, int64(300), customOverdue.OverdueSeconds)

	// Job last_run_at more recent than diagnostics start keeps heartbeat healthy.
	jobWithFreshLastRun := hbJob
	jobWithFreshLastRun.LastRunAt = now.Add(-3 * time.Minute).Format(time.RFC3339)
	mixed := evaluateCAPHeartbeatOverdue(true, jobWithFreshLastRun, now.Add(-20*time.Minute), nil, "", now)
	assert.False(t, mixed.Overdue)
	assert.Equal(t, now.Add(-3*time.Minute).Format(time.RFC3339), mixed.LastStartedAt)
}

func TestBuildCAPStatusPayload_HeartbeatOverdueFromDiagnostics(t *testing.T) {
	t.Parallel()
	projectRoot := t.TempDir()

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: projectRoot})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:  "claude",
		AgentID: "tpm",
	})
	require.NoError(t, err)

	// Write a diagnostics.jsonl with a scheduler_job_started event 20 minutes ago (> 2 * 5m).
	startedAt := time.Now().UTC().Add(-20 * time.Minute).Truncate(time.Second)
	diagPath := scheduler.SchedulerDiagnosticsPath(projectRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(diagPath)))
	line, err := json.Marshal(map[string]any{
		"event_type": "scheduler_job_started",
		"job_id":     scheduler.CapHeartbeatJobID,
		"timestamp":  startedAt.Format(time.RFC3339),
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteSecureFile(diagPath, append(line, '\n')))

	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	payload, err := buildCAPStatusPayload(ctx, sec, nil, projectRoot)
	require.NoError(t, err)

	assert.True(t, payload.Enabled)
	assert.True(t, payload.HeartbeatOverdue)
	assert.Equal(t, startedAt.Format(time.RFC3339), payload.HeartbeatLastStartedAt)
	assert.GreaterOrEqual(t, payload.HeartbeatOverdueSeconds, int64(1190))
	assert.NotEmpty(t, payload.HealthWarning)

	// Verify text rendering includes heartbeat_overdue fields.
	var textBuf bytes.Buffer
	require.NoError(t, renderCAPStatusText(&textBuf, payload))
	assert.Contains(t, textBuf.String(), "heartbeat_overdue: true")
	assert.Contains(t, textBuf.String(), "heartbeat_last_started_at: "+startedAt.Format(time.RFC3339))
	assert.Contains(t, textBuf.String(), "heartbeat_overdue_seconds:")

	// Stop CAP gate -> heartbeat_overdue must flip to false.
	_, err = gov.StopGate(community.CAPGateStopOptions{Reason: "test stop"})
	require.NoError(t, err)
	stoppedPayload, err := buildCAPStatusPayload(ctx, sec, nil, projectRoot)
	require.NoError(t, err)
	assert.False(t, stoppedPayload.Enabled)
	assert.False(t, stoppedPayload.HeartbeatOverdue)
}
