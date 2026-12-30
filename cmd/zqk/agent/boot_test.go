package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/router"
)

func TestNewBootCmd(t *testing.T) {
	cmd := NewBootCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "boot", cmd.Use)
	assert.NotNil(t, cmd.RunE)
	for _, flagName := range []string{"template", "persona-ref", "agent-id", "plan-id", "host", "scope", "tier", "model", "limit"} {
		assert.NotNil(t, cmd.Flags().Lookup(flagName), "expected flag --%s", flagName)
	}

	goCmd := NewGoCmd()
	require.NotNil(t, goCmd)
	assert.Equal(t, "go", goCmd.Use)
	assert.NotNil(t, goCmd.RunE)
}

func TestBootCmd_ZeroFlagFallbackAndFormats(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	t.Run("json_zero_flags_graceful_fallback", func(t *testing.T) {
		out, err := executeAgentCommand(t, tempDir, provider, "boot", "--format", "json")
		require.NoError(t, err, "zero-flag boot failed: %s", out)

		var resp map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &resp))

		assert.Equal(t, bootSchemaVersion, resp["schema"])
		assert.Equal(t, agentprompt.BootTPMOrchestratorTemplateID, resp["template_id"])
		assert.Equal(t, agentprompt.PromptTemplateSourceFallback, resp["template_source"])
		assert.Equal(t, defaultBootPersonaRef, resp["persona_ref"])
		assert.Equal(t, string(router.TierHeavy), resp["recommended_tier"])
		assert.NotEmpty(t, resp["context_hash"])
		assert.Contains(t, resp["pre_subagent_hook"], "agent hook pre-subagent")

		warnings, ok := resp["warnings"].([]any)
		require.True(t, ok, "expected warnings when templates unseeded")
		assert.NotEmpty(t, warnings)

		manifest, ok := resp["fan_out_manifest"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, agentprompt.FanoutSubagentWorkerTemplateID, manifest["worker_prompt_template_id"])
		assert.Equal(t, true, manifest["pre_subagent_hook_required"])
		assert.Equal(t, true, manifest["bypass_prohibited"])
		assert.Contains(t, manifest["pre_subagent_hook_command"], "agent hook pre-subagent")

		policy, ok := manifest["model_routing_policy"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "heavy", policy["tpm_arch"].(map[string]any)["tier"])
		assert.Equal(t, "standard", policy["implementation"].(map[string]any)["tier"])
		assert.Equal(t, "fast", policy["search_triage"].(map[string]any)["tier"])

		workers, ok := manifest["workers"].([]any)
		require.True(t, ok)
		assert.Len(t, workers, 3, "default role-based fan-out lanes when no open BLIs")
	})

	t.Run("yaml_format", func(t *testing.T) {
		out, err := executeAgentCommand(t, tempDir, provider, "boot", "--format", "yaml")
		require.NoError(t, err, "yaml boot failed: %s", out)

		var resp map[string]any
		require.NoError(t, yaml.Unmarshal([]byte(out), &resp))
		assert.Equal(t, bootSchemaVersion, resp["schema"])
		assert.Equal(t, agentprompt.BootTPMOrchestratorTemplateID, resp["template_id"])
	})

	t.Run("agent_prompt_format", func(t *testing.T) {
		out, err := executeAgentCommand(t, tempDir, provider, "boot", "--format", "agent-prompt")
		require.NoError(t, err, "agent-prompt boot failed: %s", out)
		assert.Contains(t, out, "# One-Signal TPM Boot Directive")
		assert.Contains(t, out, agentprompt.BootTPMOrchestratorTemplateID)
		assert.Contains(t, out, agentprompt.FanoutSubagentWorkerTemplateID)
		assert.Contains(t, out, "agent hook pre-subagent")
		assert.Contains(t, out, "## Model Routing Policy")
		assert.Contains(t, out, "## Prepared Context")
	})

	t.Run("table_format", func(t *testing.T) {
		out, err := executeAgentCommand(t, tempDir, provider, "boot", "--format", "table")
		require.NoError(t, err, "table boot failed: %s", out)
		assert.NotEmpty(t, strings.TrimSpace(out))
		assert.Contains(t, out, agentprompt.BootTPMOrchestratorTemplateID)
	})
}

