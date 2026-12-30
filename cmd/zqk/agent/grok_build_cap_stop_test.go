package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGrokBuildCAPStop_VendorNormalize(t *testing.T) {
	for _, vendor := range []string{"grok_build", "grok", "grok-build", " GROK ", "Grok-Build"} {
		got := normalizeContinuationVendor(vendor)
		assert.Equal(t, vendorGrokBuild, got)
	}
}

func TestGrokBuildCAPStop_BlockJSON(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "grok_cap_stop_block",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GROK-BLOCK-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Grok Build CAP Stop Block",
		objects.FieldKeyDescription:   "Continue decisions emit Grok block JSON",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", "cap_loop_active")
	stateDir := filepath.Dir(markerPath)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), paths.FilePerm600))

	for _, vendor := range []string{"grok_build", "grok", "grok-build"} {
		t.Run(vendor, func(t *testing.T) {
			_ = fileutil.Remove(continuationBudgetPath(root))
			var outBuf bytes.Buffer
			err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendor, markerPath, "grok-build", "", strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":false}`), &outBuf)
			require.NoError(t, err)

			rawText := outBuf.String()
			assert.NotContains(t, rawText, "followup_message")
			var raw map[string]any
			require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw))
			assert.Equal(t, decisionBlock, raw["decision"])
			reason, _ := raw["reason"].(string)
			assert.NotEmpty(t, reason)
			assert.Contains(t, reason, "PRI-GROK-BLOCK-001")
			assert.Nil(t, raw["followup_message"])
		})
	}
}

func TestGrokBuildCAPStop_ContinueWhenStopHookActiveAndCAPArmed(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "grok_cap_stop_active",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GROK-ACTIVE-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Grok CAP Continuation Across Stop Hook Active",
		objects.FieldKeyDescription:   "Armed CAP continues when stop_hook_active is true",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		Vendor:      vendorGrokBuild,
		AgentID:     "grok-build",
	})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:    vendorGrokBuild,
		StartedBy: "operator",
	})
	require.NoError(t, err)

	opts := continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           vendorGrokBuild,
		MarkerPath:       gov.MarkerPath(),
		AgentID:          "grok-build",
		MaxContinuations: 5,
		RequireGate:      true,
	}

	var first bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":false}`), &first))
	var firstRaw map[string]any
	require.NoError(t, json.Unmarshal(first.Bytes(), &firstRaw))
	assert.Equal(t, decisionBlock, firstRaw["decision"])

	var second bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":true}`), &second))
	assert.NotContains(t, second.String(), "followup_message")
	var secondRaw map[string]any
	require.NoError(t, json.Unmarshal(second.Bytes(), &secondRaw))
	assert.Equal(t, decisionBlock, secondRaw["decision"], "armed grok_build CAP must continue when stop_hook_active is true")
	reason, _ := secondRaw["reason"].(string)
	assert.Contains(t, reason, "PRI-GROK-ACTIVE-001")

	budget := loadContinuationBudgetForSeat(root, "grok-build")
	assert.Equal(t, 2, budget.ConsecutiveContinuations)
	assert.Equal(t, decisionContinue, budget.LastDecision)
	assert.Equal(t, "grok-build", budget.AgentID)
	assert.Equal(t, vendorGrokBuild, budget.Vendor)
}

func TestGrokBuildCAPStop_CamelCaseStopHookActiveContinuesWhenArmed(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "grok_cap_stop_camel",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GROK-CAMEL-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Grok CamelCase Stop Hook Active",
		objects.FieldKeyDescription:   "Armed CAP continues when stopHookActive is true",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		Vendor:      vendorGrokBuild,
		AgentID:     "grok-build",
	})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:    vendorGrokBuild,
		StartedBy: "operator",
	})
	require.NoError(t, err)

	var out bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           vendorGrokBuild,
		MarkerPath:       gov.MarkerPath(),
		AgentID:          "grok-build",
		MaxContinuations: 8,
		RequireGate:      true,
	}, strings.NewReader(`{"hookEventName":"stop","stopHookActive":true}`), &out))
	var raw map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &raw))
	assert.Equal(t, decisionBlock, raw["decision"])
	assert.NotContains(t, out.String(), "followup_message")
}

func TestGrokBuildCAPStop_ClaudeCodeAllowWhenStopHookActive(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "grok_cap_stop_claude_allow",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-CLAUDE-ALLOW-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Claude Code stop_hook_active Allow",
		objects.FieldKeyDescription:   "Claude Code still allows stop when stop_hook_active is true",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		Vendor:      vendorClaudeCode,
	})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:    vendorClaudeCode,
		StartedBy: "operator",
	})
	require.NoError(t, err)

	for _, vendor := range []string{"claude_code", "claude"} {
		t.Run(vendor, func(t *testing.T) {
			var outBuf bytes.Buffer
			err := runContinuationHookWithOptions(context.Background(), secCtx, fs, continuationHookOptions{
				ProjectRoot: root,
				Vendor:      vendor,
				MarkerPath:  gov.MarkerPath(),
				RequireGate: true,
			}, strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":true}`), &outBuf)
			require.NoError(t, err)
			assert.Empty(t, strings.TrimSpace(outBuf.String()), "claude_code must allow stop when stop_hook_active is true")
			budget := loadContinuationBudget(root)
			assert.Equal(t, decisionAllow, budget.LastDecision)
			assert.Equal(t, budgetReasonStopHookActive, budget.LastReason)
		})
	}
}

