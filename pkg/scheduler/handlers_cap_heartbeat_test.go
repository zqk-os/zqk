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

package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func readCapHeartbeatEvidenceForTest(t *testing.T, root string) CAPHeartbeatEvidence {
	t.Helper()
	p := filepath.Join(root, paths.ProjectDataDir, capHeartbeatStateDirName, community.CAPHeartbeatLastFileName)
	data, err := fileutil.ReadFile(p)
	if err != nil {
		t.Fatalf("read cap_heartbeat_last.json: %v", err)
	}
	var ev CAPHeartbeatEvidence
	if err := json.Unmarshal(data, &ev); err != nil {
		t.Fatalf("unmarshal cap_heartbeat_last.json: %v", err)
	}
	return ev
}

func writeContinuationBudgetForTest(t *testing.T, root string, ts time.Time) {
	t.Helper()
	p := filepath.Join(root, paths.ProjectDataDir, capHeartbeatStateDirName, capHeartbeatContinuationBudgetFile)
	raw, err := json.Marshal(capHeartbeatContinuationBudget{
		LastTimestamp: ts.UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("marshal continuation_budget: %v", err)
	}
	if err := fileutil.WriteDurableStandardFile(p, raw); err != nil {
		t.Fatalf("write continuation_budget: %v", err)
	}
}

func startCapGateForTest(t *testing.T, root string, opts community.CAPGateStartOptions) {
	t.Helper()
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	if err != nil {
		t.Fatalf("NewCAPGovernor: %v", err)
	}
	if _, err := gov.StartGate(opts); err != nil {
		t.Fatalf("StartGate: %v", err)
	}
}

func TestCapHeartbeat_JobsPausedNotExempt(t *testing.T) {
	if isJobsPausedScheduleExemptBuiltin(CapHeartbeatJobID) {
		t.Fatalf("%s must NOT be exempt from jobs_paused", CapHeartbeatJobID)
	}
	var s *Scheduler
	if s.isJobsPausedScheduleExempt(CapHeartbeatJobID) {
		t.Fatalf("Scheduler.isJobsPausedScheduleExempt(%s) must be false", CapHeartbeatJobID)
	}
	if !HasJobTypeHandler(JobTypeCapHeartbeat) {
		t.Fatalf("expected %s to be registered in jobTypeHandlerRegistry", JobTypeCapHeartbeat)
	}
	if !envelopeTickDispatchJobTypeAllowed(JobTypeCapHeartbeat, false, nil) {
		t.Fatalf("expected %s to be in core envelope tick dispatch allowlist", JobTypeCapHeartbeat)
	}
	if envelopeTickDispatchHardDeny(JobTypeCapHeartbeat) {
		t.Fatalf("expected %s not to be hard-denied", JobTypeCapHeartbeat)
	}
}

func TestCapHeartbeat_SkippedPaused(t *testing.T) {
	root := t.TempDir()
	if err := SaveSchedulerConfig(root, &SchedulerConfig{
		Enabled:    true,
		JobsPaused: true,
	}); err != nil {
		t.Fatalf("SaveSchedulerConfig: %v", err)
	}
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:  primaryorch.AdapterClaudeCode,
		AgentID: "claude-code",
	})

	wakeCalled := false
	h := NewCapHeartbeatHandler(nil, root, nil)
	fixedNow := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return fixedNow }
	h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		wakeCalled = true
		return primaryorch.WakeResult{}, nil
	}

	if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if wakeCalled {
		t.Fatalf("expected wakeFn NOT to be called when jobs_paused=true")
	}

	ev := readCapHeartbeatEvidenceForTest(t, root)
	if ev.Outcome != CAPHeartbeatOutcomeSkippedPaused {
		t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedPaused)
	}
	if ev.JobID != CapHeartbeatJobID {
		t.Fatalf("job_id: got %q, want %q", ev.JobID, CapHeartbeatJobID)
	}
	if ev.Timestamp != fixedNow.Format(time.RFC3339) {
		t.Fatalf("timestamp: got %q, want %q", ev.Timestamp, fixedNow.Format(time.RFC3339))
	}
}