// bootSeededFixtures returns CAS prompt templates, an active plan, and its backlog items for boot tests.
func bootSeededFixtures() []map[string]any {
	return append([]map[string]any{
		{
			objects.FieldKeyID:         agentprompt.BootTPMOrchestratorTemplateID,
			objects.FieldKeyKind:       objects.KindPromptTemplate,
			objects.FieldKeyTitle:      "Seeded One-Signal TPM Boot",
			objects.FieldKeyStatus:     "active",
			objects.FieldKeyPromptBody: "SEEDED_TPM_ORCHESTRATOR_BODY",
		},
		{
			objects.FieldKeyID:         agentprompt.FanoutSubagentWorkerTemplateID,
			objects.FieldKeyKind:       objects.KindPromptTemplate,
			objects.FieldKeyTitle:      "Seeded Subagent Worker",
			objects.FieldKeyStatus:     "active",
			objects.FieldKeyPromptBody: "SEEDED_WORKER_BODY",
		},
		{
			objects.FieldKeyID:          "PRI-BOOT-TEST-001",
			objects.FieldKeyKind:        objects.KindPriorityPlan,
			objects.FieldKeyTitle:       "One-Signal Boot Plan",
			objects.FieldKeyDescription: "Priority plan for one-signal boot test",
			objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
			objects.FieldKeyActiveOrder: 1,
		},
	}, bootSeededBLIs()...)
}

func bootSeededBLIs() []map[string]any {
	return []map[string]any{
		{
			objects.FieldKeyID:              "BLI-BOOT-ARCH-001",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Architect security boundary ADR",
			objects.FieldKeyDescription:     "Design architecture and security boundary contract",
			objects.FieldKeyStatus:          "in_progress",
			objects.FieldKeyPriorityPlanRef: "PRI-BOOT-TEST-001",
		},
		{
			objects.FieldKeyID:              "BLI-BOOT-IMPL-002",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Implement boot CLI handler",
			objects.FieldKeyDescription:     "Implement one-signal boot CLI handler and tests",
			objects.FieldKeyStatus:          "planned",
			objects.FieldKeyPriorityPlanRef: "PRI-BOOT-TEST-001",
		},
		{
			objects.FieldKeyID:              "BLI-BOOT-SCOUT-003",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Triage and search open flakes",
			objects.FieldKeyDescription:     "Search and triage open test flakes",
			objects.FieldKeyStatus:          "planned",
			objects.FieldKeyPriorityPlanRef: "PRI-BOOT-TEST-001",
		},
		{
			objects.FieldKeyID:              "BLI-BOOT-DONE-004",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Already completed item",
			objects.FieldKeyDescription:     "Completed work item excluded from open BLIs",
			objects.FieldKeyStatus:          "completed",
			objects.FieldKeyPriorityPlanRef: "PRI-BOOT-TEST-001",
		},
	}
}

func TestBootCmd_SeededTemplatesAndLivePlanFanOut(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := pkgctx.WithPromoteOnCreate(context.Background())
	sec := pkgctx.NewSystemSecurityContext()
	for _, obj := range bootSeededFixtures() {
		require.NoError(t, provider.Create(ctx, sec, obj), "create %v", obj[objects.FieldKeyID])
	}

	out, err := executeAgentCommand(t, tempDir, provider, "boot",
		"--plan-id", "PRI-BOOT-TEST-001",
		"--agent-id", "claude-code",
		"--host", "claude_code",
		"--format", "json",
	)
	require.NoError(t, err, "seeded boot failed: %s", out)

	var resp map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &resp))

	assert.Equal(t, agentprompt.PromptTemplateSourceCAS, resp["template_source"])
	assert.Equal(t, "PRI-BOOT-TEST-001", resp["active_plan_id"])
	require.Equal(t, float64(3), resp["open_bli_count"], "boot json: %s", out)
	require.Equal(t, float64(3), resp["fan_out_workers"])
	assert.Contains(t, resp["boot_prompt"], "SEEDED_TPM_ORCHESTRATOR_BODY")
	assert.Equal(t, 1, strings.Count(resp["boot_prompt"].(string), "SEEDED_TPM_ORCHESTRATOR_BODY"), "boot_prompt must emit template body once")
	tplMeta, ok := resp["prompt_template"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, agentprompt.BootTPMOrchestratorTemplateID, tplMeta["template_id"])
	assert.Equal(t, agentprompt.PromptTemplateSourceCAS, tplMeta["source"])
	_, hasDupBody := tplMeta["body"]
	assert.False(t, hasDupBody, "prompt_template must not duplicate boot_prompt body in serialized output")

	liveState := resp["live_state"].(map[string]any)
	feedPending := liveState["feed_pending"].(map[string]any)
	assert.Equal(t, "claude-code", feedPending["agent_id"])

	manifest := resp["fan_out_manifest"].(map[string]any)
	assert.Equal(t, agentprompt.PromptTemplateSourceCAS, manifest["worker_prompt_source"])
	workers := manifest["workers"].([]any)
	require.Len(t, workers, 3)

	tierByBLI := map[string]string{}
	for _, raw := range workers {
		w := raw.(map[string]any)
		tierByBLI[w["bli_id"].(string)] = w["model_tier"].(string)
		assert.Equal(t, agentprompt.FanoutSubagentWorkerTemplateID, w["prompt_template_ref"])
		assert.Contains(t, w["pre_subagent_hook"], "agent hook pre-subagent")
		assert.Contains(t, w["prepare_context_cmd"], "agent prepare-context")
	}
	assert.Equal(t, "heavy", tierByBLI["BLI-BOOT-ARCH-001"])
	assert.Equal(t, "standard", tierByBLI["BLI-BOOT-IMPL-002"])
	assert.Equal(t, "fast", tierByBLI["BLI-BOOT-SCOUT-003"])
}

