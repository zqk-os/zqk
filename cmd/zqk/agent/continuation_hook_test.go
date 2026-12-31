package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/community"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestContinuationHook_AntigravityActivePlan(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Seed active priority plan
	pri := map[string]any{
		objects.FieldKeyID:            "PRI-HOOK-TEST-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Cycle 40: Autonomous Loop Advancement",
		objects.FieldKeyDescription:   "Advance autonomous progression",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	// 2. Touch cap_loop_active marker
	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	markerPath := filepath.Join(stateDir, "cap_loop_active")
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), 0644))

	// 3. Run hook with Antigravity vendor
	inReader := strings.NewReader(`{"executionNum":1,"terminationReason":"model_stop"}`)
	var outBuf bytes.Buffer

	err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", markerPath, "", "", inReader, &outBuf)
	require.NoError(t, err)

	var hookOut continuationHookOutput
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))

	assert.Equal(t, "continue", hookOut.Decision)
	assert.Contains(t, hookOut.Reason, "PRI-HOOK-TEST-001")
	assert.Contains(t, hookOut.Reason, "Cycle 40: Autonomous Loop Advancement")
	assert.Contains(t, hookOut.Reason, "CONTINUOUS AUTONOMOUS PROGRESSION")
}

func TestContinuationHook_Inactive_AllowsStop(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// Ensure marker file does NOT exist
	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", "cap_loop_active")

	inReader := strings.NewReader(`{"executionNum":1,"terminationReason":"model_stop"}`)
	var outBuf bytes.Buffer

	err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", markerPath, "", "", inReader, &outBuf)
	require.NoError(t, err)

	var hookOut continuationHookOutput
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))

	assert.Equal(t, "allow", hookOut.Decision)
}

func TestContinuationHook_BoundaryValidationAndErrorRecovery(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	markerPath := filepath.Join(stateDir, "cap_loop_active")
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), 0644))

	// Subtest 1: Empty stdin
	{
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", markerPath, "", "", strings.NewReader(""), &outBuf)
		require.NoError(t, err)
		var hookOut continuationHookOutput
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))
		assert.Equal(t, "continue", hookOut.Decision)
	}

	// Subtest 2: Malformed JSON stdin
	_ = os.Remove(continuationBudgetPath(root))
	{
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", markerPath, "", "", strings.NewReader("{invalid-json"), &outBuf)
		require.NoError(t, err)
		var hookOut continuationHookOutput
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))
		assert.Equal(t, "continue", hookOut.Decision)
	}

	// Subtest 3: Nil storage provider falls back safely without panic
	_ = os.Remove(continuationBudgetPath(root))
	{
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, nil, root, "antigravity", markerPath, "", "", strings.NewReader("{}"), &outBuf)
		require.NoError(t, err)
		var hookOut continuationHookOutput
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))
		assert.Equal(t, "continue", hookOut.Decision)
	}

	// Subtest 4: Generic vendor format
	_ = os.Remove(continuationBudgetPath(root))
	{
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "generic", markerPath, "", "", strings.NewReader("{}"), &outBuf)
		require.NoError(t, err)
		var hookOut continuationHookOutput
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))
		assert.Equal(t, "continue", hookOut.Decision)
	}

	// Subtest 5: Claude vendor format (decision is "block")
	_ = os.Remove(continuationBudgetPath(root))
	{
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "claude", markerPath, "", "", strings.NewReader("{}"), &outBuf)
		require.NoError(t, err)
		var rawMap map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &rawMap))
		assert.Equal(t, "block", rawMap["decision"])
		assert.NotEmpty(t, rawMap["reason"])
	}

	// Subtest 6: Cursor stop-hook contract is followup_message (not decision/message).
	{
		_ = fileutil.Remove(continuationBudgetPath(root))
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "cursor", markerPath, "", "", strings.NewReader("{}"), &outBuf)
		require.NoError(t, err)
		var rawMap map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &rawMap))
		assert.NotEmpty(t, rawMap["followup_message"])
		assert.Equal(t, rawMap["followup_message"], rawMap["additional_context"])
		assert.Nil(t, rawMap["decision"])
	}

	// Subtest 7: Windsurf / Cascade vendor format (decision is "continue" with explanation & reason)
	{
		_ = fileutil.Remove(continuationBudgetPath(root))
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "windsurf", markerPath, "", "", strings.NewReader("{}"), &outBuf)
		require.NoError(t, err)
		var rawMap map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &rawMap))
		assert.Equal(t, "continue", rawMap["decision"])
		assert.NotEmpty(t, rawMap["reason"])
		assert.Equal(t, rawMap["reason"], rawMap["explanation"])
	}

	// Subtest 8: Cline / Roo vendor format (decision is "continue" with reason)
	{
		_ = fileutil.Remove(continuationBudgetPath(root))
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "cline", markerPath, "", "", strings.NewReader("{}"), &outBuf)
		require.NoError(t, err)
		var rawMap map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &rawMap))
		assert.Equal(t, "continue", rawMap["decision"])
		assert.NotEmpty(t, rawMap["reason"])
	}
}

