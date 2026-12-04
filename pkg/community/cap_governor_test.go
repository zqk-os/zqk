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

package community_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestCAPGovernor_StaticFloorInvariant (CRIT-1794446126954083000-6a3b0a6a)
// Verifies marker creation, validation, activation, deactivation, and filesystem security bounds.
func TestCAPGovernor_StaticFloorInvariant(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cap_governor_test",
	})
	root := proj.Root

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		AgentID:     "test-agent-seat-1",
		Vendor:      "antigravity",
	})
	require.NoError(t, err)
	require.NotNil(t, gov)

	expectedMarker := filepath.Join(root, paths.ProjectDataDir, "state", community.CAPLoopMarkerFileName)
	assert.Equal(t, expectedMarker, gov.MarkerPath())

	// Initially inactive
	assert.False(t, gov.IsActive())

	// Activate marker
	require.NoError(t, gov.Activate())
	assert.True(t, gov.IsActive())

	// Verify marker file contents
	content, err := fileutil.ReadFile(gov.MarkerPath())
	require.NoError(t, err)
	assert.Contains(t, string(content), "active:pid=")
	assert.Contains(t, string(content), "agent=test-agent-seat-1")

	// Deactivate marker
	require.NoError(t, gov.Deactivate())
	assert.False(t, gov.IsActive())
}

// TestCAPGovernor_OperationalDynamicProof (CRIT-1794446126954083000-6a3b0a6a)
// Verifies dynamic inspection with active priority plans, auto-healing of missing markers,
// and decision propagation.
func TestCAPGovernor_OperationalDynamicProof(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_governor_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		AgentID:     "swarm-coordinator-1",
		Vendor:      "antigravity",
	})
	require.NoError(t, err)

	// Case 1: Inactive system (no marker, no active plan)
	status, err := gov.Inspect(context.Background(), secCtx, fs)
	require.NoError(t, err)
	assert.False(t, status.ShouldContinue)
	assert.False(t, status.MarkerPresent)
	assert.Empty(t, status.ActivePlanID)

	// Case 2: Seed active priority plan in kernel CAS
	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GOV-TEST-107",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Cycle 107 Test Plan",
		objects.FieldKeyDescription:   "Advance autonomous progression",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	// Dynamic Proof: Inspect detects active plan and auto-heals missing marker
	status, err = gov.Inspect(context.Background(), secCtx, fs)
	require.NoError(t, err)
	assert.True(t, status.ShouldContinue)
	assert.True(t, status.MarkerPresent)
	assert.Equal(t, "PRI-GOV-TEST-107", status.ActivePlanID)
	assert.Contains(t, status.DecisionReason, "Active priority plan in progress")
	assert.True(t, gov.IsActive(), "Marker must be auto-healed when active plan is in progress")
}

// TestCAPGovernor_NegativeBoundaryAndErrorRecovery (CRIT-1794446126954084000-d831b372)
// Verifies rejection of invalid project roots, quarantine of stale markers, and idempotent deactivations.
func TestCAPGovernor_NegativeBoundaryAndErrorRecovery(t *testing.T) {
	// Boundary 1: Empty project root must fail
	if _, badErr := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: ""}); badErr == nil {
		t.Fatal("expected error on empty project root")
	}

	testDir := t.TempDir()
	gov, initErr := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: testDir,
		AgentID:     "adversarial-edge-seat",
	})
	if initErr != nil {
		t.Fatalf("failed init: %v", initErr)
	}

	// Boundary 2: Idempotent deactivation on nonexistent marker
	if deactErr := gov.Deactivate(); deactErr != nil {
		t.Fatalf("unexpected deact error: %v", deactErr)
	}

	// Boundary 3: Stale marker detection and quarantine
	if actErr := gov.Activate(); actErr != nil {
		t.Fatalf("unexpected act error: %v", actErr)
	}
	if !gov.IsActive() {
		t.Fatal("expected active marker")
	}

	// Backdate the marker file modtime by 48 hours
	staleTime := time.Now().Add(-48 * time.Hour)
	require.NoError(t, os.Chtimes(gov.MarkerPath(), staleTime, staleTime))

	// Inspect without active plans should detect stale marker, quarantine it, and allow stop
	secCtx := pkgctx.NewSystemSecurityContext()
	status, inspectErr := gov.Inspect(context.Background(), secCtx, nil)
	if inspectErr != nil {
		t.Fatalf("unexpected inspect error: %v", inspectErr)
	}
	if status.ShouldContinue {
		t.Error("expected shouldContinue to be false for stale marker")
	}
	if status.MarkerPresent {
		t.Error("expected marker to be removed")
	}
	if !status.StaleMarkerClean {
		t.Error("expected staleMarkerClean to be true")
	}
	assert.Contains(t, status.DecisionReason, "Stale CAP loop marker quarantined")
	if gov.IsActive() {
		t.Error("stale marker must be removed from disk")
	}
}

