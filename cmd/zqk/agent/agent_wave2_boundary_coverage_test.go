package agent

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBoundaryW2_UsageSummaryTableAndFormattingHelpers(t *testing.T) {
	// Empty summary renders onboarding hint.
	emptyRendered := renderUsageSummaryTable(swarm.UsageSummary{})
	assert.Contains(t, emptyRendered, "No LLM usage records found")

	// Fully populated summary covers every section & sub-table.
	full := swarm.UsageSummary{
		TotalRuns:           3,
		SuccessRuns:         2,
		ErrorRuns:           1,
		TotalTokens:         1500,
		PromptTokens:        1000,
		CompletionTokens:    500,
		CacheCreationTokens: 120,
		CacheReadTokens:     340,
		TotalCostUSD:        0.042,
		UnpricedRuns:        1,
		UnpricedTokens:      200,
		MalformedLines:      2,
		ModelRouting:        &swarm.ModelRoutingSummary{TotalRuns: 3, ResolvedRoutingCount: 2, RoutingHitRatePct: 66.7, P50LatencyMS: 12.5, P95LatencyMS: 45.0, LatencySamples: 2},
		Budget:              &swarm.BudgetEvaluation{Status: "warn", Message: "approaching cap"},
		TokenBudget:         &swarm.TokenBudgetEvaluation{Status: "ok", Message: "under cap"},
		ProjectToDate:       &swarm.ProjectToDateRollup{FirstDay: "2026-12-01", LastDay: "2026-12-20", Days: 20, Runs: 3, TotalTokens: 1500},
		BurnRate:            &swarm.BurnRateProjection{WindowHours: 24, DailyCostUSD: 0.05, DailyTokens: 1500, WeeklyCostUSD: 0.35, MonthlyCostUSD: 1.50},
		ByPlan:              []swarm.PlanUsageRollup{{PlanID: "PLAN-1", Calls: 2, TotalTokens: 1000, CostUSD: 0.03, SharePct: 71.4}},
		ByDay:               []swarm.PeriodUsageRollup{{Period: "2026-12-20", Runs: 3, TotalTokens: 1500, CostUSD: 0.042}},
		ByMonth:             []swarm.PeriodUsageRollup{{Period: "2026-12", Runs: 3, TotalTokens: 1500, CostUSD: 0.042}},
		ByScope:             []swarm.DimensionUsageRollup{{Key: "subagent", Runs: 2, TotalTokens: 1000, CostUSD: 0.03}},
		ByPersona:           []swarm.DimensionUsageRollup{{Key: "PER-DEFAULT-OPERATOR", Runs: 3, TotalTokens: 1500, CostUSD: 0.042}},
		ByModelTier:         []swarm.ModelTierUsageRollup{{ModelTier: "standard", Runs: 2, ResolvedRoutingCount: 2, RoutingHitRatePct: 100, P50LatencyMS: 10, P95LatencyMS: 20, LatencySamples: 2, TotalTokens: 1000, CostUSD: 0.03, SharePct: 71.4}},
		ByProviderModel:     []swarm.ProviderModelUsage{{Provider: "openai", Model: "gpt-4o", TotalRuns: 3, SuccessRuns: 2, ErrorRuns: 1, TotalTokens: 1500, TotalCostUSD: 0.042}},
		Recent: []swarm.UsageRecord{
			{Timestamp: "2026-12-20T12:00:00Z", TaskID: "ATK-1", Provider: "openai", Model: "gpt-4o", PromptTokens: 300, CompletionTokens: 100, CostUSD: 0.01, Status: "error", Error: strings.Repeat("err ", 20)},
		},
	}
	rendered := renderUsageSummaryTable(full)
	for _, want := range []string{"Cache Tokens:", "Unpriced Usage:", "Model Routing:", "Budget Status:", "Token Budget:", "Skipped Lines:", "Burn Rate Projection", "By Plan:", "By Day:", "By Month:", "By Scope:", "By Persona", "By Model Tier:", "By Provider / Model:", "Recent Executions:"} {
		assert.Contains(t, rendered, want)
	}

	// Zero-window burn rate + formatting helpers.
	full.BurnRate = &swarm.BurnRateProjection{WindowHours: 0}
	assert.Contains(t, renderUsageSummaryTable(full), "insufficient window")
	assert.Equal(t, "-", usageCellOrDash("  "))
	assert.Equal(t, "-", formatLatencyMSValue(10, 0))
	assert.Equal(t, "-", formatLatencyMSCell(10, 0))
	assert.Equal(t, "12.50ms", formatLatencyMSCell(12.5, 1))
	assert.Equal(t, "-", truncateUsagePreview(" ", 10))
	assert.Equal(t, "abc", truncateUsagePreview("abc", 0))
	assert.Equal(t, "ab", truncateUsagePreview("abcdef", 2))
	assert.Equal(t, "abc...", truncateUsagePreview("abcdefghij", 6))

	// parseOptionalPositiveEnvInt64 branches.
	t.Setenv(usageEnvMaxTokens, "")
	v, err := parseOptionalPositiveEnvInt64(usageEnvMaxTokens)
	require.NoError(t, err)
	assert.Equal(t, int64(0), v)
	t.Setenv(usageEnvMaxTokens, "500")
	v, err = parseOptionalPositiveEnvInt64(usageEnvMaxTokens)
	require.NoError(t, err)
	assert.Equal(t, int64(500), v)
	t.Setenv(usageEnvMaxTokens, "-5")
	_, err = parseOptionalPositiveEnvInt64(usageEnvMaxTokens)
	require.Error(t, err)
}

