package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubExecuteMCPExecutor struct {
	workDir string
}

func (s *stubExecuteMCPExecutor) GetTools(_ context.Context) ([]llm.ToolDefinition, error) {
	return []llm.ToolDefinition{
		{
			Name:        "zqk_write_file",
			Description: "Write a file to the workspace.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string"},
					"content": map[string]any{"type": "string"},
				},
				"required": []string{"path", "content"},
			},
		},
	}, nil
}

func (s *stubExecuteMCPExecutor) ExecuteToolCall(_ context.Context, call llm.ToolCall) (string, error) {
	if call.Name == "zqk_write_file" {
		var args struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			return "", err
		}
		target := filepath.Join(s.workDir, args.Path)
		if err := fileutil.WriteSecureFile(target, []byte(args.Content)); err != nil {
			return "", err
		}
		return fmt.Sprintf("wrote %s", args.Path), nil
	}
	return "ok", nil
}

func (s *stubExecuteMCPExecutor) Close() error { return nil }

func withStubExecuteMCPExecutor(t *testing.T, workDir string) {
	t.Helper()
	orig := newExecuteMCPExecutor
	newExecuteMCPExecutor = func(_ context.Context, _, _ string) (swarm.Executor, error) {
		return &stubExecuteMCPExecutor{workDir: workDir}, nil
	}
	t.Cleanup(func() {
		newExecuteMCPExecutor = orig
	})
}

func TestExecuteCmd_SuccessTransitionsTaskAndRecordsUsage(t *testing.T) {
	var turns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		turn := turns.Add(1)
		if turn == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": "",
							"tool_calls": []map[string]any{
								{
									"id":   "call_1",
									"type": "function",
									"function": map[string]any{
										"name":      "zqk_write_file",
										"arguments": `{"path":"pong.txt","content":"PONG"}`,
									},
								},
							},
						},
					},
				},
				"usage": map[string]any{
					"prompt_tokens":     110,
					"completion_tokens": 25,
					"total_tokens":      135,
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": "Created pong.txt containing PONG.",
					},
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     140,
				"completion_tokens": 12,
				"total_tokens":      152,
			},
		})
	}))
	t.Cleanup(srv.Close)

	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", srv.URL+"/v1")
	t.Setenv("LLM_API_KEY", "dummy")
	t.Setenv("LLM_CHAT_MODEL", "qwen3.8:latest")

	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()
	withStubExecuteMCPExecutor(t, tempDir)

	ctx := storage.WithSyncCreateForKind(pkgctx.NewSystemContext(), objects.KindAgentTask)
	ctx = storage.WithSkipWriteBehind(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()

	taskID := "ATK-EXEC-SUCCESS-1528"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Create pong file",
		objects.FieldKeyDescription:        "Create pong.txt containing PONG",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		objects.FieldKeyEstimatedEffort:    "15m",
	}
	storage.CreateCASVisible(t, provider, ctx, secCtx, task, objects.ObjectStatusOriginated)

	out, err := executeAgentCommand(t, tempDir, provider,
		"execute", "--task-id", taskID, "--prompt", "Create pong.txt containing PONG", "--timeout", "30s",
	)
	require.NoError(t, err)
	assert.Contains(t, out, "Created pong.txt containing PONG.")

	// File was written.
	pongBytes, err := fileutil.ReadFile(filepath.Join(tempDir, "pong.txt"))
	require.NoError(t, err)
	assert.Equal(t, "PONG", string(pongBytes))

	// Task status transitioned out of originated -> pending_verification.
	bypassCtx := pkgctx.WithBypassCache(pkgctx.NewSystemContext())
	updated, err := provider.Read(bypassCtx, secCtx, taskID)
	require.NoError(t, err)
	assert.NotEqual(t, objects.ObjectStatusOriginated, updated[objects.FieldKeyStatus])
	assert.Equal(t, objects.ObjectStatusPendingVerification, updated[objects.FieldKeyStatus])

	// Usage record was persisted under .zqk/state/llm_usage.jsonl.
	records, err := swarm.ReadUsageRecords(tempDir)
	require.NoError(t, err)
	require.Len(t, records, 1)
	rec := records[0]
	assert.Equal(t, taskID, rec.TaskID)
	assert.Equal(t, "openai", rec.Provider)
	assert.Equal(t, "qwen3.8:latest", rec.Model)
	assert.Equal(t, 250, rec.PromptTokens)
	assert.Equal(t, 37, rec.CompletionTokens)
	assert.Equal(t, 287, rec.TotalTokens)
	assert.Equal(t, 0.0, rec.CostUSD)
	assert.Equal(t, "success", rec.Status)
	assert.NotEmpty(t, rec.Timestamp)
}