func TestContinuationHook_SteeringFeedIntegration(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Seed active priority plan
	pri := map[string]any{
		objects.FieldKeyID:            "PRI-HOOK-TEST-002",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Cycle 41: Distributed Mesh Telemetry",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	// 2. Touch cap_loop_active marker
	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	markerPath := filepath.Join(stateDir, "cap_loop_active")
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), 0644))

	// 3. Append steering message addressed to coordinator-1
	steerRes, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot:      root,
		Message:          "Focus on boundary verification and race safety",
		AgentID:          "human-tpm",
		ToAgentID:        "coordinator-1",
		EventType:        agentfeed.FeedEventTypeSteering,
		SkipEnabledCheck: true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, steerRes.EventID)

	// 4. Run hook with explicit agent ID
	var outBuf bytes.Buffer
	err = runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", markerPath, "coordinator-1", "", strings.NewReader("{}"), &outBuf)
	require.NoError(t, err)

	var hookOut continuationHookOutput
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))

	assert.Equal(t, "continue", hookOut.Decision)
	assert.Contains(t, hookOut.Reason, "Pending steering inbox (1 unacked message(s))")
	assert.Contains(t, hookOut.Reason, "Focus on boundary verification and race safety")
	assert.Contains(t, hookOut.Reason, "human-tpm")
}

func TestContinuationHook_SafeDrainInput(t *testing.T) {
	data, err := safeDrainInput(nil)
	assert.NoError(t, err)
	assert.Nil(t, data)

	data, err = safeDrainInput(strings.NewReader("test-payload"))
	assert.NoError(t, err)
	assert.Equal(t, "test-payload", string(data))
}

func TestContinuationHook_BroadcastSteeringInboxFallback(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Touch cap_loop_active marker
	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	markerPath := filepath.Join(stateDir, "cap_loop_active")
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), 0644))

	// 2. Append broadcast steering message (no ToAgentID)
	steerRes, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot:      root,
		Message:          "General broadcast steering for active cycle",
		AgentID:          "human-tpm",
		EventType:        agentfeed.FeedEventTypeSteering,
		SkipEnabledCheck: true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, steerRes.EventID)

	// 3. Run hook with empty agent ID (trigger fallback to coordinator)
	var outBuf bytes.Buffer
	err = runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "antigravity", markerPath, "", "", strings.NewReader("{}"), &outBuf)
	require.NoError(t, err)

	var hookOut continuationHookOutput
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))

	assert.Equal(t, "continue", hookOut.Decision)
	assert.Contains(t, hookOut.Reason, "Pending steering inbox (1 unacked message(s))")
	assert.Contains(t, hookOut.Reason, "General broadcast steering for active cycle")
}