func TestCapHeartbeat_SkippedWindow_NormalAndMidnightWrap(t *testing.T) {
	cases := []struct {
		name           string
		now            time.Time
		envWindows     string
		metaWindows    string
		wantSkipped    bool
		wantWindowText string
	}{
		{
			name:           "normal window inside via env",
			now:            time.Date(2026, 12, 3, 12, 30, 0, 0, time.UTC),
			envWindows:     "09:00-17:00",
			wantSkipped:    true,
			wantWindowText: "09:00-17:00",
		},
		{
			name:        "normal window outside via env",
			now:         time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC),
			envWindows:  "09:00-17:00",
			wantSkipped: false,
		},
		{
			name:           "midnight wrap late night via metadata",
			now:            time.Date(2026, 12, 3, 23, 15, 0, 0, time.UTC),
			metaWindows:    "22:00-06:00",
			wantSkipped:    true,
			wantWindowText: "22:00-06:00",
		},
		{
			name:           "midnight wrap early morning via metadata",
			now:            time.Date(2026, 12, 4, 3, 45, 0, 0, time.UTC),
			metaWindows:    "22:00-06:00",
			wantSkipped:    true,
			wantWindowText: "22:00-06:00",
		},
		{
			name:        "midnight wrap midday outside",
			now:         time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
			metaWindows: "22:00-06:00",
			wantSkipped: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			startCapGateForTest(t, root, community.CAPGateStartOptions{
				Vendor:  primaryorch.AdapterClaudeCode,
				AgentID: "claude-code",
			})

			wakeCalled := false
			h := NewCapHeartbeatHandler(nil, root, nil)
			h.now = func() time.Time { return tc.now }
			h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
				wakeCalled = true
				return primaryorch.WakeResult{DeliveredTo: "claude_code:agent_feed:test"}, nil
			}

			job := &ScheduledJob{ID: CapHeartbeatJobID}
			if tc.envWindows != "" {
				job.EnvironmentVariables = map[string]string{EnvKeyCAPHeartbeatSkipWindows: tc.envWindows}
			}
			if tc.metaWindows != "" {
				job.Metadata = map[string]any{capHeartbeatMetadataSkipWindowsKey: tc.metaWindows}
			}

			if err := h.Execute(context.Background(), job); err != nil {
				t.Fatalf("Execute: %v", err)
			}

			ev := readCapHeartbeatEvidenceForTest(t, root)
			if tc.wantSkipped {
				if wakeCalled {
					t.Fatalf("expected wakeFn NOT to be called inside skip window")
				}
				if ev.Outcome != CAPHeartbeatOutcomeSkippedWindow {
					t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedWindow)
				}
				if !strings.Contains(ev.Reason, tc.wantWindowText) {
					t.Fatalf("expected reason %q to contain window %q", ev.Reason, tc.wantWindowText)
				}
			} else {
				if !wakeCalled {
					t.Fatalf("expected wakeFn to be called outside skip window")
				}
				if ev.Outcome != CAPHeartbeatOutcomeDispatched {
					t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeDispatched)
				}
			}
		})
	}
}

func TestCapHeartbeat_SkippedGateOff(t *testing.T) {
	t.Run("missing gate file", func(t *testing.T) {
		root := t.TempDir()
		wakeCalled := false
		h := NewCapHeartbeatHandler(nil, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			wakeCalled = true
			return primaryorch.WakeResult{}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if wakeCalled {
			t.Fatalf("expected wakeFn NOT to be called when gate file missing")
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeSkippedGateOff {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedGateOff)
		}
	})

	t.Run("gate explicitly disabled", func(t *testing.T) {
		root := t.TempDir()
		gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
		if err != nil {
			t.Fatalf("NewCAPGovernor: %v", err)
		}
		if _, err := gov.StopGate(community.CAPGateStopOptions{StoppedBy: "operator", Reason: "manual stop"}); err != nil {
			t.Fatalf("StopGate: %v", err)
		}

		wakeCalled := false
		h := NewCapHeartbeatHandler(nil, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			wakeCalled = true
			return primaryorch.WakeResult{}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if wakeCalled {
			t.Fatalf("expected wakeFn NOT to be called when gate disabled")
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeSkippedGateOff {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedGateOff)
		}
	})
}

func TestCapHeartbeat_SkippedOperatorEngaged(t *testing.T) {
	root := t.TempDir()
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:  primaryorch.AdapterClaudeCode,
		AgentID: "claude-code",
	})
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	if err != nil {
		t.Fatalf("NewCAPGovernor: %v", err)
	}
	if _, err := gov.SetOperatorEngaged(true, "operator", "human typing"); err != nil {
		t.Fatalf("SetOperatorEngaged: %v", err)
	}

	wakeCalled := false
	h := NewCapHeartbeatHandler(nil, root, nil)
	h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		wakeCalled = true
		return primaryorch.WakeResult{}, nil
	}

	if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if wakeCalled {
		t.Fatalf("expected wakeFn NOT to be called when operator_engaged=true")
	}
	ev := readCapHeartbeatEvidenceForTest(t, root)
	if ev.Outcome != CAPHeartbeatOutcomeSkippedOperatorEngaged {
		t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedOperatorEngaged)
	}
}

func TestCapHeartbeat_SkippedBusy(t *testing.T) {
	root := t.TempDir()
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:  primaryorch.AdapterClaudeCode,
		AgentID: "claude-code",
	})

	fixedNow := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	// Continuation happened 45s ago (< default 120s threshold).
	writeContinuationBudgetForTest(t, root, fixedNow.Add(-45*time.Second))

	wakeCalled := false
	h := NewCapHeartbeatHandler(nil, root, nil)
	h.now = func() time.Time { return fixedNow }
	h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		wakeCalled = true
		return primaryorch.WakeResult{DeliveredTo: "claude_code:agent_feed:test"}, nil
	}

	if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if wakeCalled {
		t.Fatalf("expected wakeFn NOT to be called when continuation is within idle threshold")
	}
	ev := readCapHeartbeatEvidenceForTest(t, root)
	if ev.Outcome != CAPHeartbeatOutcomeSkippedBusy {
		t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedBusy)
	}

	// Override idle threshold to 30s via job env -> 45s ago is now idle and should dispatch!
	jobOverride := &ScheduledJob{
		ID: CapHeartbeatJobID,
		EnvironmentVariables: map[string]string{
			EnvKeyCAPHeartbeatIdleSeconds: "30",
		},
	}
	if err := h.Execute(context.Background(), jobOverride); err != nil {
		t.Fatalf("Execute with override: %v", err)
	}
	if !wakeCalled {
		t.Fatalf("expected wakeFn to be called when elapsed > overridden idle threshold")
	}
	ev2 := readCapHeartbeatEvidenceForTest(t, root)
	if ev2.Outcome != CAPHeartbeatOutcomeDispatched {
		t.Fatalf("outcome after override: got %q, want %q", ev2.Outcome, CAPHeartbeatOutcomeDispatched)
	}
}

