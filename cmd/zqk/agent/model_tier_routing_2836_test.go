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

const (
	tier2836ArchitectPersona = "PER-COMMUNITY-SYSTEM-ARCHITECT"
	tier2836SchemaVersion    = "2.0.0"
	tier2836RedesignSummary  = "Redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection."
	tier2836StandardLine     = "Model Routing: tier=standard, model=sonnet, source=task_field (host: claude_code)"
)

// architectPersona2836 seeds the architect persona for assignee_persona_ref reference integrity.
func architectPersona2836() map[string]any {
	return map[string]any{
		objects.FieldKeyID:            tier2836ArchitectPersona,
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "System Architect",
		objects.FieldKeyRole:          "System Architect",
		objects.FieldKeyDescription:   "Architecture design and review persona.",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion: tier2836SchemaVersion,
	}
}

func standardBacklogItem2836(id, title, description string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         title,
		objects.FieldKeyDescription:   description,
		objects.FieldKeyStatus:        objects.ObjectStatusPlanned,
		objects.FieldKeyModelTier:     "standard",
		objects.FieldKeySchemaVersion: tier2836SchemaVersion,
	}
}

func architectAgentTask2836(id, title string, extra map[string]any) map[string]any {
	task := map[string]any{
		objects.FieldKeyID:                 id,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              title,
		objects.FieldKeyDescription:        tier2836RedesignSummary,
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeyAssigneePersonaRef: tier2836ArchitectPersona,
		objects.FieldKeySchemaVersion:      tier2836SchemaVersion,
	}
	for k, v := range extra {
		task[k] = v
	}
	return task
}

func createObjects2836(ctx context.Context, t *testing.T, sp storage.ObjectStorageProvider, objs ...map[string]any) {
	t.Helper()
	for _, obj := range objs {
		require.NoError(t, sp.Create(ctx, pkgctx.NewSystemSecurityContext(), obj), "create %v", obj[objects.FieldKeyID])
	}
}

func assertResolvedRouting2836(ctx context.Context, t *testing.T, sp storage.ObjectStorageProvider, taskID, wantLine string) {
	t.Helper()
	updatedTask, err := sp.Read(ctx, pkgctx.NewSystemSecurityContext(), taskID)
	require.NoError(t, err)
	assert.Equal(t, wantLine, updatedTask[objects.FieldKeyResolvedModelRouting])
}

type routing2836Case struct {
	name      string
	args      []string
	tier      string
	model     string
	source    string
	auditTask string
}

func (c routing2836Case) routingLine() string {
	return "Model Routing: tier=" + c.tier + ", model=" + c.model + ", source=" + c.source + " (host: claude_code)"
}

func routing2836Cases() []routing2836Case {
	narrow := []string{"--host", "claude_code", "--scope", "narrow", "--format", "json"}
	var cases []routing2836Case
	personas := []struct{ name, ref string }{
		{"architect", tier2836ArchitectPersona},
		{"implementor", "PER-COMMUNITY-SOFTWARE-ENGINEER"},
		{"writer", "PER-TECHNICAL-WRITER"},
		{"qa", "PER-COMMUNITY-QA-AUDITOR"},
	}
	// 1. backlog_item with model_tier: standard routes to standard (sonnet) with source=task_field across all personas.
	for _, p := range personas {
		cases = append(cases, routing2836Case{name: "backlog_item_standard_" + p.name, tier: "standard", model: "sonnet", source: "task_field",
			args: append([]string{"prepare-context", "BLI-TIER-2836-001", "--persona-ref", p.ref}, narrow...)})
	}
	// 2. agent_task with model_tier: standard routes to standard (sonnet) with source=task_field and persists audit record.
	for _, p := range personas {
		cases = append(cases, routing2836Case{name: "agent_task_standard_" + p.name, tier: "standard", model: "sonnet", source: "task_field",
			auditTask: "ATK-TIER-2836-001",
			args:      append([]string{"prepare-context", "ATK-TIER-2836-001", "--persona-ref", p.ref}, narrow...)})
	}
	return append(cases,
		// 3. agent_task without its own model_tier inherits linked backlog_item's model_tier (source=task_field).
		routing2836Case{name: "agent_task_inherits_linked_backlog_item_model_tier", tier: "standard", model: "sonnet", source: "task_field",
			auditTask: "ATK-TIER-2836-LINKED",
			args:      append([]string{"prepare-context", "ATK-TIER-2836-LINKED"}, narrow...)},
		// 4. --tier overrides task model_tier (source=cli_tier).
		routing2836Case{name: "cli_tier_overrides_task_model_tier", tier: "fast", model: "haiku", source: "cli_tier",
			args: []string{"prepare-context", "BLI-TIER-2836-001", "--persona-ref", tier2836ArchitectPersona,
				"--host", "claude_code", "--tier", "fast", "--format", "json"}},
		// 5. --model overrides both --tier and task model_tier (source=cli_model); the audit record follows the latest line.
		routing2836Case{name: "cli_model_overrides_cli_tier_and_task_model_tier", tier: "heavy", model: "opus", source: "cli_model",
			auditTask: "ATK-TIER-2836-001",
			args: []string{"prepare-context", "ATK-TIER-2836-001", "--persona-ref", "PER-COMMUNITY-SOFTWARE-ENGINEER",
				"--host", "claude_code", "--tier", "fast", "--model", "opus", "--format", "json"}},
	)
}