func TestContinuationHook_ClaudeCodeCanonicalAndAlias(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-CLAUDE-HOOK-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Claude Code Stop Hook Parity",
		objects.FieldKeyDescription:   "Verify Claude Code Stop hook canonical and alias vendors",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", "cap_loop_active")
	stdinPayload := `{"hook_event_name":"Stop","stop_hook_active":false}`

	for _, vendor := range []string{"claude_code", "claude"} {
		t.Run(vendor, func(t *testing.T) {
			_ = fileutil.Remove(continuationBudgetPath(root))
			var outBuf bytes.Buffer
			err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendor, markerPath, "", "", strings.NewReader(stdinPayload), &outBuf)
			require.NoError(t, err)

			var raw map[string]any
			require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw))
			assert.Equal(t, "block", raw["decision"], "vendor %s must emit block, not continue", vendor)
			reason, _ := raw["reason"].(string)
			assert.Contains(t, reason, "PRI-CLAUDE-HOOK-001")
			assert.NotContains(t, reason, "POL-AGENT-TPM-PROCESS-ADMIN-001")
		})
	}
}

func TestContinuationHook_VendorAgnosticAcceptance(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-HOOK-VENDOR-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Vendor Agnostic Continuation",
		objects.FieldKeyDescription:   "Accept host vendors without a closed allowlist",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	markerPath := filepath.Join(stateDir, "cap_loop_active")
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), 0644))

	stdinPayload := `{"hook_event_name":"Stop","stop_hook_active":false}`
	for _, vendor := range []string{"grok_build", "grok", "grok-build"} {
		t.Run("grok_"+vendor, func(t *testing.T) {
			_ = fileutil.Remove(continuationBudgetPath(root))
			var outBuf bytes.Buffer
			err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendor, markerPath, "", "", strings.NewReader(stdinPayload), &outBuf)
			require.NoError(t, err)

			var raw map[string]any
			require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw))
			assert.Equal(t, "block", raw["decision"], "vendor %s must emit the Stop block contract", vendor)
			reason, _ := raw["reason"].(string)
			assert.Contains(t, reason, "PRI-HOOK-VENDOR-001")
		})
	}

	for _, vendor := range []string{"bogus", "unknown_ide", "zed", ""} {
		t.Run("open_"+vendor, func(t *testing.T) {
			_ = fileutil.Remove(continuationBudgetPath(root))
			var outBuf bytes.Buffer
			err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendor, markerPath, "", "", strings.NewReader(stdinPayload), &outBuf)
			require.NoError(t, err)

			var hookOut continuationHookOutput
			require.NoError(t, json.Unmarshal(outBuf.Bytes(), &hookOut))
			assert.Equal(t, "continue", hookOut.Decision)
			assert.Contains(t, hookOut.Reason, "PRI-HOOK-VENDOR-001")

			var emitBuf bytes.Buffer
			require.NoError(t, emitContinuationDecision(&emitBuf, vendor, "continue", "reason"))
			assert.NotEmpty(t, emitBuf.String())
		})
	}
}

func TestContinuationHook_StopHookActiveAllowsStop(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-CLAUDE-STOP-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Prevent Unbounded Token Loops",
		objects.FieldKeyDescription:   "Honor stop_hook_active to prevent unbounded loops",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	markerPath := filepath.Join(stateDir, "cap_loop_active")
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), 0644))

	stdinPayload := `{"hook_event_name":"Stop","stop_hook_active":true}`
	for _, vendor := range []string{"claude_code", "claude"} {
		t.Run(vendor, func(t *testing.T) {
			var outBuf bytes.Buffer
			err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendor, markerPath, "", "", strings.NewReader(stdinPayload), &outBuf)
			require.NoError(t, err)
			assert.Empty(t, strings.TrimSpace(outBuf.String()), "stop_hook_active=true must allow stop without emitting block")

			budget := loadContinuationBudget(root)
			assert.Equal(t, "allow", budget.LastDecision)
			assert.Equal(t, budgetReasonStopHookActive, budget.LastReason)
			assert.Equal(t, 0, budget.ConsecutiveContinuations)
		})
	}
}