func TestCapHeartbeat_Dispatched_GenericBindingAndOverlay(t *testing.T) {
	t.Run("generic binding from primary_orchestrator.json without vendor overlay", func(t *testing.T) {
		root := t.TempDir()
		if err := primaryorch.WriteBinding(root, primaryorch.Binding{
			SchemaVersion: primaryorch.SchemaVersion,
			AgentID:       "peer-tpm-01",
			Adapter:       primaryorch.AdapterNoop,
		}); err != nil {
			t.Fatalf("WriteBinding: %v", err)
		}
		// Write enabled CAPGateState with empty vendor/agent_id so LoadBinding governs.
		gatePath := filepath.Join(root, paths.ProjectDataDir, capHeartbeatStateDirName, community.CAPGateStateFileName)
		rawGate, err := json.Marshal(community.CAPGateState{Enabled: true})
		if err != nil {
			t.Fatalf("marshal gate: %v", err)
		}
		if err := fileutil.WriteDurableStandardFile(gatePath, rawGate); err != nil {
			t.Fatalf("write gate: %v", err)
		}

		// Use default wakeFn (dispatches through primaryorch.ResolveAdapter -> NoopAdapter).
		h := NewCapHeartbeatHandler(nil, root, nil)
		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}

		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeDispatched {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeDispatched)
		}
		if ev.Vendor != primaryorch.AdapterNoop {
			t.Fatalf("vendor: got %q, want %q", ev.Vendor, primaryorch.AdapterNoop)
		}
		if ev.AgentID != "peer-tpm-01" {
			t.Fatalf("agent_id: got %q, want %q", ev.AgentID, "peer-tpm-01")
		}
		if ev.DeliveredTo == "" {
			t.Fatalf("expected non-empty delivered_to from noop adapter")
		}
	})

	t.Run("claude_code adapter specialization via CAPGateState overlay", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:       primaryorch.AdapterClaudeCode,
			AgentID:      "claude-lead-01",
			SessionID:    "sess-xyz-99",
			DispatchMode: primaryorch.ClaudeDispatchModeHeadless,
		})

		fixedNow := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
		// Old continuation (> 120s ago) should not block dispatch.
		writeContinuationBudgetForTest(t, root, fixedNow.Add(-5*time.Minute))

		var gotBinding primaryorch.Binding
		var gotReq primaryorch.WakeRequest
		h := NewCapHeartbeatHandler(nil, root, nil)
		h.now = func() time.Time { return fixedNow }
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			gotBinding = b
			gotReq = req
			return primaryorch.WakeResult{
				AgentID:     b.AgentID,
				Adapter:     b.Adapter,
				DeliveredTo: "claude_code:headless:resume:sess-xyz-99",
			}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}

		if gotBinding.Adapter != primaryorch.AdapterClaudeCode {
			t.Fatalf("binding.Adapter: got %q, want %q", gotBinding.Adapter, primaryorch.AdapterClaudeCode)
		}
		if gotBinding.AgentID != "claude-lead-01" {
			t.Fatalf("binding.AgentID: got %q, want %q", gotBinding.AgentID, "claude-lead-01")
		}
		if gotBinding.SessionID != "sess-xyz-99" {
			t.Fatalf("binding.SessionID: got %q, want %q", gotBinding.SessionID, "sess-xyz-99")
		}
		if gotBinding.DispatchMode != primaryorch.ClaudeDispatchModeHeadless {
			t.Fatalf("binding.DispatchMode: got %q, want %q", gotBinding.DispatchMode, primaryorch.ClaudeDispatchModeHeadless)
		}
		if gotReq.TaskID != CapHeartbeatJobID {
			t.Fatalf("req.TaskID: got %q, want %q", gotReq.TaskID, CapHeartbeatJobID)
		}
		if strings.TrimSpace(gotReq.Message) == "" {
			t.Fatalf("expected non-empty wake message")
		}

		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeDispatched {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeDispatched)
		}
		if ev.Vendor != primaryorch.AdapterClaudeCode {
			t.Fatalf("vendor: got %q, want %q", ev.Vendor, primaryorch.AdapterClaudeCode)
		}
		if ev.AgentID != "claude-lead-01" {
			t.Fatalf("agent_id: got %q, want %q", ev.AgentID, "claude-lead-01")
		}
		if ev.DispatchMode != primaryorch.ClaudeDispatchModeHeadless {
			t.Fatalf("dispatch_mode: got %q, want %q", ev.DispatchMode, primaryorch.ClaudeDispatchModeHeadless)
		}
		if ev.DeliveredTo != "claude_code:headless:resume:sess-xyz-99" {
			t.Fatalf("delivered_to: got %q, want %q", ev.DeliveredTo, "claude_code:headless:resume:sess-xyz-99")
		}
		if ev.NextStep == "" {
			t.Fatalf("expected non-empty next_step in evidence")
		}
	})
}