func TestModelTierRouting_Issue2836_BacklogItemAndAgentTaskPrecedence(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	createObjects2836(ctx, t, provider, architectPersona2836())
	seedAgentTestPersonas(t, provider, "PER-COMMUNITY-SOFTWARE-ENGINEER", "PER-TECHNICAL-WRITER", "PER-COMMUNITY-QA-AUDITOR")
	// The backlog_item description carries high-complexity keywords that would otherwise trigger the heavy heuristic.
	createObjects2836(ctx, t, provider,
		standardBacklogItem2836("BLI-TIER-2836-001", "Redesign distributed storage consensus architecture",
			"Redesign the storage layer to support multi-writer concurrency, crash injection, and formal proof of durability across multiple packages."),
		architectAgentTask2836("ATK-TIER-2836-001", "Audit distributed consensus state machine",
			map[string]any{objects.FieldKeyModelTier: "standard"}),
		architectAgentTask2836("ATK-TIER-2836-LINKED", "Execute linked backlog item",
			map[string]any{objects.FieldKeyRelatedObjectRefs: []any{"BLI-TIER-2836-001"}}),
	)

	for _, tc := range routing2836Cases() {
		t.Run(tc.name, func(t *testing.T) {
			out, err := executeAgentCommand(t, tempDir, provider, tc.args...)
			require.NoError(t, err, "out: %s", out)

			var payload map[string]any
			require.NoError(t, json.Unmarshal([]byte(out), &payload))
			assert.Equal(t, tc.tier, payload["recommended_tier"])
			assert.Equal(t, tc.model, payload["recommended_model"])
			assert.Equal(t, tc.source, payload["routing_source"])
			prompt, ok := payload["prompt"].(string)
			require.True(t, ok, "prompt missing: %s", out)
			assert.Contains(t, prompt, tc.routingLine())
			if tc.auditTask != "" {
				assertResolvedRouting2836(ctx, t, provider, tc.auditTask, tc.routingLine())
			}
		})
	}
}

func preSubagentHookPayload2836(t *testing.T, root, sessionID, description, prompt, model string) []byte {
	t.Helper()
	input := map[string]any{"description": description, "prompt": prompt, "subagent_type": "general-purpose"}
	if model != "" {
		input["model"] = model
	}
	raw, err := json.Marshal(map[string]any{
		"session_id":      sessionID,
		"hook_event_name": "PreToolUse",
		"tool_name":       "Agent",
		"tool_input":      input,
		"cwd":             root,
	})
	require.NoError(t, err)
	return raw
}

func TestPreSubagentHook_Issue2836_RespectsModelTierAndHostModelAdvisory(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_test_issue_2836",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := storage.WithSyncCreateForKind(context.Background(), objects.KindAgentTask)
	createObjects2836(ctx, t, fs,
		architectPersona2836(),
		standardBacklogItem2836("BLI-HOOK-2836-001", "Redesign distributed consensus storage layer",
			"Redesign the storage layer to support multi-writer concurrency and prove no data loss under crash injection across multiple packages."),
		architectAgentTask2836("ATK-HOOK-2836-001", "Implement storage layer consensus refactor",
			map[string]any{objects.FieldKeyModelTier: "standard"}),
	)

	t.Run("claude_code_without_host_model_uses_bli_model_tier", func(t *testing.T) {
		payload := preSubagentHookPayload2836(t, root, "sess-2836-01", "Implement BLI", "Implement BLI-HOOK-2836-001", "")
		var outBuf bytes.Buffer
		require.NoError(t, runPreSubagentHookWithDeps(ctx, secCtx, fs, root, "claude_code", bytes.NewReader(payload), &outBuf))

		taskCtx := claudeCodeTaskContext(t, outBuf.Bytes())
		assert.Contains(t, taskCtx, tier2836StandardLine)
		assert.NotContains(t, taskCtx, "tier=heavy")
	})

	t.Run("claude_code_with_explicit_host_model_labels_advisory_and_audits_agent_task", func(t *testing.T) {
		payload := preSubagentHookPayload2836(t, root, "sess-2836-02", "Execute ATK", "Execute ATK-HOOK-2836-001", "haiku")
		var outBuf bytes.Buffer
		require.NoError(t, runPreSubagentHookWithDeps(ctx, secCtx, fs, root, "claude_code", bytes.NewReader(payload), &outBuf))

		expectedLine := "Model Routing (advisory; host dispatch model=haiku): " + strings.TrimPrefix(tier2836StandardLine, "Model Routing: ")
		assert.Contains(t, claudeCodeTaskContext(t, outBuf.Bytes()), expectedLine)
		assertResolvedRouting2836(ctx, t, fs, "ATK-HOOK-2836-001", expectedLine)
	})

	t.Run("explain_reports_routing_metadata_and_host_model", func(t *testing.T) {
		payload := preSubagentHookPayload2836(t, root, "sess-2836-03", "Explain BLI", "Implement BLI-HOOK-2836-001", "sonnet")
		var outBuf bytes.Buffer
		require.NoError(t, runPreSubagentHookExplain(ctx, secCtx, fs, root, "claude_code", bytes.NewReader(payload), &outBuf))

		var explainOut preSubagentExplainOutput
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &explainOut))
		assert.Equal(t, "standard", string(explainOut.RecommendedTier))
		assert.Equal(t, "sonnet", explainOut.RecommendedModel)
		assert.Equal(t, "task_field", string(explainOut.RoutingSource))
		assert.Equal(t, "sonnet", explainOut.HostModel)
	})
}