func TestBoundaryW2_UsageCommandCSVAndValidationErrors(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// Usage & usage report commands across table, json, --by-plan, and CSV export (stdout & file).
	out, err := executeAgentCommand(t, root, provider, "usage", "--by-plan", "--since", "24h", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, out, "total_runs")

	outRep, err := executeAgentCommand(t, root, provider, "usage", "report", "--format", "table")
	require.NoError(t, err)
	assert.Contains(t, outRep, "LLM Usage Analytics")

	outCSVStdout, err := executeAgentCommand(t, root, provider, "usage", "--export-csv", "-")
	require.NoError(t, err)
	assert.NotEmpty(t, outCSVStdout)

	csvFile := filepath.Join(t.TempDir(), "usage.csv")
	outCSVFile, err := executeAgentCommand(t, root, provider, "usage", "--export-csv", csvFile)
	require.NoError(t, err)
	assert.Contains(t, outCSVFile, "Exported")
	assert.True(t, fileutil.Exists(csvFile))

	outCSVJSON, err := executeAgentCommand(t, root, provider, "usage", "--export-csv", csvFile, "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, outCSVJSON, "total_runs")

	// Negative flag validation.
	for _, badArgs := range [][]string{
		{"usage", "--limit", "-1"},
		{"usage", "--since", "not-a-dur"},
		{"usage", "--max-cost-usd", "-1"},
		{"usage", "--max-tokens", "-1"},
	} {
		_, bErr := executeAgentCommand(t, root, provider, badArgs...)
		require.Error(t, bErr)
	}
}

func TestBoundaryW2_OrchestrateRunHelpersUpstreamAndTDD(t *testing.T) {
	root, provider, sec := newBoundaryAgentEnv(t)
	ctx := context.Background()

	// localSkillIDByTitle: nil storage, empty title, match found, miss.
	assert.Empty(t, localSkillIDByTitle(ctx, nil, sec, "Go"))
	assert.Empty(t, localSkillIDByTitle(ctx, provider, sec, " "))
	require.NoError(t, provider.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:     "ASK-BND-W2",
		objects.FieldKeyKind:   objects.KindAgentSkill,
		objects.FieldKeyTitle:  "Boundary Skill",
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	}))
	assert.Equal(t, "ASK-BND-W2", localSkillIDByTitle(ctx, provider, sec, "boundary skill"))
	assert.Empty(t, localSkillIDByTitle(ctx, provider, sec, "Nonexistent Skill"))

	// verifyBLITDDReady across nil, direct test, criteria covered via test & crit, and uncovered.
	assert.False(t, verifyBLITDDReady(ctx, provider, sec, nil))
	storage.CreateCASVisible(t, provider, ctx, sec, map[string]any{
		objects.FieldKeyID:       "CRIT-W2-1",
		objects.FieldKeyKind:     objects.KindCriteria,
		objects.FieldKeyTitle:    "Crit 1",
		objects.FieldKeyStatus:   "validated",
		objects.FieldKeyCategory: "functional",
	}, "validated")
	storage.CreateCASVisible(t, provider, ctx, sec, map[string]any{
		objects.FieldKeyID:           "TST-W2-1",
		objects.FieldKeyKind:         objects.KindTestCase,
		objects.FieldKeyTitle:        "Test 1",
		objects.FieldKeyStatus:       "active",
		objects.FieldKeyCriteriaRefs: []any{"CRIT-W2-1"},
	}, "active")
	assert.True(t, verifyBLITDDReady(ctx, provider, sec, map[string]any{objects.FieldKeyTestCaseRefs: []any{"TST-W2-1"}}))
	assert.True(t, verifyBLITDDReady(ctx, provider, sec, map[string]any{objects.FieldKeyCriteriaRefs: []any{"CRIT-W2-1"}, objects.FieldKeyTestCaseRefs: []any{"TST-W2-1"}}))
	assert.False(t, verifyBLITDDReady(ctx, provider, sec, map[string]any{objects.FieldKeyCriteriaRefs: []any{"CRIT-UNCOVERED"}}))

	// isBlockedByUnverifiedUpstream + resolveVerifiedUpstreamDeliverables.
	assert.False(t, isBlockedByUnverifiedUpstream(ctx, nil, sec, nil))
	assert.True(t, isBlockedByUnverifiedUpstream(ctx, provider, sec, map[string]any{"depends_on": []any{"ATK-MISSING"}}))
	storage.CreateCASVisible(t, provider, ctx, sec, map[string]any{
		objects.FieldKeyID:        "BLI-UP-W2",
		objects.FieldKeyKind:      objects.KindBacklogItem,
		objects.FieldKeyTitle:     "Upstream Deliverable",
		objects.FieldKeyStatus:    objects.ObjectStatusComplete,
		objects.FieldKeyArtifacts: []any{"pkg/foo/bar.go"},
		"result_summary":          "Implemented foo bar",
	}, objects.ObjectStatusComplete)
	item := map[string]any{"depends_on": []any{"BLI-UP-W2"}}
	assert.False(t, isBlockedByUnverifiedUpstream(ctx, provider, sec, item))
	deliv := resolveVerifiedUpstreamDeliverables(ctx, provider, sec, item)
	assert.Contains(t, deliv, "pkg/foo/bar.go")
	assert.Contains(t, deliv, "Implemented foo bar")

	// resolveItemPersonaID, resolveOrchestratedTaskClaimant, buildOrchestrationExecutorArgs, seedAgentWorktreeRuntime.
	assert.Equal(t, "PER-A", resolveItemPersonaID(koi.Wrap(map[string]any{objects.FieldKeyAssigneePersonaRef: "PER-A"})))
	assert.Equal(t, "PER-B", resolveItemPersonaID(koi.Wrap(map[string]any{objects.FieldKeyPersonaRef: "PER-B"})))
	assert.Equal(t, "PER-C", resolveItemPersonaID(koi.Wrap(map[string]any{objects.FieldKeyPersonaRefs: []any{"PER-C"}})))
	assert.Equal(t, "PER-FALL", resolveOrchestratedTaskClaimant(map[string]any{}, "PER-FALL"))
	assert.Contains(t, buildOrchestrationExecutorArgs("ATK-1", "do work", 5*time.Minute), "--timeout")
	wtDir := t.TempDir()
	require.NoError(t, seedAgentWorktreeRuntime(root, wtDir))
}