func TestCapHeartbeat_Error(t *testing.T) {
	root := t.TempDir()
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:  primaryorch.AdapterClaudeCode,
		AgentID: "claude-code",
	})

	boom := errors.New("adapter transport unreachable")
	h := NewCapHeartbeatHandler(nil, root, nil)
	h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		return primaryorch.WakeResult{}, boom
	}

	err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID})
	if !errors.Is(err, boom) {
		t.Fatalf("expected error %v, got %v", boom, err)
	}

	ev := readCapHeartbeatEvidenceForTest(t, root)
	if ev.Outcome != CAPHeartbeatOutcomeError {
		t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeError)
	}
	if !strings.Contains(ev.Reason, boom.Error()) {
		t.Fatalf("reason: got %q, want substring %q", ev.Reason, boom.Error())
	}
}

func TestCapHeartbeat_HourlyDispatchBudget(t *testing.T) {
	root := t.TempDir()
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:  primaryorch.AdapterClaudeCode,
		AgentID: "claude-code",
	})

	now := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	dispatches := 0
	h := NewCapHeartbeatHandler(nil, root, nil)
	h.now = func() time.Time { return now }
	h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		dispatches++
		return primaryorch.WakeResult{
			DeliveredTo:       "claude_code:headless:continue",
			PermissionPosture: "permission_mode=plan",
		}, nil
	}

	job := &ScheduledJob{
		ID: CapHeartbeatJobID,
		EnvironmentVariables: map[string]string{
			EnvKeyCAPHeartbeatMaxDispatchesPerHour: "2",
		},
	}

	// Dispatch 1 and 2 succeed within the hour.
	for i := 0; i < 2; i++ {
		if err := h.Execute(context.Background(), job); err != nil {
			t.Fatalf("Execute #%d: %v", i+1, err)
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeDispatched {
			t.Fatalf("Execute #%d outcome: got %q, want %q", i+1, ev.Outcome, CAPHeartbeatOutcomeDispatched)
		}
		if ev.PermissionPosture != "permission_mode=plan" {
			t.Fatalf("Execute #%d permission_posture: got %q, want %q", i+1, ev.PermissionPosture, "permission_mode=plan")
		}
		now = now.Add(5 * time.Minute)
	}
	if dispatches != 2 {
		t.Fatalf("dispatches: got %d, want 2", dispatches)
	}

	// Dispatch 3 within the same hour must be skipped_budget_exhausted.
	if err := h.Execute(context.Background(), job); err != nil {
		t.Fatalf("Execute #3: %v", err)
	}
	if dispatches != 2 {
		t.Fatalf("expected no wake when budget exhausted, got %d dispatches", dispatches)
	}
	ev := readCapHeartbeatEvidenceForTest(t, root)
	if ev.Outcome != CAPHeartbeatOutcomeSkippedBudgetExhausted {
		t.Fatalf("Execute #3 outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedBudgetExhausted)
	}

	// Advance past 1 hour: rolling window expires and dispatch succeeds again.
	now = now.Add(65 * time.Minute)
	if err := h.Execute(context.Background(), job); err != nil {
		t.Fatalf("Execute #4 after window expiry: %v", err)
	}
	if dispatches != 3 {
		t.Fatalf("dispatches after window expiry: got %d, want 3", dispatches)
	}
	ev = readCapHeartbeatEvidenceForTest(t, root)
	if ev.Outcome != CAPHeartbeatOutcomeDispatched {
		t.Fatalf("Execute #4 outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeDispatched)
	}
}

func TestCapHeartbeat_PermissionPosturePropagatedFromGate(t *testing.T) {
	root := t.TempDir()
	startCapGateForTest(t, root, community.CAPGateStartOptions{
		Vendor:         primaryorch.AdapterClaudeCode,
		AgentID:        "claude-lead",
		SessionID:      "sess-perm-42",
		DispatchMode:   primaryorch.ClaudeDispatchModeHeadless,
		PermissionMode: "acceptEdits",
		AllowedTools:   []string{"Read", "Edit"},
	})

	var gotBinding primaryorch.Binding
	h := NewCapHeartbeatHandler(nil, root, nil)
	h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
		gotBinding = b
		return primaryorch.WakeResult{
			DeliveredTo:       "claude_code:headless:resume:sess-perm-42",
			PermissionPosture: "permission_mode=acceptEdits;allowed_tools=Read,Edit",
		}, nil
	}

	if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if gotBinding.PermissionMode != "acceptEdits" {
		t.Fatalf("binding.PermissionMode = %q, want %q", gotBinding.PermissionMode, "acceptEdits")
	}
	if len(gotBinding.AllowedTools) != 2 || gotBinding.AllowedTools[0] != "Read" || gotBinding.AllowedTools[1] != "Edit" {
		t.Fatalf("binding.AllowedTools = %#v, want [Read Edit]", gotBinding.AllowedTools)
	}
	ev := readCapHeartbeatEvidenceForTest(t, root)
	if ev.PermissionPosture != "permission_mode=acceptEdits;allowed_tools=Read,Edit" {
		t.Fatalf("ev.PermissionPosture = %q, want %q", ev.PermissionPosture, "permission_mode=acceptEdits;allowed_tools=Read,Edit")
	}
}

func TestCapHeartbeat_StrongerBusyDetection(t *testing.T) {
	t.Run("operator_activity.json within threshold skips as busy", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:  primaryorch.AdapterClaudeCode,
			AgentID: "claude-code",
		})
		fixedNow := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
		opPath := filepath.Join(root, paths.ProjectDataDir, capHeartbeatStateDirName, capHeartbeatOperatorActivityFile)
		raw, err := json.Marshal(capHeartbeatOperatorActivity{
			LastActivityAt: fixedNow.Add(-30 * time.Second).Format(time.RFC3339),
		})
		if err != nil {
			t.Fatalf("marshal operator_activity: %v", err)
		}
		if err := fileutil.WriteDurableStandardFile(opPath, raw); err != nil {
			t.Fatalf("write operator_activity: %v", err)
		}

		wakeCalled := false
		h := NewCapHeartbeatHandler(nil, root, nil)
		h.now = func() time.Time { return fixedNow }
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			wakeCalled = true
			return primaryorch.WakeResult{}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if wakeCalled {
			t.Fatalf("expected wakeFn NOT to be called when operator_activity.json is recent")
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeSkippedBusy {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedBusy)
		}
		if !strings.Contains(ev.Reason, "operator activity") {
			t.Fatalf("reason: got %q, want to mention operator activity", ev.Reason)
		}
	})

	t.Run("active_turn.lock present skips as busy", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:  primaryorch.AdapterClaudeCode,
			AgentID: "claude-code",
		})
		lockPath := paths.AgentRuntimeFile(root, capHeartbeatActiveTurnLockFile)
		if err := fileutil.WriteDurableStandardFile(lockPath, []byte("pid=1234\n")); err != nil {
			t.Fatalf("write active_turn.lock: %v", err)
		}

		wakeCalled := false
		h := NewCapHeartbeatHandler(nil, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			wakeCalled = true
			return primaryorch.WakeResult{}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if wakeCalled {
			t.Fatalf("expected wakeFn NOT to be called when active_turn.lock is present")
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeSkippedBusy {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedBusy)
		}
		if !strings.Contains(ev.Reason, "active turn lock") {
			t.Fatalf("reason: got %q, want to mention active turn lock", ev.Reason)
		}
	})
}