func TestContinuationHook_BudgetExhaustionAndEnvOverride(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-BUDGET-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Budgeted Continuation",
		objects.FieldKeyDescription:   "Enforce continuation budget limits",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", "cap_loop_active")
	t.Setenv(envMaxContinuations, "3")

	for i := 1; i <= 3; i++ {
		var outBuf bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "claude_code", markerPath, "", "", strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":false}`), &outBuf)
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw))
		assert.Equal(t, "block", raw["decision"], "iteration %d should block", i)

		budget := loadContinuationBudget(root)
		assert.Equal(t, i, budget.ConsecutiveContinuations)
		assert.Equal(t, 3, budget.MaxContinuations)
		assert.Equal(t, "continue", budget.LastDecision)
	}

	// 4th consecutive call hits budget limit -> allows stop and records budget_exhausted
	var outBuf bytes.Buffer
	err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "claude_code", markerPath, "", "", strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":false}`), &outBuf)
	require.NoError(t, err)
	assert.Empty(t, strings.TrimSpace(outBuf.String()), "exhausted budget must allow stop")

	budgetBytes, err := fileutil.ReadFile(continuationBudgetPath(root))
	require.NoError(t, err)
	var persisted continuationBudgetState
	require.NoError(t, json.Unmarshal(budgetBytes, &persisted))
	assert.Equal(t, "allow", persisted.LastDecision)
	assert.Equal(t, budgetReasonBudgetExhausted, persisted.LastReason)
	assert.Equal(t, 0, persisted.ConsecutiveContinuations)
	assert.NotEmpty(t, persisted.LastTimestamp)
}

func TestContinuationHook_CooldownAllowsStop(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	markerPath := filepath.Join(stateDir, "cap_loop_active")
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), 0644))

	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	opts := continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           "claude_code",
		MarkerPath:       markerPath,
		MaxContinuations: 5,
		CooldownSeconds:  30,
		Now:              func() time.Time { return now },
	}

	// First call continues
	var out1 bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{"stop_hook_active":false}`), &out1))
	assert.Contains(t, out1.String(), `"decision": "block"`)

	// Second call 10s later is within 30s cooldown -> allows stop
	now = now.Add(10 * time.Second)
	var out2 bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{"stop_hook_active":false}`), &out2))
	assert.Empty(t, strings.TrimSpace(out2.String()))
	budget := loadContinuationBudget(root)
	assert.Equal(t, budgetReasonCooldownActive, budget.LastReason)
}

func TestContinuationHook_EditionHonestReason(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-EDITION-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Community Delivery Cycle",
		objects.FieldKeyDescription:   "Ensure edition-honest continuation guidance",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", "cap_loop_active")
	var outBuf bytes.Buffer
	err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, "claude_code", markerPath, "", "", strings.NewReader(`{"stop_hook_active":false}`), &outBuf)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw))
	reason, _ := raw["reason"].(string)
	assert.NotEmpty(t, reason)
	assert.NotContains(t, reason, "POL-AGENT-TPM-PROCESS-ADMIN-001")
	assert.NotContains(t, reason, "swarm-init")
	assert.NotContains(t, reason, "advance fill_item")
	assert.NotContains(t, reason, "absorb peer lands")

	exe := brand.ExecutableName()
	assert.Contains(t, reason, exe+" workflow whats-next")
	assert.Contains(t, reason, exe+" object list backlog_item")
	assert.Contains(t, reason, exe+" system check")
}