func TestExecuteCmd_SuccessWithOmittedUsageStillRecordsZeroTokens(t *testing.T) {
	var turns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if turns.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": "",
							"tool_calls": []map[string]any{
								{
									"id":   "call_1",
									"type": "function",
									"function": map[string]any{
										"name":      "zqk_write_file",
										"arguments": `{"path":"pong.txt","content":"PONG"}`,
									},
								},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": "Done.",
					},
				},
			},
		})
	}))
	t.Cleanup(srv.Close)

	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", srv.URL+"/v1")
	t.Setenv("LLM_API_KEY", "dummy")
	t.Setenv("LLM_CHAT_MODEL", "local-no-usage-model")

	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()
	withStubExecuteMCPExecutor(t, tempDir)

	_, err := executeAgentCommand(t, tempDir, provider,
		"execute", "--task-id", "ATK-NO-USAGE-1528", "--prompt", "Create pong.txt", "--timeout", "30s",
	)
	require.NoError(t, err)

	raw, err := fileutil.ReadFile(paths.LLMUsageLedgerPath(tempDir))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"provider":"openai"`)
	assert.Contains(t, string(raw), `"model":"local-no-usage-model"`)
	assert.Contains(t, string(raw), `"prompt_tokens":0`)
	assert.Contains(t, string(raw), `"completion_tokens":0`)
	assert.Contains(t, string(raw), `"total_tokens":0`)
	assert.Contains(t, string(raw), `"cost_usd":0`)
}

func TestExecuteCmd_ClosedPortSurfacesEndpointErrorAndFailsTask(t *testing.T) {
	closedPort := allocateClosedLocalPort(t)
	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", fmt.Sprintf("http://127.0.0.1:%d/v1", closedPort))
	t.Setenv("LLM_API_KEY", "dummy")
	t.Setenv("LLM_CHAT_MODEL", "qwen3.8:latest")

	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()
	withStubExecuteMCPExecutor(t, tempDir)

	ctx := storage.WithSyncCreateForKind(pkgctx.NewSystemContext(), objects.KindAgentTask)
	ctx = storage.WithSkipWriteBehind(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()

	taskID := "ATK-CLOSED-PORT-1528"
	task := map[string]any{
		objects.FieldKeyID:                 taskID,
		objects.FieldKeyKind:               objects.KindAgentTask,
		objects.FieldKeyTitle:              "Closed port execute probe",
		objects.FieldKeyDescription:        "Create pong.txt containing PONG",
		objects.FieldKeyStatus:             objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion:      objects.DefaultSchemaVersion,
		objects.FieldKeyAssigneePersonaRef: objects.ConstPersonaDefaultOperator,
		objects.FieldKeyEstimatedEffort:    "15m",
	}
	storage.CreateCASVisible(t, provider, ctx, secCtx, task, objects.ObjectStatusOriginated)

	_, err := executeAgentCommand(t, tempDir, provider,
		"execute", "--task-id", taskID, "--prompt", "Create pong.txt containing PONG", "--timeout", "30s",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection refused")
	assert.NotContains(t, err.Error(), "required mutation tool evidence not met")

	// Task status must transition to error (canonical halted failure status in agent_task_lifecycle.yaml; never remain originated or become implemented).
	bypassCtx := pkgctx.WithBypassCache(pkgctx.NewSystemContext())
	updated, err := provider.Read(bypassCtx, secCtx, taskID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusError, updated[objects.FieldKeyStatus])

	// Failed run must still be recorded in the usage ledger.
	records, err := swarm.ReadUsageRecords(tempDir)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, taskID, records[0].TaskID)
	assert.Equal(t, "openai", records[0].Provider)
	assert.Equal(t, "qwen3.8:latest", records[0].Model)
	assert.Equal(t, objects.ObjectStatusFailed, records[0].Status)
	assert.Contains(t, records[0].Error, "connection refused")
}

func TestAgentTaskTransitionSteps(t *testing.T) {
	t.Parallel()

	assert.Equal(t,
		[]string{objects.ObjectStatusProposed, objects.ObjectStatusApproved, objects.ObjectStatusInProgress},
		agentTaskTransitionSteps(objects.ObjectStatusOriginated, objects.ObjectStatusInProgress),
	)
	assert.Equal(t,
		[]string{objects.ObjectStatusPendingVerification},
		agentTaskTransitionSteps(objects.ObjectStatusInProgress, objects.ObjectStatusPendingVerification),
	)
	assert.Equal(t,
		[]string{objects.ObjectStatusProposed, objects.ObjectStatusApproved, objects.ObjectStatusInProgress, objects.ObjectStatusPendingVerification},
		agentTaskTransitionSteps(objects.ObjectStatusOriginated, objects.ObjectStatusPendingVerification),
	)
	assert.Equal(t,
		[]string{objects.ObjectStatusError},
		agentTaskTransitionSteps(objects.ObjectStatusOriginated, objects.ObjectStatusError),
	)
	assert.Nil(t, agentTaskTransitionSteps(objects.ObjectStatusPendingVerification, objects.ObjectStatusPendingVerification))
}

// TestExecuteCmd_SuccessTransitionsUnassignedOriginatedTaskWithoutOrchAlpha reproduces GH#1491:
// a freshly initialized project seeds PER-DEFAULT-OPERATOR / PER-DEFAULT-AGENT (not PER-ORCH-ALPHA),
// and `zqk new object agent_task --cas` creates an originated task without assignee_persona_ref or
// claimed_by. Successful `zqk agent execute --task-id <id> --prompt ...` must walk valid lifecycle
// transitions to pending_verification instead of silently failing reference/occupancy validation.
func TestExecuteCmd_SuccessTransitionsUnassignedOriginatedTaskWithoutOrchAlpha(t *testing.T) {
	var turns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if turns.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"content": "",
							"tool_calls": []map[string]any{
								{
									"id":   "call_1",
									"type": "function",
									"function": map[string]any{
										"name":      "zqk_write_file",
										"arguments": `{"path":"pong.txt","content":"PONG"}`,
									},
								},
							},
						},
					},
				},
				"usage": map[string]any{
					"prompt_tokens":     80,
					"completion_tokens": 15,
					"total_tokens":      95,
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]any{
						"content": "Created pong.txt containing PONG.",
					},
				},
			},
		})
	}))
	t.Cleanup(srv.Close)

	t.Setenv("LLM_PROVIDER", "openai")
	t.Setenv("LLM_BASE_URL", srv.URL+"/v1")
	t.Setenv("LLM_API_KEY", "dummy")
	t.Setenv("LLM_CHAT_MODEL", "qwen3.8:latest")

	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()
	withStubExecuteMCPExecutor(t, tempDir)

	ctx := storage.WithSyncCreateForKind(pkgctx.NewSystemContext(), objects.KindAgentTask)
	ctx = storage.WithSkipWriteBehind(ctx)
	secCtx := pkgctx.NewSystemSecurityContext()

	// Verify PER-ORCH-ALPHA does not exist in this fresh project fixture (matching `zqk system init`).
	_, orchErr := provider.Read(ctx, secCtx, objects.ConstPersonaOrchestratorAlpha)
	require.Error(t, orchErr, "fixture must not have PER-ORCH-ALPHA to reproduce fresh init")

	// Mint an originated agent_task without assignee_persona_ref or claimed_by (matching `zqk new object agent_task --cas`).
	taskID := "ATK-UNASSIGNED-1491"
	task := map[string]any{
		objects.FieldKeyID:              taskID,
		objects.FieldKeyKind:            objects.KindAgentTask,
		objects.FieldKeyTitle:           "Local write probe",
		objects.FieldKeyDescription:     "Create pong.txt containing PONG",
		objects.FieldKeyStatus:          objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyEstimatedEffort: "2h",
	}
	storage.CreateCASVisible(t, provider, ctx, secCtx, task, objects.ObjectStatusOriginated)

	out, err := executeAgentCommand(t, tempDir, provider,
		"execute", "--task-id", taskID, "--prompt", "Create pong.txt containing PONG", "--timeout", "30s",
	)
	require.NoError(t, err)
	assert.Contains(t, out, "Created pong.txt containing PONG.")

	bypassCtx := pkgctx.WithBypassCache(pkgctx.NewSystemContext())
	updated, err := provider.Read(bypassCtx, secCtx, taskID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusPendingVerification, updated[objects.FieldKeyStatus])
	assert.NotEmpty(t, updated[objects.FieldKeyClaimedBy])
	assignee := objects.GetString(updated, objects.FieldKeyAssigneePersonaRef)
	assert.NotEmpty(t, assignee)
	assert.NotEqual(t, objects.ConstPersonaOrchestratorAlpha, assignee)
	_, assigneeErr := provider.Read(bypassCtx, secCtx, assignee)
	require.NoError(t, assigneeErr, "fallback assignee_persona_ref must reference an existing persona")
}
