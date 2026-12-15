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
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func newCAPWaitTestEnv(t *testing.T) (string, *cli.Processor) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cap_wait_test",
	})
	root := proj.Root
	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closer, ok := proc.Storage().(interface{ Close() error }); ok {
			_ = closer.Close()
		}
		_ = proc.Close()
	})
	return root, proc
}

const (
	capWaitTestReadyTimeout = 5 * time.Second
	capWaitTestWakeTimeout  = 10 * time.Second
)

func awaitCAPWaitReady(t *testing.T, readyCh <-chan struct{}) {
	t.Helper()
	select {
	case <-readyCh:
	case <-time.After(capWaitTestReadyTimeout):
		t.Fatal("timed out waiting for cap wait to capture initial cursors")
	}
}

func appendJSONLineForWaitTest(t *testing.T, path string, payload any) {
	t.Helper()
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(path)))
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	f, err := fileutil.OpenAppend(path)
	require.NoError(t, err)
	defer f.Close()
	_, err = f.Write(append(raw, '\n'))
	require.NoError(t, err)
}

func TestCAPWait_WakesOnChatChannelDispatch(t *testing.T) {
	root, proc := newCAPWaitTestEnv(t)

	// Arm CAP gate so wait stays active.
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:       community.DefaultCAPGateVendor,
		AgentID:      "lead-seat",
		DispatchMode: community.CAPDispatchModeAgentFeed,
	})
	require.NoError(t, err)

	// Pre-seed a historical event before wait starts; wait must ignore it.
	chatPath := datacell.AgentChatChannelEventsJSONLPath(root)
	appendJSONLineForWaitTest(t, chatPath, map[string]any{
		"timestamp":               "2026-12-03T10:00:00Z",
		"sender":                  capWakeSenderOrchestrator,
		objects.FieldKeyEventType: "wake",
		"message":                 "CAP heartbeat wake: plan=PRI-OLD next=stale step",
	})

	cmd := NewCAPWaitCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	readyCh := make(chan struct{})
	cmd.SetContext(withCAPWaitReadyHook(context.Background(), func() { close(readyCh) }))
	require.NoError(t, cmd.Flags().Set(capFlagTimeout, "5s"))
	require.NoError(t, cmd.Flags().Set(capFlagPollInterval, "20ms"))
	require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))

	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("cap_wait_test_dispatch", "run cap wait for chat dispatch").StartSimple(func() {
		errCh <- runCAPWait(cmd, nil, proc)
	})

	// Wait until waitForCAPEvent has captured initial cursors before appending the new dispatch event.
	awaitCAPWaitReady(t, readyCh)
	appendJSONLineForWaitTest(t, chatPath, map[string]any{
		"timestamp":               "2026-12-03T10:05:00Z",
		"sender":                  capWakeSenderOrchestrator,
		"task_id":                 scheduler.CapHeartbeatJobID,
		objects.FieldKeyEventType: "wake",
		"message":                 "CAP heartbeat wake: plan=PRI-1458 next=claim/orchestrate plan PRI-1458 (2 shovel-ready BLIs: BLI-1, BLI-2)",
	})

	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(capWaitTestWakeTimeout):
		t.Fatal("timed out waiting for cap wait to wake on chat channel dispatch")
	}

	var payload capWaitPayload
	require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
	assert.Equal(t, capWaitEventDispatched, payload.Event)
	assert.Equal(t, capWaitSourceAgentChatChannel, payload.Source)
	assert.Equal(t, "PRI-1458", payload.PlanID)
	assert.Equal(t, "claim/orchestrate plan PRI-1458 (2 shovel-ready BLIs: BLI-1, BLI-2)", payload.NextStep)
	assert.Equal(t, "2026-12-03T10:05:00Z", payload.Timestamp)
	assert.Equal(t, 2, payload.Seq)
}

