package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestOrchestrateCmd_BatchPlanFlag_EmitsConflictPartitionedDAG(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	req := map[string]any{
		objects.FieldKeyID:            "REQ-BATCH-001",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Requirement for Batch Plan",
		objects.FieldKeyStatus:        "active",
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	storage.CreateCASVisible(t, provider, ctx, secCtx, req, "active")

	cri := map[string]any{
		objects.FieldKeyID:            "CRI-BATCH-001",
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "Criterion for Batch Plan",
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyStatus:        "awaiting_verification",
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	storage.CreateCASVisible(t, provider, ctx, secCtx, cri, "awaiting_verification")

	plan := map[string]any{
		objects.FieldKeyID:             "PRI-BATCH-001",
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyTitle:          "Parallel Batch DAG Plan",
		objects.FieldKeyStatus:         objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion:  "2.0.0",
		objects.FieldKeyPersonaRefs:    []any{objects.ConstPersonaDefaultOperator},
		objects.FieldKeyWorkstreamRefs: []any{"WS-001"},
	}
	storage.CreateCASVisible(t, provider, ctx, secCtx, plan, objects.ObjectStatusInProgress)

	for _, bli := range []map[string]any{
		{
			objects.FieldKeyID:              "BLI-BATCH-001",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Worktree detector",
			objects.FieldKeyDescription:     "Detect linked git worktrees in pkg/paths/agent_worktree.go",
			objects.FieldKeyRequirementRefs: []any{"REQ-BATCH-001"},
			objects.FieldKeyCriteriaRefs:    []any{"CRI-BATCH-001"},
			objects.FieldKeyEstimatedEffort: "1d",
			objects.FieldKeyPersonaRef:      objects.ConstPersonaDefaultOperator,
			objects.FieldKeyModelTier:       "tier_2_simple",
			objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
			objects.FieldKeyPriorityPlanRef: "PRI-BATCH-001",
			objects.FieldKeySchemaVersion:   "2.0.0",
			"target_files":                  []any{"pkg/paths/agent_worktree.go"},
		},
		{
			objects.FieldKeyID:              "BLI-BATCH-002",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Plan branch command",
			objects.FieldKeyDescription:     "Add plan branch subcommand in cmd/zqk/plan/branch.go",
			objects.FieldKeyRequirementRefs: []any{"REQ-BATCH-001"},
			objects.FieldKeyCriteriaRefs:    []any{"CRI-BATCH-001"},
			objects.FieldKeyEstimatedEffort: "1d",
			objects.FieldKeyPersonaRef:      objects.ConstPersonaDefaultOperator,
			objects.FieldKeyModelTier:       "tier_2_simple",
			objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
			objects.FieldKeyPriorityPlanRef: "PRI-BATCH-001",
			objects.FieldKeySchemaVersion:   "2.0.0",
			"target_files":                  []any{"cmd/zqk/plan/branch.go"},
		},
		{
			objects.FieldKeyID:              "BLI-BATCH-003",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Second worktree tweak",
			objects.FieldKeyDescription:     "Follow-up edit to pkg/paths/agent_worktree.go",
			objects.FieldKeyRequirementRefs: []any{"REQ-BATCH-001"},
			objects.FieldKeyCriteriaRefs:    []any{"CRI-BATCH-001"},
			objects.FieldKeyEstimatedEffort: "1d",
			objects.FieldKeyPersonaRef:      objects.ConstPersonaDefaultOperator,
			objects.FieldKeyModelTier:       "tier_2_simple",
			objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
			objects.FieldKeyPriorityPlanRef: "PRI-BATCH-001",
			objects.FieldKeySchemaVersion:   "2.0.0",
			"target_files":                  []any{"pkg/paths/agent_worktree.go"},
		},
	} {
		storage.CreateCASVisible(t, provider, ctx, secCtx, bli, objects.ObjectStatusPlanned)
	}

	out, err := executeAgentCommand(t, tempDir, provider, "orchestrate", "PRI-BATCH-001", "--batch-plan", "--format", "json")
	require.NoError(t, err)

	var resp map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &resp), "invalid json: %s", out)
	assert.Equal(t, "batch_plan_emitted", resp["delivery_result"])
	assert.Equal(t, "integration/PRI-BATCH-001", resp["plan_branch"])

	dagRaw, ok := resp["parallel_batch_plan"].(map[string]any)
	require.True(t, ok, "expected parallel_batch_plan object")
	assert.Equal(t, float64(3), dagRaw["total_tasks"])
	assert.Equal(t, float64(2), dagRaw["total_waves"])

	waves, ok := dagRaw["waves"].([]any)
	require.True(t, ok)
	require.Len(t, waves, 2)

	wave1 := waves[0].(map[string]any)["tasks"].([]any)
	wave2 := waves[1].(map[string]any)["tasks"].([]any)
	require.Len(t, wave1, 2, "disjoint BLI-BATCH-001 and BLI-BATCH-002 should share wave 1")
	require.Len(t, wave2, 1, "overlapping BLI-BATCH-003 should land in wave 2")

	// Default format output (yaml in harness) also succeeds with snake_case keys.
	yamlOut, err := executeAgentCommand(t, tempDir, provider, "orchestrate", "PRI-BATCH-001", "--batch-plan")
	require.NoError(t, err)
	assert.Contains(t, yamlOut, "plan_branch: integration/PRI-BATCH-001")
	assert.Contains(t, yamlOut, "wave: 1")
	assert.Contains(t, yamlOut, "wave: 2")

	// Explicit --plan-id flag selects the target plan without a positional arg (issue #1878).
	flagOut, err := executeAgentCommand(t, tempDir, provider, "orchestrate", "--plan-id", "PRI-BATCH-001", "--batch-plan", "--format", "json")
	require.NoError(t, err)
	var flagResp map[string]any
	require.NoError(t, json.Unmarshal([]byte(flagOut), &flagResp))
	assert.Equal(t, "integration/PRI-BATCH-001", flagResp["plan_branch"])
	assert.Equal(t, "batch_plan_emitted", flagResp["delivery_result"])
	flagDAG, ok := flagResp["parallel_batch_plan"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "PRI-BATCH-001", flagDAG["plan_id"])

	// Conflicting positional plan arg and --plan-id must fail closed.
	_, conflictErr := executeAgentCommand(t, tempDir, provider, "orchestrate", "PRI-BATCH-001", "--plan-id", "PRI-OTHER-001", "--batch-plan")
	require.Error(t, conflictErr)
	assert.Contains(t, conflictErr.Error(), "conflicting plan targets")
}