func TestCapHeartbeat_HostDrivenStageProgression(t *testing.T) {
	t.Run("holds grooming without delivery then advances and journals on delivery", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:       community.DefaultCAPGateVendor,
			AgentID:      "host-seat-1",
			DispatchMode: community.CAPDispatchModeAgentFeed,
		})
		whatsnext.EnsureCAPStage(root, "cap_stage_grooming")

		mStorage := &mockCapStorage{listed: map[string][]map[string]any{
			objects.KindPriorityPlan:  {},
			objects.KindBacklogItem:   {},
			objects.KindStrategicPlan: {},
		}}

		h := NewCapHeartbeatHandler(mStorage, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
		}

		// Tick 1: no grooming artifacts yet -> holds at cap_stage_grooming, records pending attempt=1.
		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute tick 1: %v", err)
		}
		if got := whatsnext.PeekCAPStage(root); got != "cap_stage_grooming" {
			t.Fatalf("tick 1 stage: got %q, want cap_stage_grooming", got)
		}
		if _, ok := whatsnext.LastCapAdvanceJournalEntry(root); ok {
			t.Fatalf("expected no advance journal entry before delivery")
		}
		snap := InspectCAPStageState(root, "cap_stage_grooming")
		if snap.Attempts != 1 {
			t.Fatalf("tick 1 attempts: got %d, want 1", snap.Attempts)
		}

		// Simulate host-session delivery: TPM creates a planned BLI and updates plan after stage entry.
		deliveredAt := time.Now().UTC().Add(2 * time.Second).Format(time.RFC3339)
		mStorage.listed[objects.KindPriorityPlan] = []map[string]any{
			{
				objects.FieldKeyID:        "PRI-HOST-001",
				objects.FieldKeyStatus:    objects.ObjectStatusInProgress,
				objects.FieldKeyUpdatedAt: deliveredAt,
			},
		}
		mStorage.listed[objects.KindBacklogItem] = []map[string]any{
			{
				objects.FieldKeyID:        "BLI-HOST-001",
				objects.FieldKeyStatus:    objects.ObjectStatusPlanned,
				objects.FieldKeyUpdatedAt: deliveredAt,
			},
		}

		// Tick 2: delivery criteria met -> advances cap_cycle to cap_stage_orchestrating and journals it.
		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute tick 2: %v", err)
		}
		if got := whatsnext.PeekCAPStage(root); got != "cap_stage_orchestrating" {
			t.Fatalf("tick 2 stage: got %q, want cap_stage_orchestrating", got)
		}
		entry, ok := whatsnext.LastCapAdvanceJournalEntry(root)
		if !ok {
			t.Fatalf("expected cap_advance_journal.jsonl entry after stage advance")
		}
		if entry.CompletedStage != "cap_stage_grooming" || entry.NextStage != "cap_stage_orchestrating" {
			t.Fatalf("unexpected journal transition: %+v", entry)
		}
		if entry.Source != CAPStageDriverHeartbeat {
			t.Fatalf("journal source: got %q, want %q", entry.Source, CAPStageDriverHeartbeat)
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Stage != "cap_stage_orchestrating" || ev.StageAdvancedTo != "cap_stage_orchestrating" {
			t.Fatalf("unexpected heartbeat evidence stage fields: %+v", ev)
		}
	})

	t.Run("advances stage even when host seat is busy", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:       community.DefaultCAPGateVendor,
			AgentID:      "host-seat-1",
			DispatchMode: community.CAPDispatchModeAgentFeed,
		})
		whatsnext.EnsureCAPStage(root, "cap_stage_orchestrating")

		entered := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
		orch := &CapOrchestratorHandler{projectRoot: root}
		orch.writeStateFile(CapStagePendingFile, CapStagePending{
			Stage:     "cap_stage_orchestrating",
			EnteredAt: entered,
			Attempts:  1,
		})

		lockPath := paths.AgentRuntimeFile(root, capHeartbeatActiveTurnLockFile)
		if err := fileutil.WriteDurableStandardFile(lockPath, []byte("pid=9999\n")); err != nil {
			t.Fatalf("write active_turn.lock: %v", err)
		}

		mStorage := &mockCapStorage{listed: map[string][]map[string]any{
			objects.KindBacklogItem: {
				{objects.FieldKeyID: "BLI-1", objects.FieldKeyStatus: objects.ObjectStatusInProgress},
			},
			objects.KindAgentTask: {
				{
					objects.FieldKeyID:        "ATK-1",
					objects.FieldKeyStatus:    objects.ObjectStatusImplemented,
					objects.FieldKeyUpdatedAt: time.Now().UTC().Format(time.RFC3339),
				},
			},
		}}

		wakeCalled := false
		h := NewCapHeartbeatHandler(mStorage, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			wakeCalled = true
			return primaryorch.WakeResult{}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if wakeCalled {
			t.Fatalf("expected wakeFn not to be called while busy")
		}
		if got := whatsnext.PeekCAPStage(root); got != "cap_stage_review" {
			t.Fatalf("stage: got %q, want cap_stage_review", got)
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeSkippedBusy {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedBusy)
		}
		if ev.StageAdvancedTo != "cap_stage_review" {
			t.Fatalf("stage_advanced_to: got %q, want cap_stage_review", ev.StageAdvancedTo)
		}
	})

	t.Run("defers stage advancement when SCH-cap-orchestrator is enabled", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:       community.DefaultCAPGateVendor,
			AgentID:      "host-seat-1",
			DispatchMode: community.CAPDispatchModeAgentFeed,
		})
		whatsnext.EnsureCAPStage(root, "cap_stage_orchestrating")

		mStorage := &mockCapStorage{
			byID: map[string]map[string]any{
				CapOrchestratorJobID: {
					objects.FieldKeyID:                 CapOrchestratorJobID,
					objects.FieldKeyKind:               objects.KindSchedulerJob,
					objects.FieldKeyScheduleExpression: "*/15 * * * *",
					capHeartbeatFieldEnabled:           true,
				},
			},
			listed: map[string][]map[string]any{
				objects.KindBacklogItem: {
					{objects.FieldKeyID: "BLI-1", objects.FieldKeyStatus: objects.ObjectStatusInProgress},
				},
				objects.KindAgentTask: {
					{
						objects.FieldKeyID:        "ATK-1",
						objects.FieldKeyStatus:    objects.ObjectStatusImplemented,
						objects.FieldKeyUpdatedAt: time.Now().UTC().Format(time.RFC3339),
					},
				},
			},
		}

		h := NewCapHeartbeatHandler(mStorage, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if got := whatsnext.PeekCAPStage(root); got != "cap_stage_orchestrating" {
			t.Fatalf("expected stage to remain cap_stage_orchestrating when orchestrator is enabled, got %q", got)
		}
		if _, ok := whatsnext.LastCapAdvanceJournalEntry(root); ok {
			t.Fatalf("expected heartbeat not to journal advance when SCH-cap-orchestrator is enabled")
		}
	})
}