func TestBoundaryW2_CAPStartStopStatusAndRecoverCommands(t *testing.T) {
	root, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// Stale spec helpers & empty proc error.
	assert.False(t, isStaleCapHeartbeatSpecError(nil))
	assert.True(t, isStaleCapHeartbeatSpecError(errors.New("invalid job_type cap_heartbeat")))
	assert.Contains(t, capStaleSpecRemediationHint(), "sync-specs")
	require.Error(t, runCAPStart(NewCAPStartCmd(), nil, &cli.Processor{}))

	// cap start -> cap status -> cap stop in JSON and table formats.
	_, err := executeAgentCommand(t, root, provider, "cap", "start", "--dispatch-mode", "invalid-mode")
	require.Error(t, err)

	startOut, err := executeAgentCommand(t, root, provider, "cap", "start", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, startOut, `"enabled"`)

	statusTable, err := executeAgentCommand(t, root, provider, "cap", "status", "--format", "table")
	require.NoError(t, err)
	assert.NotEmpty(t, statusTable)

	stopOut, err := executeAgentCommand(t, root, provider, "cap", "stop", "--reason", "boundary-done", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, stopOut, `"enabled": false`)

	// recover command with --all and --stale, plus invalid semantic plan arg.
	recOut, err := executeAgentCommand(t, root, provider, "recover", "--all", "--stale")
	require.NoError(t, err)
	assert.Contains(t, recOut, "Recovered")
	_, err = executeAgentCommand(t, root, provider, "recover", "PLAN-NONEXISTENT-999")
	require.Error(t, err)
}