func TestGrokBuildCAPStop_UnknownVendorFallsBackToGeneric(t *testing.T) {
	assert.Equal(t, "not_a_vendor", normalizeContinuationVendor("not_a_vendor"))
	var outBuf bytes.Buffer
	require.NoError(t, emitContinuationDecision(&outBuf, "not_a_vendor", decisionContinue, "keep going"))
	var hookOut continuationHookOutput
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))
	assert.Equal(t, decisionContinue, hookOut.Decision)
	assert.Equal(t, "keep going", hookOut.Reason)
}

func TestGrokBuildCAPStop_SeatBudgetIsolation(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "grok_cap_stop_seat",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GROK-SEAT-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Grok Seat Isolated CAP Budget",
		objects.FieldKeyDescription:   "Grok seats must not share continuation budgets",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", "cap_loop_active")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(markerPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), paths.FilePerm600))

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	peerOpts := continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           vendorGrokBuild,
		MarkerPath:       markerPath,
		AgentID:          "grok-peer",
		MaxContinuations: 1,
		Now:              func() time.Time { return now },
	}
	for i := 0; i < 2; i++ {
		var out bytes.Buffer
		require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, peerOpts, strings.NewReader(`{"stop_hook_active":false}`), &out))
		now = now.Add(time.Second)
	}
	peerBudget := loadContinuationBudgetForSeat(root, "grok-peer")
	assert.Equal(t, budgetReasonBudgetExhausted, peerBudget.LastReason)

	seatOpts := continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           vendorGrokBuild,
		MarkerPath:       markerPath,
		AgentID:          "grok-build",
		MaxContinuations: 5,
		Now:              func() time.Time { return now },
	}
	var seatOut bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, seatOpts, strings.NewReader(`{"stop_hook_active":false}`), &seatOut))
	var raw map[string]any
	require.NoError(t, json.Unmarshal(seatOut.Bytes(), &raw))
	assert.Equal(t, decisionBlock, raw["decision"], "grok-build must continue independently of grok-peer exhaustion")
	assert.NotContains(t, seatOut.String(), "followup_message")

	seatBudget := loadContinuationBudgetForSeat(root, "grok-build")
	assert.Equal(t, 1, seatBudget.ConsecutiveContinuations)
	assert.Equal(t, "grok-build", seatBudget.AgentID)
	assert.Equal(t, vendorGrokBuild, seatBudget.Vendor)
	assert.NotEqual(t, continuationBudgetPathForSeat(root, "grok-build"), continuationBudgetPathForSeat(root, "grok-peer"))
}

func TestGrokBuildCAPStop_BudgetAndCooldown(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "grok_cap_stop_budget",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GROK-BUDGET-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Grok CAP Budget And Cooldown",
		objects.FieldKeyDescription:   "Grok continuation stays bounded by seat budget and cooldown",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		Vendor:      vendorGrokBuild,
		AgentID:     "grok-build",
	})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:    vendorGrokBuild,
		StartedBy: "operator",
	})
	require.NoError(t, err)

	now := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	opts := continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           vendorGrokBuild,
		MarkerPath:       gov.MarkerPath(),
		AgentID:          "grok-build",
		MaxContinuations: 2,
		CooldownSeconds:  30,
		RequireGate:      true,
		Now:              func() time.Time { return now },
	}

	var first bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{"stop_hook_active":false}`), &first))
	assert.Contains(t, first.String(), `"decision": "block"`)

	now = now.Add(10 * time.Second)
	var cooled bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{"stop_hook_active":true}`), &cooled))
	assert.Empty(t, strings.TrimSpace(cooled.String()), "grok_build must honor cooldown instead of continuing")
	budget := loadContinuationBudgetForSeat(root, "grok-build")
	assert.Equal(t, budgetReasonCooldownActive, budget.LastReason)

	now = now.Add(31 * time.Second)
	var second bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{"stop_hook_active":true}`), &second))
	assert.Contains(t, second.String(), `"decision": "block"`)

	now = now.Add(31 * time.Second)
	var exhausted bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{"stop_hook_active":true}`), &exhausted))
	assert.Empty(t, strings.TrimSpace(exhausted.String()), "exhausted grok_build budget must allow stop")
	budget = loadContinuationBudgetForSeat(root, "grok-build")
	assert.Equal(t, budgetReasonBudgetExhausted, budget.LastReason)
}