func TestContinuationHook_RequireGateAndOperatorEngagedYield(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_gate_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed an active priority plan so continuation would normally block stop
	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GATE-HOOK-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Gated Stop Hook Plan",
		objects.FieldKeyDescription:   "Verify --require-gate and operator_engaged",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		Vendor:      vendorClaudeCode,
	})
	require.NoError(t, err)

	baseOpts := continuationHookOptions{
		ProjectRoot: root,
		Vendor:      vendorClaudeCode,
		MarkerPath:  gov.MarkerPath(),
		RequireGate: true,
	}

	// 1. Flag exists on Cobra command and defaults to false
	cmd := newContinuationHookCmd()
	flag := cmd.Flags().Lookup("require-gate")
	require.NotNil(t, flag, "--require-gate flag must be registered on agent hook continuation")
	assert.Equal(t, "false", flag.DefValue)

	// 2. RequireGate=true with no cap_gate.json -> inert (allow / empty stdout) even with active plan
	{
		var out bytes.Buffer
		require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, baseOpts, strings.NewReader(`{"stop_hook_active":false}`), &out))
		assert.Empty(t, strings.TrimSpace(out.String()), "gated hook must be inert when cap_gate.json is absent")
		budget := loadContinuationBudget(root)
		assert.Equal(t, decisionAllow, budget.LastDecision)
		assert.Equal(t, budgetReasonGateDisabled, budget.LastReason)
	}

	// 3. Start gate -> RequireGate=true blocks stop for Claude Code
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:    vendorClaudeCode,
		StartedBy: "operator",
	})
	require.NoError(t, err)
	{
		var out bytes.Buffer
		require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, baseOpts, strings.NewReader(`{"stop_hook_active":false}`), &out))
		var raw map[string]any
		require.NoError(t, json.Unmarshal(out.Bytes(), &raw))
		assert.Equal(t, decisionBlock, raw["decision"])
		assert.Contains(t, raw["reason"], "PRI-GATE-HOOK-001")
	}

	// 4. OperatorEngaged=true -> ALWAYS allows stop even when gate is enabled, marker exists, active plan exists, AND RequireGate=false
	_, err = gov.SetOperatorEngaged(true, "lance", "pair reviewing")
	require.NoError(t, err)
	{
		noGateOpts := baseOpts
		noGateOpts.RequireGate = false
		var out bytes.Buffer
		require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, noGateOpts, strings.NewReader(`{"stop_hook_active":false}`), &out))
		assert.Empty(t, strings.TrimSpace(out.String()), "operator_engaged must always yield")
		budget := loadContinuationBudget(root)
		assert.Equal(t, decisionAllow, budget.LastDecision)
		assert.Equal(t, budgetReasonOperatorEngaged, budget.LastReason)
	}

	// 5. Stop gate (enabled=false, operator_engaged=false) -> RequireGate=true returns to inert (cap_gate_disabled)
	_, err = gov.StopGate(community.CAPGateStopOptions{
		StoppedBy:       "lance",
		OperatorEngaged: false,
	})
	require.NoError(t, err)
	{
		var out bytes.Buffer
		require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, baseOpts, strings.NewReader(`{"stop_hook_active":false}`), &out))
		assert.Empty(t, strings.TrimSpace(out.String()), "gated hook must be inert when cap_gate.json enabled=false")
		budget := loadContinuationBudget(root)
		assert.Equal(t, decisionAllow, budget.LastDecision)
		assert.Equal(t, budgetReasonGateDisabled, budget.LastReason)
	}
}

func TestContinuationHook_RequireGateAllowsStopWhenNoActivePlanOrBacklog(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_gate_empty_runway",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{
		ProjectRoot: root,
		Vendor:      vendorClaudeCode,
	})
	require.NoError(t, err)

	// Enable cap_gate.json AND create a fresh cap_loop_active marker with NO active priority plan and NO open backlog.
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:    vendorClaudeCode,
		StartedBy: "operator",
	})
	require.NoError(t, err)
	require.True(t, gov.IsActive(), "StartGate creates a fresh cap_loop_active marker")

	// 1. Claude Code vendor: empty stdout (allow) even though gate is enabled and marker is fresh.
	{
		var out bytes.Buffer
		err := runContinuationHookWithOptions(context.Background(), secCtx, fs, continuationHookOptions{
			ProjectRoot: root,
			Vendor:      vendorClaudeCode,
			MarkerPath:  gov.MarkerPath(),
			RequireGate: true,
		}, strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":false}`), &out)
		require.NoError(t, err)
		assert.Empty(t, strings.TrimSpace(out.String()), "gated Stop hook must allow stop when no active plan and no open backlog exist")
		budget := loadContinuationBudget(root)
		assert.Equal(t, decisionAllow, budget.LastDecision)
	}

	// 2. Generic/Antigravity vendor: explicit decision="allow".
	{
		var out bytes.Buffer
		err := runContinuationHookWithOptions(context.Background(), secCtx, fs, continuationHookOptions{
			ProjectRoot: root,
			Vendor:      vendorGeneric,
			MarkerPath:  gov.MarkerPath(),
			RequireGate: true,
		}, strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":false}`), &out)
		require.NoError(t, err)
		var hookOut continuationHookOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &hookOut))
		assert.Equal(t, decisionAllow, hookOut.Decision)
	}

	// 3. Seed an active in_progress priority plan -> gated Stop hook MUST return block!
	pri := map[string]any{
		objects.FieldKeyID:            "PRI-GATE-ACTIVE-1443",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Active Plan Under Gated CAP",
		objects.FieldKeyDescription:   "Verify gated Stop hook still blocks when work exists",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	{
		var out bytes.Buffer
		err := runContinuationHookWithOptions(context.Background(), secCtx, fs, continuationHookOptions{
			ProjectRoot: root,
			Vendor:      vendorClaudeCode,
			MarkerPath:  gov.MarkerPath(),
			RequireGate: true,
		}, strings.NewReader(`{"hook_event_name":"Stop","stop_hook_active":false}`), &out)
		require.NoError(t, err)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(out.Bytes(), &raw))
		assert.Equal(t, decisionBlock, raw["decision"])
		assert.Contains(t, raw["reason"], "PRI-GATE-ACTIVE-1443")
	}
}

