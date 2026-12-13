package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestModelTierRouting_Issue2836_BacklogItemAndAgentTaskPrecedence(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed architect persona for assignee_persona_ref reference integrity.
	archPersona := map[string]any{
		objects.FieldKeyID:            "PER-COMMUNITY-SYSTEM-ARCHITECT",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "System Architect",
		objects.FieldKeyRole:          "System Architect",
		objects.FieldKeyDescription:   "Architecture design and review persona.",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, provider.Create(ctx, secCtx, archPersona))

	// Create a backlog_item with model_tier: standard whose description contains
	// high-complexity architectural keywords that would otherwise trigger the heavy heuristic.
	bli := map[string]any{
		objects.FieldKeyID:            "BLI-TIER-2836-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Redesign distributed storage consensus architecture",
		objects.FieldKeyDescription:   "Redesign the storage layer to support multi-writer concurrency, crash injection, and formal proof of durability across multiple packages.",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeyModelTier:     "standard",
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, provider.Create(ctx, secCtx, bli))

	// Create an agent_task with explicit model_tier: standard.
	atk := map[string]any{
		objects.FieldKeyID:                 "ATK-TIER-2836-001",
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Audit distributed consensus state machine",
		objects.FieldKeyDescription:        "Redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection.",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeyAssigneePersonaRef: "PER-COMMUNITY-SYSTEM-ARCHITECT",
		objects.FieldKeyModelTier:          "standard",
		objects.FieldKeySchemaVersion:      "2.0.0",
	}
	require.NoError(t, provider.Create(ctx, secCtx, atk))

	// Create an agent_task WITHOUT its own model_tier, linked to BLI-TIER-2836-001 (model_tier: standard).
	atkLinked := map[string]any{
		objects.FieldKeyID:                 "ATK-TIER-2836-LINKED",
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Execute linked backlog item",
		objects.FieldKeyDescription:        "Redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection.",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeyAssigneePersonaRef: "PER-COMMUNITY-SYSTEM-ARCHITECT",
		objects.FieldKeyRelatedObjectRefs:  []any{"BLI-TIER-2836-001"},
		objects.FieldKeySchemaVersion:      "2.0.0",
	}
	require.NoError(t, provider.Create(ctx, secCtx, atkLinked))

	personas := []struct {
		name string
		ref  string
	}{
		{"architect", "PER-COMMUNITY-SYSTEM-ARCHITECT"},
		{"implementor", "PER-COMMUNITY-SOFTWARE-ENGINEER"},
		{"writer", "PER-TECHNICAL-WRITER"},
		{"qa", "PER-COMMUNITY-QA-AUDITOR"},
	}

	// 1. backlog_item with model_tier: standard routes to standard (sonnet) with source=task_field across all personas.
	for _, p := range personas {
		t.Run("backlog_item_standard_"+p.name, func(t *testing.T) {
			out, err := executeAgentCommand(t, tempDir, provider,
				"prepare-context", "BLI-TIER-2836-001",
				"--persona-ref", p.ref,
				"--host", "claude_code",
				"--scope", "narrow",
				"--format", "json",
			)
			require.NoError(t, err, "out: %s", out)

			var payload map[string]any
			require.NoError(t, json.Unmarshal([]byte(out), &payload))
			assert.Equal(t, "standard", payload["recommended_tier"])
			assert.Equal(t, "sonnet", payload["recommended_model"])
			assert.Equal(t, "task_field", payload["routing_source"])

			prompt, _ := payload["prompt"].(string)
			assert.Contains(t, prompt, "Model Routing: tier=standard, model=sonnet, source=task_field (host: claude_code)")
		})
	}

	// 2. agent_task with model_tier: standard routes to standard (sonnet) with source=task_field and persists audit record.
	for _, p := range personas {
		t.Run("agent_task_standard_"+p.name, func(t *testing.T) {
			out, err := executeAgentCommand(t, tempDir, provider,
				"prepare-context", "ATK-TIER-2836-001",
				"--persona-ref", p.ref,
				"--host", "claude_code",
				"--scope", "narrow",
				"--format", "json",
			)
			require.NoError(t, err, "out: %s", out)

			var payload map[string]any
			require.NoError(t, json.Unmarshal([]byte(out), &payload))
			assert.Equal(t, "standard", payload["recommended_tier"])
			assert.Equal(t, "sonnet", payload["recommended_model"])
			assert.Equal(t, "task_field", payload["routing_source"])

			expectedLine := "Model Routing: tier=standard, model=sonnet, source=task_field (host: claude_code)"
			prompt, _ := payload["prompt"].(string)
			assert.Contains(t, prompt, expectedLine)

			// Audit record persisted on agent_task.
			updatedTask, err := provider.Read(ctx, secCtx, "ATK-TIER-2836-001")
			require.NoError(t, err)
			assert.Equal(t, expectedLine, updatedTask[objects.FieldKeyResolvedModelRouting])
		})
	}

	// 3. agent_task without its own model_tier inherits linked backlog_item's model_tier (source=task_field).
	t.Run("agent_task_inherits_linked_backlog_item_model_tier", func(t *testing.T) {
		out, err := executeAgentCommand(t, tempDir, provider,
			"prepare-context", "ATK-TIER-2836-LINKED",
			"--host", "claude_code",
			"--scope", "narrow",
			"--format", "json",
		)
		require.NoError(t, err, "out: %s", out)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		assert.Equal(t, "standard", payload["recommended_tier"])
		assert.Equal(t, "sonnet", payload["recommended_model"])
		assert.Equal(t, "task_field", payload["routing_source"])

		expectedLine := "Model Routing: tier=standard, model=sonnet, source=task_field (host: claude_code)"
		updatedTask, err := provider.Read(ctx, secCtx, "ATK-TIER-2836-LINKED")
		require.NoError(t, err)
		assert.Equal(t, expectedLine, updatedTask[objects.FieldKeyResolvedModelRouting])
	})

	// 4. --tier overrides task model_tier (source=cli_tier).
	t.Run("cli_tier_overrides_task_model_tier", func(t *testing.T) {
		out, err := executeAgentCommand(t, tempDir, provider,
			"prepare-context", "BLI-TIER-2836-001",
			"--persona-ref", "PER-COMMUNITY-SYSTEM-ARCHITECT",
			"--host", "claude_code",
			"--tier", "fast",
			"--format", "json",
		)
		require.NoError(t, err, "out: %s", out)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		assert.Equal(t, "fast", payload["recommended_tier"])
		assert.Equal(t, "haiku", payload["recommended_model"])
		assert.Equal(t, "cli_tier", payload["routing_source"])

		prompt, _ := payload["prompt"].(string)
		assert.Contains(t, prompt, "Model Routing: tier=fast, model=haiku, source=cli_tier (host: claude_code)")
	})

	// 5. --model overrides both --tier and task model_tier (source=cli_model).
	t.Run("cli_model_overrides_cli_tier_and_task_model_tier", func(t *testing.T) {
		out, err := executeAgentCommand(t, tempDir, provider,
			"prepare-context", "ATK-TIER-2836-001",
			"--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
			"--host", "claude_code",
			"--tier", "fast",
			"--model", "opus",
			"--format", "json",
		)
		require.NoError(t, err, "out: %s", out)

		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &payload))
		assert.Equal(t, "heavy", payload["recommended_tier"])
		assert.Equal(t, "opus", payload["recommended_model"])
		assert.Equal(t, "cli_model", payload["routing_source"])

		expectedLine := "Model Routing: tier=heavy, model=opus, source=cli_model (host: claude_code)"
		prompt, _ := payload["prompt"].(string)
		assert.Contains(t, prompt, expectedLine)

		// Audit record on agent_task updates to reflect the latest resolved routing line.
		updatedTask, err := provider.Read(ctx, secCtx, "ATK-TIER-2836-001")
		require.NoError(t, err)
		assert.Equal(t, expectedLine, updatedTask[objects.FieldKeyResolvedModelRouting])
	})
}