func TestCAPWait_WakesImmediatelyWithSinceSeqCursor(t *testing.T) {
	root, proc := newCAPWaitTestEnv(t)

	chatPath := datacell.AgentChatChannelEventsJSONLPath(root)
	appendJSONLineForWaitTest(t, chatPath, map[string]any{
		"timestamp": "2026-12-03T10:00:00Z",
		"sender":    "operator",
		"message":   "hello",
	})
	appendJSONLineForWaitTest(t, chatPath, map[string]any{
		"timestamp":               "2026-12-03T10:02:00Z",
		"sender":                  capWakeSenderOrchestrator,
		objects.FieldKeyEventType: "wake",
		"message":                 "CAP heartbeat wake: plan=PRI-SEQ next=claim/orchestrate plan PRI-SEQ (1 shovel-ready BLIs: BLI-9)",
	})

	cmd := NewCAPWaitCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	require.NoError(t, cmd.Flags().Set(capFlagTimeout, "2s"))
	require.NoError(t, cmd.Flags().Set(capFlagPollInterval, "50ms"))
	require.NoError(t, cmd.Flags().Set(capFlagSinceSeq, "1"))
	require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))

	require.NoError(t, runCAPWait(cmd, nil, proc))

	var payload capWaitPayload
	require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
	assert.Equal(t, capWaitEventDispatched, payload.Event)
	assert.Equal(t, "PRI-SEQ", payload.PlanID)
	assert.Equal(t, 2, payload.Seq)
}

func TestCAPWait_WakesOnStageAdvanceJournal(t *testing.T) {
	root, proc := newCAPWaitTestEnv(t)

	// Pre-seed an earlier stage advance before wait starts.
	require.NoError(t, whatsnext.AppendCapAdvanceJournal(root, whatsnext.CapAdvanceJournalEntry{
		Timestamp:      "2026-12-03T09:50:00Z",
		CompletedStage: "cap_stage_planning",
		NextStage:      "cap_stage_design",
		Source:         scheduler.CAPStageDriverHeartbeat,
	}))

	cmd := NewCAPWaitCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	readyCh := make(chan struct{})
	cmd.SetContext(withCAPWaitReadyHook(context.Background(), func() { close(readyCh) }))
	require.NoError(t, cmd.Flags().Set(capFlagTimeout, "10s"))
	require.NoError(t, cmd.Flags().Set(capFlagPollInterval, "20ms"))
	require.NoError(t, cmd.Flags().Set(capFlagSinceSeq, "1"))
	require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))

	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("cap_wait_test_dispatch", "run cap wait for chat dispatch").StartSimple(func() {
		errCh <- runCAPWait(cmd, nil, proc)
	})

	awaitCAPWaitReady(t, readyCh)
	require.NoError(t, whatsnext.AppendCapAdvanceJournal(root, whatsnext.CapAdvanceJournalEntry{
		Timestamp:      "2026-12-03T10:10:00Z",
		CompletedStage: "cap_stage_grooming",
		NextStage:      "cap_stage_orchestrating",
		Source:         scheduler.CAPStageDriverHeartbeat,
	}))

	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(capWaitTestWakeTimeout):
		t.Fatal("timed out waiting for cap wait to wake on stage advance journal")
	}

	var payload capWaitPayload
	require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
	assert.Equal(t, capWaitEventStageAdvanced, payload.Event)
	assert.Equal(t, "cap_stage_orchestrating", payload.Stage)
	assert.Equal(t, "cap_stage_grooming", payload.CompletedStage)
	assert.Equal(t, scheduler.CAPStageDriverHeartbeat, payload.Source)
	assert.Equal(t, "2026-12-03T10:10:00Z", payload.Timestamp)
	assert.Equal(t, 2, payload.Seq)
}

func TestCAPWait_ExitsCleanlyOnTimeout(t *testing.T) {
	_, proc := newCAPWaitTestEnv(t)

	cmd := NewCAPWaitCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	require.NoError(t, cmd.Flags().Set(capFlagTimeout, "80ms"))
	require.NoError(t, cmd.Flags().Set(capFlagPollInterval, "20ms"))
	require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))

	start := time.Now()
	require.NoError(t, runCAPWait(cmd, nil, proc))
	elapsed := time.Since(start)
	assert.Less(t, elapsed, 2*time.Second)

	var payload capWaitPayload
	require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
	assert.Equal(t, capWaitEventTimeout, payload.Event)
	assert.Equal(t, capWaitSourceTimeout, payload.Source)
	assert.NotEmpty(t, payload.Timestamp)
}