func TestCAPGateState_LifecycleAndOperatorEngagedYield(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_gate_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		AgentID:     "claude-lead",
		Vendor:      "claude_code",
	})
	require.NoError(t, err)

	expectedGatePath := filepath.Join(root, paths.ProjectDataDir, "state", community.CAPGateStateFileName)
	assert.Equal(t, expectedGatePath, gov.GateStatePath())

	// Initially absent
	_, present, err := gov.LoadGateState()
	require.NoError(t, err)
	assert.False(t, present)
	assert.False(t, gov.IsActive())

	// Seed an active priority plan
	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GATE-TEST-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Gate Lifecycle Plan",
		objects.FieldKeyDescription:   "Verify kernel CAP gate behavior",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	// Start gate: writes cap_gate.json and activates legacy cap_loop_active marker
	started, err := gov.StartGate(community.CAPGateStartOptions{
		Vendor:       "claude_code",
		AgentID:      "claude-lead",
		SessionID:    "sess-abc-123",
		DispatchMode: community.CAPDispatchModeHeadless,
		StartedBy:    "lance",
		Reason:       "overnight autonomous run",
	})
	require.NoError(t, err)
	assert.True(t, started.Enabled)
	assert.False(t, started.OperatorEngaged)
	assert.Equal(t, "claude_code", started.Vendor)
	assert.Equal(t, "claude-lead", started.AgentID)
	assert.Equal(t, "sess-abc-123", started.SessionID)
	assert.Equal(t, community.CAPDispatchModeHeadless, started.DispatchMode)
	assert.Equal(t, "lance", started.StartedBy)
	assert.Equal(t, "overnight autonomous run", started.Reason)
	_, tsErr := time.Parse(time.RFC3339, started.UpdatedAt)
	require.NoError(t, tsErr)
	assert.True(t, gov.IsActive(), "StartGate must synchronize cap_loop_active")

	// SetOperatorEngaged(true) preserves all metadata and forces Inspect to yield even with active plan
	engaged, err := gov.SetOperatorEngaged(true, "lance", "pair debugging")
	require.NoError(t, err)
	assert.True(t, engaged.Enabled)
	assert.True(t, engaged.OperatorEngaged)
	assert.Equal(t, "claude_code", engaged.Vendor)
	assert.Equal(t, "claude-lead", engaged.AgentID)
	assert.Equal(t, "sess-abc-123", engaged.SessionID)
	assert.Equal(t, community.CAPDispatchModeHeadless, engaged.DispatchMode)
	assert.Equal(t, "lance", engaged.StartedBy)
	assert.Equal(t, "pair debugging", engaged.Reason)

	status, err := gov.Inspect(context.Background(), secCtx, fs)
	require.NoError(t, err)
	assert.False(t, status.ShouldContinue, "Inspect must yield when operator_engaged is true")
	assert.True(t, status.OperatorEngaged)
	assert.Equal(t, "Operator engaged; CAP loop yielding to human", status.DecisionReason)
	assert.Equal(t, "PRI-GATE-TEST-001", status.ActivePlanID)

	// Disengage operator -> Inspect resumes continuation
	disengaged, err := gov.SetOperatorEngaged(false, "lance", "handing back to CAP")
	require.NoError(t, err)
	assert.False(t, disengaged.OperatorEngaged)
	assert.True(t, disengaged.Enabled)
	assert.Equal(t, "sess-abc-123", disengaged.SessionID)

	status, err = gov.Inspect(context.Background(), secCtx, fs)
	require.NoError(t, err)
	assert.True(t, status.ShouldContinue)
	assert.False(t, status.OperatorEngaged)

	// StopGate disables gate, marks operator_engaged if requested, preserves metadata, and removes marker
	stopped, err := gov.StopGate(community.CAPGateStopOptions{
		StoppedBy:       "lance",
		Reason:          "done for now",
		OperatorEngaged: true,
	})
	require.NoError(t, err)
	assert.False(t, stopped.Enabled)
	assert.True(t, stopped.OperatorEngaged)
	assert.Equal(t, "lance", stopped.StoppedBy)
	assert.Equal(t, "done for now", stopped.Reason)
	assert.Equal(t, "sess-abc-123", stopped.SessionID)
	assert.False(t, gov.IsActive(), "StopGate must remove cap_loop_active")

	// Reload from disk confirms persistence
	reloaded, present, err := gov.LoadGateState()
	require.NoError(t, err)
	require.True(t, present)
	assert.Equal(t, stopped, reloaded)
}