func TestPreSubagentHook_Issue2836_RespectsModelTierAndHostModelAdvisory(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_issue_2836",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)

	archPersona := map[string]any{
		objects.FieldKeyID:            "PER-COMMUNITY-SYSTEM-ARCHITECT",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "System Architect",
		objects.FieldKeyRole:          "System Architect",
		objects.FieldKeyDescription:   "Architecture design and review persona.",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(ctx, secCtx, archPersona))

	bli := map[string]any{
		objects.FieldKeyID:            "BLI-HOOK-2836-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Redesign distributed consensus storage layer",
		objects.FieldKeyDescription:   "Redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection across multiple packages.",
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeyModelTier:     "standard",
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	require.NoError(t, fs.Create(ctx, secCtx, bli))

	atk := map[string]any{
		objects.FieldKeyID:                 "ATK-HOOK-2836-001",
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Implement storage layer consensus refactor",
		objects.FieldKeyDescription:        "Redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection.",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeyAssigneePersonaRef: "PER-COMMUNITY-SYSTEM-ARCHITECT",
		objects.FieldKeyModelTier:          "standard",
		objects.FieldKeySchemaVersion:      "2.0.0",
	}
	require.NoError(t, fs.Create(ctx, secCtx, atk))

	t.Run("claude_code_without_host_model_uses_bli_model_tier", func(t *testing.T) {
		payload := `{
			"session_id": "sess-2836-01",
			"hook_event_name": "PreToolUse",
			"tool_name": "Agent",
			"tool_input": {
				"description": "Implement BLI",
				"prompt": "Implement BLI-HOOK-2836-001",
				"subagent_type": "general-purpose"
			},
			"cwd": "` + strings.ReplaceAll(root, `\`, `\\`) + `"
		}`
		var outBuf bytes.Buffer
		require.NoError(t, runPreSubagentHookWithDeps(ctx, secCtx, fs, root, "claude_code", bytes.NewReader([]byte(payload)), &outBuf))

		var raw map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw))
		hso := raw["hookSpecificOutput"].(map[string]any)
		additionalCtx := hso["additionalContext"].(string)
		assert.Contains(t, additionalCtx, "Model Routing: tier=standard, model=sonnet, source=task_field (host: claude_code)")
		assert.NotContains(t, additionalCtx, "tier=heavy")
	})

	t.Run("claude_code_with_explicit_host_model_labels_advisory_and_audits_agent_task", func(t *testing.T) {
		payload := `{
			"session_id": "sess-2836-02",
			"hook_event_name": "PreToolUse",
			"tool_name": "Agent",
			"tool_input": {
				"description": "Execute ATK",
				"prompt": "Execute ATK-HOOK-2836-001",
				"subagent_type": "general-purpose",
				"model": "haiku"
			},
			"cwd": "` + strings.ReplaceAll(root, `\`, `\\`) + `"
		}`
		var outBuf bytes.Buffer
		require.NoError(t, runPreSubagentHookWithDeps(ctx, secCtx, fs, root, "claude_code", bytes.NewReader([]byte(payload)), &outBuf))

		var raw map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &raw))
		hso := raw["hookSpecificOutput"].(map[string]any)
		additionalCtx := hso["additionalContext"].(string)
		expectedLine := "Model Routing (advisory; host dispatch model=haiku): tier=standard, model=sonnet, source=task_field (host: claude_code)"
		assert.Contains(t, additionalCtx, expectedLine)

		// Verify audit record persisted on ATK-HOOK-2836-001.
		updatedTask, err := fs.Read(ctx, secCtx, "ATK-HOOK-2836-001")
		require.NoError(t, err)
		assert.Equal(t, expectedLine, updatedTask[objects.FieldKeyResolvedModelRouting])
	})

	t.Run("explain_reports_routing_metadata_and_host_model", func(t *testing.T) {
		payload := `{
			"session_id": "sess-2836-03",
			"hook_event_name": "PreToolUse",
			"tool_name": "Agent",
			"tool_input": {
				"description": "Explain BLI",
				"prompt": "Implement BLI-HOOK-2836-001",
				"subagent_type": "general-purpose",
				"model": "sonnet"
			},
			"cwd": "` + strings.ReplaceAll(root, `\`, `\\`) + `"
		}`
		var outBuf bytes.Buffer
		require.NoError(t, runPreSubagentHookExplain(ctx, secCtx, fs, root, "claude_code", bytes.NewReader([]byte(payload)), &outBuf))

		var explainOut preSubagentExplainOutput
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &explainOut))
		assert.Equal(t, "standard", string(explainOut.RecommendedTier))
		assert.Equal(t, "sonnet", explainOut.RecommendedModel)
		assert.Equal(t, "task_field", string(explainOut.RoutingSource))
		assert.Equal(t, "sonnet", explainOut.HostModel)
	})
}