func TestCAPWait_ExitsCleanlyOnGateDisable(t *testing.T) {
	t.Run("already_disabled_returns_immediately", func(t *testing.T) {
		root, proc := newCAPWaitTestEnv(t)

		gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
		require.NoError(t, err)
		_, err = gov.StopGate(community.CAPGateStopOptions{
			StoppedBy: "operator",
			Reason:    "paused for review",
		})
		require.NoError(t, err)

		cmd := NewCAPWaitCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagTimeout, "5s"))
		require.NoError(t, cmd.Flags().Set(capFlagPollInterval, "20ms"))
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))

		require.NoError(t, runCAPWait(cmd, nil, proc))

		var payload capWaitPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.Equal(t, capWaitEventGateDisabled, payload.Event)
		assert.Equal(t, capWaitSourceCAPGate, payload.Source)
		assert.Equal(t, "paused for review", payload.NextStep)
	})

	t.Run("disabled_mid_wait_wakes_immediately", func(t *testing.T) {
		root, proc := newCAPWaitTestEnv(t)

		gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
		require.NoError(t, err)
		_, err = gov.StartGate(community.CAPGateStartOptions{
			Vendor:       community.DefaultCAPGateVendor,
			AgentID:      "lead-seat",
			DispatchMode: community.CAPDispatchModeAgentFeed,
		})
		require.NoError(t, err)

		cmd := NewCAPWaitCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		readyCh := make(chan struct{})
		cmd.SetContext(withCAPWaitReadyHook(context.Background(), func() { close(readyCh) }))
		require.NoError(t, cmd.Flags().Set(capFlagTimeout, "5s"))
		require.NoError(t, cmd.Flags().Set(capFlagPollInterval, "20ms"))
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))

		errCh := make(chan error, 1)
		goroutinelabels.NewGoroutine("cap_wait_test_gate_disable", "run cap wait for gate disable").StartSimple(func() {
			errCh <- runCAPWait(cmd, nil, proc)
		})

		awaitCAPWaitReady(t, readyCh)
		_, err = gov.StopGate(community.CAPGateStopOptions{
			StoppedBy:       "operator",
			Reason:          "operator took over",
			OperatorEngaged: true,
		})
		require.NoError(t, err)

		select {
		case err := <-errCh:
			require.NoError(t, err)
		case <-time.After(capWaitTestWakeTimeout):
			t.Fatal("timed out waiting for cap wait to exit on gate disable")
		}

		var payload capWaitPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.Equal(t, capWaitEventGateDisabled, payload.Event)
		assert.Equal(t, capWaitSourceCAPGate, payload.Source)
		assert.Equal(t, "operator took over", payload.NextStep)
		assert.NotEmpty(t, payload.Stage)
		assert.FileExists(t, filepath.Join(root, paths.ProjectDataDir, paths.StateDir, community.CAPGateStateFileName))
	})
}

func TestCAPWait_TimeoutFlagHandling(t *testing.T) {
	t.Run("default_timeout_is_10m", func(t *testing.T) {
		cmd := NewCAPWaitCmd()
		got, err := cmd.Flags().GetDuration(capFlagTimeout)
		require.NoError(t, err)
		assert.Equal(t, 10*time.Minute, got)
	})

	t.Run("explicit_8m_timeout_parsed", func(t *testing.T) {
		cmd := NewCAPWaitCmd()
		require.NoError(t, cmd.ParseFlags([]string{"--timeout", "8m"}))
		got, err := cmd.Flags().GetDuration(capFlagTimeout)
		require.NoError(t, err)
		assert.Equal(t, 8*time.Minute, got)
	})

	t.Run("negative_timeout_rejected", func(t *testing.T) {
		_, proc := newCAPWaitTestEnv(t)
		cmd := NewCAPWaitCmd()
		require.NoError(t, cmd.Flags().Set(capFlagTimeout, "-1s"))
		err := runCAPWait(cmd, nil, proc)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "non-negative")
	})

	t.Run("explicit_zero_timeout_waits_until_parent_cancel", func(t *testing.T) {
		_, proc := newCAPWaitTestEnv(t)
		cmd := NewCAPWaitCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)

		parentCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		cmd.SetContext(parentCtx)

		require.NoError(t, cmd.Flags().Set(capFlagTimeout, "0"))
		require.NoError(t, cmd.Flags().Set(capFlagPollInterval, "20ms"))
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))

		start := time.Now()
		require.NoError(t, runCAPWait(cmd, nil, proc))
		elapsed := time.Since(start)
		assert.GreaterOrEqual(t, elapsed, 60*time.Millisecond)
		assert.Less(t, elapsed, 2*time.Second)

		var payload capWaitPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &payload))
		assert.Equal(t, capWaitEventTimeout, payload.Event)
	})
}