func TestBoundaryW2_SessionStartHookChatCursorsAndPersistOutcome(t *testing.T) {
	root, provider, sec := newBoundaryAgentEnv(t)
	ctx := context.Background()

	// runSessionStartHookWithDeps with JSON stdin payload.
	var hookOut bytes.Buffer
	stdin := strings.NewReader(`{"session_id":"sess-w2-1","cwd":"` + root + `"}`)
	require.NoError(t, runSessionStartHookWithDeps(ctx, sec, provider, root, "claude_code", stdin, &hookOut))

	// Chat responder cursor load/save + disabled channel run.
	emptyCursors, err := loadChatResponderCursors(root)
	require.NoError(t, err)
	assert.Empty(t, emptyCursors)
	now := time.Now().UTC()
	require.NoError(t, saveChatResponderCursor(root, "conv-1", 42, now))
	loaded, err := loadChatResponderCursors(root)
	require.NoError(t, err)
	assert.Equal(t, int64(42), loaded["conv-1"].LastStep)

	crOut, err := executeAgentCommand(t, root, provider, "chat-responder")
	require.NoError(t, err)
	assert.NotEmpty(t, crOut)

	// persistOrchestratedTaskOutcome updates status, claimed_by, outputs, and commit_hashes.
	storage.CreateCASVisible(t, provider, ctx, sec, map[string]any{
		objects.FieldKeyID:                 "ATK-PERSIST-W2",
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Persist outcome task",
		objects.FieldKeyStatus:             objects.ObjectStatusApproved,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
	}, objects.ObjectStatusApproved)
	st := &orchestratorState{sp: provider, secCtx: sec, opts: OrchestrateOptions{PersonaID: "PER-DEFAULT-OPERATOR"}}
	require.NoError(t, persistOrchestratedTaskOutcome(ctx, st, "ATK-PERSIST-W2", objects.ObjectStatusInProgress, map[string]any{
		"summary":    "started",
		"commit_sha": "deadbeef1234",
	}))
	updated, err := provider.Read(ctx, sec, "ATK-PERSIST-W2")
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusInProgress, updated[objects.FieldKeyStatus])
	assert.Equal(t, "PER-DEFAULT-OPERATOR", updated[objects.FieldKeyClaimedBy])
	require.Error(t, persistOrchestratedTaskOutcome(ctx, st, "ATK-MISSING-W2", objects.ObjectStatusError, nil))
}