func TestCAPGateState_NegativeBoundaries(t *testing.T) {
	testDir := t.TempDir()
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: testDir,
	})
	require.NoError(t, err)

	// Invalid dispatch mode must fail
	_, err = gov.StartGate(community.CAPGateStartOptions{
		DispatchMode: "teleport",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported CAP dispatch mode")

	// Corrupt cap_gate.json must return parse error on LoadGateState and Inspect
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(gov.GateStatePath()), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(gov.GateStatePath(), []byte("{not-json"), paths.FilePerm644))

	_, _, err = gov.LoadGateState()
	require.Error(t, err)
	_, err = gov.Inspect(context.Background(), pkgctx.NewSystemSecurityContext(), nil)
	require.Error(t, err)
}

func TestCAPGovernor_VendorNeutralDefault(t *testing.T) {
	testDir := t.TempDir()
	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: testDir,
	})
	require.NoError(t, err)

	started, err := gov.StartGate(community.CAPGateStartOptions{})
	require.NoError(t, err)
	assert.Equal(t, community.DefaultCAPGateVendor, started.Vendor)
	assert.Equal(t, "generic", started.Vendor)
}

func TestCAPGovernor_FreshMarkerWithNoPlanOrBacklogAllowsIdle(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_governor_empty_runway",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		AgentID:     "seat-1",
	})
	require.NoError(t, err)

	// Fresh marker + enabled gate, but zero active priority plans and zero open backlog items.
	_, err = gov.StartGate(community.CAPGateStartOptions{
		StartedBy: "operator",
	})
	require.NoError(t, err)
	require.True(t, gov.IsActive())

	status, err := gov.Inspect(context.Background(), secCtx, fs)
	require.NoError(t, err)
	assert.False(t, status.ShouldContinue, "fresh marker must not override empty plan/backlog runway")
	assert.Contains(t, status.DecisionReason, "No active priority plan or open backlog items")

	// Adding an open/planned backlog item restores continuation drive while awaiting work allocation.
	bli := map[string]any{
		objects.FieldKeyID:            "BLI-GOV-OPEN-1443",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Open Backlog Item",
		objects.FieldKeyDescription:   "Verifies open backlog maintains CAP drive",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, bli))

	status, err = gov.Inspect(context.Background(), secCtx, fs)
	require.NoError(t, err)
	assert.True(t, status.ShouldContinue, "open backlog item with fresh marker should continue")
}