func TestCapHeartbeat_NextStepPrioritizesShovelReadyPlanBLIs(t *testing.T) {
	seedDraftPlaneAmbience := func(t *testing.T, root string) {
		t.Helper()
		// Seed a fresh system-check cache so CompileFillItem reaches the draft-plane fill branch.
		checkPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "system-check.json")
		if err := fileutil.WriteDurableStandardFile(checkPath, []byte(`{"summary":{"total_issues":0}}`+"\n")); err != nil {
			t.Fatalf("write system-check.json: %v", err)
		}
		// Seed a draft-plane object so DraftPlaneTotal > 0 and CompileFillItem returns draft sweep.
		draftPath := filepath.Join(root, paths.ProjectDataDir, "object_drafts", "backlog_items", "BLI-DRAFT-001.yaml")
		if err := fileutil.WriteDurableStandardFile(draftPath, []byte("id: BLI-DRAFT-001\nstatus: draft\n")); err != nil {
			t.Fatalf("write draft file: %v", err)
		}
	}

	t.Run("prefers_shovel_ready_plan_blis_over_draft_housekeeping", func(t *testing.T) {
		root := t.TempDir()
		seedDraftPlaneAmbience(t, root)
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:       community.DefaultCAPGateVendor,
			AgentID:      "host-seat-1",
			DispatchMode: community.CAPDispatchModeAgentFeed,
		})

		planID := "PRI-1458-001"
		mStorage := &mockCapStorage{
			byID: map[string]map[string]any{
				planID: {
					objects.FieldKeyID:     planID,
					objects.FieldKeyKind:   objects.KindPriorityPlan,
					objects.FieldKeyTitle:  "Wave 2 Execution Plan",
					objects.FieldKeyStatus: objects.ObjectStatusInProgress,
				},
			},
			listed: map[string][]map[string]any{
				objects.KindPriorityPlan: {
					{
						objects.FieldKeyID:     planID,
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "Wave 2 Execution Plan",
						objects.FieldKeyStatus: objects.ObjectStatusInProgress,
					},
				},
				objects.KindBacklogItem: {
					{
						objects.FieldKeyID:              "BLI-1458-A",
						objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
						objects.FieldKeyPriorityPlanRef: planID,
					},
					{
						objects.FieldKeyID:              "BLI-1458-B",
						objects.FieldKeyStatus:          objects.ObjectStatusOpen,
						objects.FieldKeyPriorityPlanRef: "priority_plan:" + planID,
					},
					{
						objects.FieldKeyID:              "BLI-1458-DONE",
						objects.FieldKeyStatus:          objects.ObjectStatusCompleted,
						objects.FieldKeyPriorityPlanRef: planID,
					},
					{
						objects.FieldKeyID:              "BLI-OTHER-PLAN",
						objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
						objects.FieldKeyPriorityPlanRef: "PRI-OTHER-999",
					},
				},
			},
		}

		var gotReq primaryorch.WakeRequest
		h := NewCapHeartbeatHandler(mStorage, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			gotReq = req
			return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}

		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeDispatched {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeDispatched)
		}
		if ev.PlanID != planID {
			t.Fatalf("plan_id: got %q, want %q", ev.PlanID, planID)
		}
		if !strings.Contains(ev.NextStep, "claim/orchestrate plan "+planID) {
			t.Fatalf("expected next_step to recommend claiming/orchestrating plan BLIs, got %q", ev.NextStep)
		}
		if !strings.Contains(ev.NextStep, "2 shovel-ready BLIs: BLI-1458-A, BLI-1458-B") {
			t.Fatalf("expected next_step to list 2 shovel-ready BLIs, got %q", ev.NextStep)
		}
		if strings.Contains(ev.NextStep, "BLI-1458-DONE") || strings.Contains(ev.NextStep, "BLI-OTHER-PLAN") {
			t.Fatalf("next_step must exclude completed or foreign-plan BLIs, got %q", ev.NextStep)
		}
		if strings.Contains(ev.NextStep, "draft sweep") {
			t.Fatalf("next_step must not fall back to draft-plane housekeeping when plan has shovel-ready BLIs, got %q", ev.NextStep)
		}
		if !strings.Contains(gotReq.Message, ev.NextStep) {
			t.Fatalf("wake message %q should contain prioritized next_step %q", gotReq.Message, ev.NextStep)
		}
	})

	t.Run("prefers_active_agent_tasks_over_draft_housekeeping", func(t *testing.T) {
		root := t.TempDir()
		seedDraftPlaneAmbience(t, root)
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:       community.DefaultCAPGateVendor,
			AgentID:      "host-seat-1",
			DispatchMode: community.CAPDispatchModeAgentFeed,
		})

		planID := "PRI-1458-002"
		mStorage := &mockCapStorage{
			listed: map[string][]map[string]any{
				objects.KindPriorityPlan: {
					{
						objects.FieldKeyID:     planID,
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "In-Flight Task Plan",
						objects.FieldKeyStatus: objects.ObjectStatusInProgress,
					},
				},
				objects.KindBacklogItem: {
					{
						objects.FieldKeyID:              "BLI-1458-C",
						objects.FieldKeyStatus:          objects.ObjectStatusCompleted,
						objects.FieldKeyPriorityPlanRef: planID,
					},
				},
				objects.KindAgentTask: {
					{
						objects.FieldKeyID:             "ATK-1458-1",
						objects.FieldKeyStatus:         objects.ObjectStatusInProgress,
						objects.FieldKeyBacklogItemRef: "BLI-1458-C",
					},
				},
			},
		}

		h := NewCapHeartbeatHandler(mStorage, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}

		ev := readCapHeartbeatEvidenceForTest(t, root)
		if !strings.Contains(ev.NextStep, "1 active agent tasks: ATK-1458-1") {
			t.Fatalf("expected next_step to reference active agent task, got %q", ev.NextStep)
		}
		if strings.Contains(ev.NextStep, "draft sweep") {
			t.Fatalf("next_step must not fall back to draft sweep while plan has active agent tasks, got %q", ev.NextStep)
		}
	})

	t.Run("falls_back_to_fill_when_plan_has_no_actionable_work", func(t *testing.T) {
		root := t.TempDir()
		seedDraftPlaneAmbience(t, root)
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:       community.DefaultCAPGateVendor,
			AgentID:      "host-seat-1",
			DispatchMode: community.CAPDispatchModeAgentFeed,
		})

		planID := "PRI-1458-003"
		mStorage := &mockCapStorage{
			listed: map[string][]map[string]any{
				objects.KindPriorityPlan: {
					{
						objects.FieldKeyID:     planID,
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "Empty Plan",
						objects.FieldKeyStatus: objects.ObjectStatusInProgress,
					},
				},
				objects.KindBacklogItem: {
					{
						objects.FieldKeyID:              "BLI-1458-DONE",
						objects.FieldKeyStatus:          objects.ObjectStatusCompleted,
						objects.FieldKeyPriorityPlanRef: planID,
					},
				},
			},
		}

		h := NewCapHeartbeatHandler(mStorage, root, nil)
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}

		ev := readCapHeartbeatEvidenceForTest(t, root)
		if !strings.Contains(ev.NextStep, "continue plan "+planID+" (fill:") {
			t.Fatalf("expected fallback to fill hint when plan has no actionable work, got %q", ev.NextStep)
		}
	})
}