func TestBootCmd_FailClosedBoundaries(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	t.Run("explicit_missing_template_fails_closed", func(t *testing.T) {
		_, err := executeAgentCommand(t, tempDir, provider, "boot", "--template", "PROMPT-NONEXISTENT-999")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found in CAS")
	})

	t.Run("unsupported_host_fails_closed", func(t *testing.T) {
		_, err := executeAgentCommand(t, tempDir, provider, "boot", "--host", "bogus_host")
		require.Error(t, err)
	})

	t.Run("unsupported_scope_fails_closed", func(t *testing.T) {
		_, err := executeAgentCommand(t, tempDir, provider, "boot", "--scope", "galaxy")
		require.Error(t, err)
	})

	t.Run("unsupported_tier_fails_closed", func(t *testing.T) {
		_, err := executeAgentCommand(t, tempDir, provider, "boot", "--tier", "ludicrous")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported --tier")
	})

	t.Run("nil_storage_returns_error", func(t *testing.T) {
		_, err := AssembleBootDirective(context.Background(), pkgctx.NewSystemSecurityContext(), nil, BootInput{})
		require.Error(t, err)
	})
}

func TestBootHelpers_Coverage(t *testing.T) {
	t.Parallel()

	assert.True(t, isTerminalBLIStatus("completed"))
	assert.True(t, isTerminalBLIStatus("archived"))
	assert.False(t, isTerminalBLIStatus("planned"))

	assert.Less(t, bliStatusRank("in_progress"), bliStatusRank("planned"))
	assert.Less(t, bliStatusRank("planned"), bliStatusRank("validated"))
	assert.Less(t, bliStatusRank("validated"), bliStatusRank("originated"))
	assert.Less(t, bliStatusRank("originated"), bliStatusRank("blocked"))
	assert.Less(t, bliStatusRank("blocked"), bliStatusRank("custom"))

	assert.Equal(t, "PER-A", firstStringRef([]string{"PER-A", "PER-B"}))
	assert.Equal(t, "PER-C", firstStringRef([]any{"", "PER-C"}))
	assert.Equal(t, "PER-D", firstStringRef("PER-D"))
	assert.Equal(t, "", firstStringRef(123))

	roster := bootPersonaRoster{loaded: true, lanes: map[string]string{bootLaneCraftsman: "PER-COMMUNITY-SOFTWARE-ENGINEER"}}
	role, persona, tier := classifyWorkerForBLI(BootOpenBLI{
		ID:        "BLI-EXPLICIT-TIER",
		Title:     "Routine item",
		ModelTier: "fast",
	}, roster, nil)
	assert.Equal(t, "scout", role)
	assert.Equal(t, "PER-COMMUNITY-SOFTWARE-ENGINEER", persona)
	assert.Equal(t, router.TierFast, tier)

	role, _, tier = classifyWorkerForBLI(BootOpenBLI{
		ID:         "BLI-EXPLICIT-COMPLEXITY",
		Title:      "Item with complexity",
		Complexity: "high",
	}, roster, nil)
	assert.Equal(t, "architect", role)
	assert.Equal(t, router.TierHeavy, tier)
}