func TestContinuationHook_SubagentStopGuard(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_subagent_guard",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed active priority plan + cap_loop_active marker so top-level turns would continue.
	pri := map[string]any{
		objects.FieldKeyID:            "PRI-SUBAGENT-GUARD-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Subagent Continuation Guard",
		objects.FieldKeyDescription:   "Prevent finished subagents from entering parent CAP loop",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	markerPath := filepath.Join(stateDir, "cap_loop_active")
	require.NoError(t, fileutil.WriteFile(markerPath, []byte("active"), 0644))

	budgetPath := continuationBudgetPath(root)
	subagentPayload := `{"hook_event_name":"stop","session_id":"sub-123","parent_agent_id":"parent-tpm-456"}`

	t.Run("cursor_subagent_stop_emits_empty_object_without_creating_budget", func(t *testing.T) {
		_ = fileutil.Remove(budgetPath)

		var out bytes.Buffer
		err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendorCursor, markerPath, "", "", strings.NewReader(subagentPayload), &out)
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(out.Bytes(), &raw))
		assert.Empty(t, raw, "cursor subagent stop must emit empty JSON object {} with no followup_message")
		assert.Nil(t, raw["followup_message"])
		assert.Nil(t, raw["additional_context"])

		_, statErr := fileutil.Stat(budgetPath)
		assert.Error(t, statErr, "subagent stop must not create continuation_budget.json")
	})

	t.Run("cursor_subagent_stop_preserves_existing_parent_budget", func(t *testing.T) {
		seed := continuationBudgetState{
			ConsecutiveContinuations: 2,
			LastTimestamp:            "2026-12-13T12:00:00Z",
			LastDecision:             decisionContinue,
			LastReason:               budgetReasonContinued,
			MaxContinuations:         5,
		}
		saveContinuationBudget(root, seed)
		beforeBytes, err := fileutil.ReadFile(budgetPath)
		require.NoError(t, err)

		var out bytes.Buffer
		err = runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendorCursor, markerPath, "", "", strings.NewReader(subagentPayload), &out)
		require.NoError(t, err)

		var raw map[string]any
		require.NoError(t, json.Unmarshal(out.Bytes(), &raw))
		assert.Empty(t, raw)

		afterBytes, err := fileutil.ReadFile(budgetPath)
		require.NoError(t, err)
		assert.Equal(t, string(beforeBytes), string(afterBytes), "subagent stop must not mutate existing continuation_budget.json")
	})

	t.Run("generic_subagent_stop_emits_allow_with_reason_and_preserves_budget", func(t *testing.T) {
		seed := continuationBudgetState{
			ConsecutiveContinuations: 1,
			LastTimestamp:            "2026-12-13T12:05:00Z",
			LastDecision:             decisionContinue,
			LastReason:               budgetReasonContinued,
			MaxContinuations:         5,
		}
		saveContinuationBudget(root, seed)
		beforeBytes, err := fileutil.ReadFile(budgetPath)
		require.NoError(t, err)

		var out bytes.Buffer
		err = runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendorGeneric, markerPath, "", "", strings.NewReader(subagentPayload), &out)
		require.NoError(t, err)

		var hookOut continuationHookOutput
		require.NoError(t, json.Unmarshal(out.Bytes(), &hookOut))
		assert.Equal(t, decisionAllow, hookOut.Decision)
		assert.Equal(t, budgetReasonSubagentStop, hookOut.Reason)

		afterBytes, err := fileutil.ReadFile(budgetPath)
		require.NoError(t, err)
		assert.Equal(t, string(beforeBytes), string(afterBytes), "generic subagent stop must leave continuation_budget.json untouched")
	})

	t.Run("claude_code_subagent_stop_allows_and_preserves_budget", func(t *testing.T) {
		seed := continuationBudgetState{
			ConsecutiveContinuations: 3,
			LastTimestamp:            "2026-12-13T12:10:00Z",
			LastDecision:             decisionContinue,
			LastReason:               budgetReasonContinued,
			MaxContinuations:         5,
		}
		saveContinuationBudget(root, seed)
		beforeBytes, err := fileutil.ReadFile(budgetPath)
		require.NoError(t, err)

		var out bytes.Buffer
		err = runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendorClaudeCode, markerPath, "", "", strings.NewReader(subagentPayload), &out)
		require.NoError(t, err)
		assert.Empty(t, strings.TrimSpace(out.String()), "claude_code subagent stop must allow stop with empty stdout")

		afterBytes, err := fileutil.ReadFile(budgetPath)
		require.NoError(t, err)
		assert.Equal(t, string(beforeBytes), string(afterBytes), "claude_code subagent stop must leave continuation_budget.json untouched")
	})

	t.Run("top_level_session_empty_parent_agent_id_continues_normally", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			payload string
		}{
			{name: "omitted", payload: `{"hook_event_name":"stop","session_id":"top-1"}`},
			{name: "empty_string", payload: `{"hook_event_name":"stop","session_id":"top-2","parent_agent_id":""}`},
			{name: "whitespace_only", payload: `{"hook_event_name":"stop","session_id":"top-3","parent_agent_id":"   "}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_ = fileutil.Remove(budgetPath)

				var out bytes.Buffer
				err := runContinuationHookWithDeps(context.Background(), secCtx, fs, root, vendorCursor, markerPath, "", "", strings.NewReader(tc.payload), &out)
				require.NoError(t, err)

				var raw map[string]any
				require.NoError(t, json.Unmarshal(out.Bytes(), &raw))
				assert.NotEmpty(t, raw["followup_message"], "top-level cursor session must continue normally")
				assert.Contains(t, raw["followup_message"], "PRI-SUBAGENT-GUARD-001")

				budget := loadContinuationBudget(root)
				assert.Equal(t, 1, budget.ConsecutiveContinuations)
				assert.Equal(t, decisionContinue, budget.LastDecision)
			})
		}
	})
}

func TestContinuationHook_PerSeatBudgetIsolation(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-SEAT-ISO-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Seat Isolated CAP Loop",
		objects.FieldKeyDescription:   "Verify peer seats cannot clobber cursor-tpm budget or cooldown",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	markerPath := filepath.Join(root, paths.ProjectDataDir, "state", "cap_loop_active")
	now := time.Date(2026, 12, 16, 21, 0, 0, 0, time.UTC)

	// Exhaust peer seat (claude-peer) with max_continuations=2.
	peerOpts := continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           vendorClaudeCode,
		MarkerPath:       markerPath,
		AgentID:          "claude-peer",
		MaxContinuations: 2,
		CooldownSeconds:  0,
		Now:              func() time.Time { return now },
	}
	for i := 0; i < 3; i++ {
		var out bytes.Buffer
		require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, peerOpts, strings.NewReader(`{}`), &out))
		now = now.Add(time.Second)
	}
	peerBudget := loadContinuationBudgetForSeat(root, "claude-peer")
	assert.Equal(t, budgetReasonBudgetExhausted, peerBudget.LastReason)
	assert.Equal(t, "claude-peer", peerBudget.AgentID)

	// Immediately run cursor-tpm 1s later with cooldown=5 and max_continuations=500:
	// peer exhaustion and peer timestamp must NOT stop or clobber cursor-tpm.
	cursorOpts := continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           vendorCursor,
		MarkerPath:       markerPath,
		AgentID:          "cursor-tpm",
		MaxContinuations: 500,
		CooldownSeconds:  5,
		Now:              func() time.Time { return now },
	}
	var cursorOut bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, cursorOpts, strings.NewReader(`{}`), &cursorOut))

	var raw map[string]any
	require.NoError(t, json.Unmarshal(cursorOut.Bytes(), &raw))
	assert.NotEmpty(t, raw["followup_message"], "cursor-tpm must continue independently of peer seat exhaustion")

	cursorBudget := loadContinuationBudgetForSeat(root, "cursor-tpm")
	assert.Equal(t, 1, cursorBudget.ConsecutiveContinuations)
	assert.Equal(t, 500, cursorBudget.MaxContinuations)
	assert.Equal(t, "cursor-tpm", cursorBudget.AgentID)
	assert.Equal(t, vendorCursor, cursorBudget.Vendor)
	assert.NotEqual(t, continuationBudgetPathForSeat(root, "cursor-tpm"), continuationBudgetPathForSeat(root, "claude-peer"))
}

func TestContinuationHook_CursorArmedCooldownSleepsInsteadOfStopping(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	pri := map[string]any{
		objects.FieldKeyID:            "PRI-CURSOR-CD-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Cursor Armed Cooldown Continuity",
		objects.FieldKeyDescription:   "Cooldown must sleep rather than emitting {} and halting Cursor CAP loop",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(context.Background(), secCtx, pri))

	gov, err := community.NewCAPGovernor(community.CAPGovernorOptions{ProjectRoot: root})
	require.NoError(t, err)
	_, err = gov.StartGate(community.CAPGateStartOptions{
		Vendor:  vendorCursor,
		AgentID: "cursor-tpm",
	})
	require.NoError(t, err)

	now := time.Date(2026, 12, 16, 21, 17, 0, 0, time.UTC)
	var slept []time.Duration
	opts := continuationHookOptions{
		ProjectRoot:      root,
		Vendor:           vendorCursor,
		AgentID:          "cursor-tpm",
		MaxContinuations: 500,
		CooldownSeconds:  5,
		RequireGate:      true,
		Now:              func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error {
			slept = append(slept, d)
			now = now.Add(d)
			return nil
		},
	}

	// Turn 1 continues immediately without sleeping.
	var out1 bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{}`), &out1))
	assert.Empty(t, slept)

	// Turn 2 finishes 2s later (e.g., short system_notification turn): must sleep 3s and STILL emit followup_message.
	now = now.Add(2 * time.Second)
	var out2 bytes.Buffer
	require.NoError(t, runContinuationHookWithOptions(context.Background(), secCtx, fs, opts, strings.NewReader(`{}`), &out2))
	require.Len(t, slept, 1)
	assert.Equal(t, 3*time.Second, slept[0])

	var raw map[string]any
	require.NoError(t, json.Unmarshal(out2.Bytes(), &raw))
	assert.NotEmpty(t, raw["followup_message"], "armed cursor stop hook must sleep cooldown instead of emitting {}")

	budget := loadContinuationBudgetForSeat(root, "cursor-tpm")
	assert.Equal(t, 2, budget.ConsecutiveContinuations)
	assert.Equal(t, decisionContinue, budget.LastDecision)

	// Context cancellation during cooldown sleep propagates cleanly.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, sleepWithContext(cancelCtx, 5*time.Second), context.Canceled)

	// Cancelling while inside the cooldown sleep propagates out of runContinuationHookWithOptions.
	liveCtx, liveCancel := context.WithCancel(context.Background())
	opts.Sleep = func(sCtx context.Context, d time.Duration) error {
		liveCancel()
		return sleepWithContext(sCtx, d)
	}
	now = now.Add(1 * time.Second)
	var out3 bytes.Buffer
	err = runContinuationHookWithOptions(liveCtx, secCtx, fs, opts, strings.NewReader(`{}`), &out3)
	assert.ErrorIs(t, err, context.Canceled)
}