func TestCapHeartbeat_PerSeatBudgetPreventsPeerFalseSkippedBusy(t *testing.T) {
	fixedNow := time.Date(2026, 12, 16, 21, 40, 0, 0, time.UTC)

	t.Run("peer_global_and_peer_seat_activity_do_not_mask_idle_cursor_tpm", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:  primaryorch.AdapterClaudeCode,
			AgentID: "cursor-tpm",
		})

		stateDir := filepath.Join(root, paths.ProjectDataDir, capHeartbeatStateDirName)
		// cursor-tpm's own seat budget is stale (10 minutes ago -> idle).
		seatRaw, err := json.Marshal(capHeartbeatContinuationBudget{
			LastTimestamp: fixedNow.Add(-10 * time.Minute).Format(time.RFC3339),
			AgentID:       "cursor-tpm",
		})
		if err != nil {
			t.Fatalf("marshal seat budget: %v", err)
		}
		if err := fileutil.WriteDurableStandardFile(filepath.Join(stateDir, capHeartbeatContinuationBudgetPrefix+"cursor-tpm"+capHeartbeatContinuationBudgetSuffix), seatRaw); err != nil {
			t.Fatalf("write cursor-tpm seat budget: %v", err)
		}

		// Peer wrote both global continuation_budget.json and its own seat file 14s ago.
		writeContinuationBudgetForTest(t, root, fixedNow.Add(-14*time.Second))
		peerRaw, err := json.Marshal(capHeartbeatContinuationBudget{
			LastTimestamp: fixedNow.Add(-14 * time.Second).Format(time.RFC3339),
			AgentID:       "claude-peer",
		})
		if err != nil {
			t.Fatalf("marshal peer budget: %v", err)
		}
		if err := fileutil.WriteDurableStandardFile(filepath.Join(stateDir, capHeartbeatContinuationBudgetPrefix+"claude-peer"+capHeartbeatContinuationBudgetSuffix), peerRaw); err != nil {
			t.Fatalf("write peer budget: %v", err)
		}

		dispatched := false
		h := NewCapHeartbeatHandler(nil, root, nil)
		h.now = func() time.Time { return fixedNow }
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			dispatched = true
			return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !dispatched {
			t.Fatalf("expected cursor-tpm wake to dispatch despite recent peer continuation activity")
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeDispatched {
			t.Fatalf("outcome: got %q, want %q (reason=%q)", ev.Outcome, CAPHeartbeatOutcomeDispatched, ev.Reason)
		}
	})

	t.Run("foreign_agent_tagged_global_budget_ignored_when_seat_file_absent", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:  primaryorch.AdapterClaudeCode,
			AgentID: "cursor-tpm",
		})

		stateDir := filepath.Join(root, paths.ProjectDataDir, capHeartbeatStateDirName)
		foreignRaw, err := json.Marshal(capHeartbeatContinuationBudget{
			LastTimestamp: fixedNow.Add(-10 * time.Second).Format(time.RFC3339),
			AgentID:       "antigravity-peer",
		})
		if err != nil {
			t.Fatalf("marshal foreign global budget: %v", err)
		}
		if err := fileutil.WriteDurableStandardFile(filepath.Join(stateDir, capHeartbeatContinuationBudgetFile), foreignRaw); err != nil {
			t.Fatalf("write foreign global budget: %v", err)
		}

		dispatched := false
		h := NewCapHeartbeatHandler(nil, root, nil)
		h.now = func() time.Time { return fixedNow }
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			dispatched = true
			return primaryorch.WakeResult{Adapter: b.Adapter, DeliveredTo: "agent_feed"}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !dispatched {
			t.Fatalf("expected foreign-seat global budget to be ignored for cursor-tpm")
		}
	})

	t.Run("target_seat_recent_budget_still_skips_busy", func(t *testing.T) {
		root := t.TempDir()
		startCapGateForTest(t, root, community.CAPGateStartOptions{
			Vendor:  primaryorch.AdapterClaudeCode,
			AgentID: "cursor-tpm",
		})

		stateDir := filepath.Join(root, paths.ProjectDataDir, capHeartbeatStateDirName)
		seatRaw, err := json.Marshal(capHeartbeatContinuationBudget{
			LastTimestamp: fixedNow.Add(-20 * time.Second).Format(time.RFC3339),
			AgentID:       "cursor-tpm",
		})
		if err != nil {
			t.Fatalf("marshal seat budget: %v", err)
		}
		if err := fileutil.WriteDurableStandardFile(filepath.Join(stateDir, capHeartbeatContinuationBudgetPrefix+"cursor-tpm"+capHeartbeatContinuationBudgetSuffix), seatRaw); err != nil {
			t.Fatalf("write cursor-tpm seat budget: %v", err)
		}

		h := NewCapHeartbeatHandler(nil, root, nil)
		h.now = func() time.Time { return fixedNow }
		h.wakeFn = func(ctx context.Context, projectRoot string, b primaryorch.Binding, req primaryorch.WakeRequest) (primaryorch.WakeResult, error) {
			t.Fatalf("wakeFn should not be called when target seat is actively continuing")
			return primaryorch.WakeResult{}, nil
		}

		if err := h.Execute(context.Background(), &ScheduledJob{ID: CapHeartbeatJobID}); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		ev := readCapHeartbeatEvidenceForTest(t, root)
		if ev.Outcome != CAPHeartbeatOutcomeSkippedBusy {
			t.Fatalf("outcome: got %q, want %q", ev.Outcome, CAPHeartbeatOutcomeSkippedBusy)
		}
	})
}
