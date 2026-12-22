package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type promptTemplateMockStorage struct {
	objs []map[string]any
	err  error
}

func (m *promptTemplateMockStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ any) (any, error) {
	if m.err != nil {
		return nil, m.err
	}
	return map[string]any{"objects": m.objs}, nil
}

func (m *promptTemplateMockStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return nil
}

func (m *promptTemplateMockStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	for _, obj := range m.objs {
		if objects.GetString(obj, objects.FieldKeyID) == id {
			return obj, nil
		}
	}
	return nil, errors.New("not found")
}

func extractPromptMessageText(t *testing.T, res any) string {
	t.Helper()
	got, ok := res.(PromptGetResult)
	require.True(t, ok, "expected PromptGetResult, got %T", res)
	require.NotEmpty(t, got.Messages)
	return got.Messages[0].Content
}

func TestMCPPrompts_CanonicalBootAndFanoutFromSeedFiles(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	server := NewServer()
	server.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: repoRoot}
	server.RegisterPrompt("welcome", "Welcome prompt", nil)

	ctx := context.Background()
	listRaw, err := server.handlePromptsList(ctx, "prompts/list", nil)
	require.NoError(t, err)

	listMap, ok := listRaw.(map[string]any)
	require.True(t, ok)
	prompts, ok := listMap["prompts"].([]Prompt)
	require.True(t, ok)

	byName := make(map[string]Prompt, len(prompts))
	for _, p := range prompts {
		byName[p.Name] = p
	}
	assert.Contains(t, byName, "welcome")
	assert.Contains(t, byName, PromptIDBootTPMOrchestrator)
	assert.Contains(t, byName, PromptIDFanoutSubagentWorker)

	for _, id := range []string{PromptIDBootTPMOrchestrator, PromptIDFanoutSubagentWorker} {
		payload, marshalErr := json.Marshal(PromptGetParams{Name: id})
		require.NoError(t, marshalErr)
		got, getErr := server.handlePromptsGet(ctx, "prompts/get", payload)
		require.NoError(t, getErr)
		text := extractPromptMessageText(t, got)
		assert.Contains(t, text, "agent hook pre-subagent")
		assert.Contains(t, text, "--max-tokens")
	}
}

func TestMCPPrompts_CASPromptTemplatesOverrideAndFilter(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	mockStorage := &promptTemplateMockStorage{
		objs: []map[string]any{
			{
				objects.FieldKeyKind:       objects.KindPromptTemplate,
				objects.FieldKeyID:         PromptIDBootTPMOrchestrator,
				objects.FieldKeyTitle:      "Custom CAS TPM Boot",
				objects.FieldKeyStatus:     objects.ObjectStatusActive,
				objects.FieldKeyPromptBody: "CAS boot contract for {{.plan_id}} with {{worker}}",
			},
			{
				objects.FieldKeyKind:        objects.KindPromptTemplate,
				objects.FieldKeyID:          "PROMPT-CUSTOM-DESC-ONLY",
				objects.FieldKeyDescription: "Description fallback",
				objects.FieldKeyStatus:      objects.ObjectStatusActive,
				objects.FieldKeyPromptBody:  "Custom desc prompt body",
			},
			{
				objects.FieldKeyKind:       objects.KindPromptTemplate,
				objects.FieldKeyID:         "PROMPT-CUSTOM-ID-ONLY",
				objects.FieldKeyStatus:     objects.ObjectStatusActive,
				objects.FieldKeyPromptBody: "ID fallback body",
			},
			{
				objects.FieldKeyKind:       objects.KindPromptTemplate,
				objects.FieldKeyID:         "PROMPT-ARCHIVED-SKIP",
				objects.FieldKeyTitle:      "Archived",
				objects.FieldKeyStatus:     "archived",
				objects.FieldKeyPromptBody: "Should not appear",
			},
			{
				objects.FieldKeyKind:       objects.KindPromptTemplate,
				objects.FieldKeyID:         "PROMPT-DEPRECATED-SKIP",
				objects.FieldKeyTitle:      "Deprecated",
				objects.FieldKeyStatus:     "deprecated",
				objects.FieldKeyPromptBody: "Should not appear",
			},
			{
				objects.FieldKeyKind:       objects.KindPromptTemplate,
				objects.FieldKeyID:         "PROMPT-EMPTY-BODY",
				objects.FieldKeyTitle:      "Empty",
				objects.FieldKeyStatus:     objects.ObjectStatusActive,
				objects.FieldKeyPromptBody: "   ",
			},
		},
	}

	server := NewServer()
	server.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: repoRoot}
	server.SetStorageProvider(mockStorage)
	server.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	// Also pre-register the prompt name to verify merge deduplication and default-branch CAS resolution.
	server.RegisterPrompt(PromptIDBootTPMOrchestrator, "Stub description", nil)

	ctx := context.Background()
	listRaw, err := server.handlePromptsList(ctx, "prompts/list", nil)
	require.NoError(t, err)
	prompts := listRaw.(map[string]any)["prompts"].([]Prompt)

	byName := make(map[string]Prompt, len(prompts))
	for _, p := range prompts {
		byName[p.Name] = p
	}
	assert.Equal(t, "Custom CAS TPM Boot", byName[PromptIDBootTPMOrchestrator].Description)
	assert.Equal(t, "Description fallback", byName["PROMPT-CUSTOM-DESC-ONLY"].Description)
	assert.Equal(t, "PROMPT-CUSTOM-ID-ONLY", byName["PROMPT-CUSTOM-ID-ONLY"].Description)
	assert.Contains(t, byName, PromptIDFanoutSubagentWorker)
	assert.NotContains(t, byName, "PROMPT-ARCHIVED-SKIP")
	assert.NotContains(t, byName, "PROMPT-DEPRECATED-SKIP")
	assert.NotContains(t, byName, "PROMPT-EMPTY-BODY")

	// Verify prompts/get resolves CAS body + interpolates arguments even when pre-registered.
	payload, err := json.Marshal(PromptGetParams{
		Name: PromptIDBootTPMOrchestrator,
		Arguments: map[string]any{
			"plan_id": "PRI-123",
			"worker":  "craftsman-1",
		},
	})
	require.NoError(t, err)
	got, err := server.handlePromptsGet(ctx, "prompts/get", payload)
	require.NoError(t, err)
	assert.Equal(t, "CAS boot contract for PRI-123 with craftsman-1", extractPromptMessageText(t, got))

	// Archived prompt is not resolvable.
	archivedPayload, err := json.Marshal(PromptGetParams{Name: "PROMPT-ARCHIVED-SKIP"})
	require.NoError(t, err)
	_, err = server.handlePromptsGet(ctx, "prompts/get", archivedPayload)
	require.Error(t, err)
}

func TestMCPPrompts_EdgeCasesAndFailOpen(t *testing.T) {
	t.Run("storage error fails open without crashing", func(t *testing.T) {
		server := NewServer()
		server.SetStorageProvider(&promptTemplateMockStorage{err: errors.New("storage unavailable")})

		listRaw, err := server.handlePromptsList(nilContext, "prompts/list", nil)
		require.NoError(t, err)
		prompts := listRaw.(map[string]any)["prompts"].([]Prompt)
		assert.Empty(t, prompts)

		_, ok := server.resolveCASPromptTemplate(nilContext, "")
		assert.False(t, ok)
		_, ok = server.resolveCASPromptTemplate(nilContext, "PROMPT-DOES-NOT-EXIST")
		assert.False(t, ok)
	})

	t.Run("invalid and inactive seed files are skipped gracefully", func(t *testing.T) {
		tmpDir := t.TempDir()
		seedDir := filepath.Join(tmpDir, "scripts", "default_prompt_templates")
		require.NoError(t, fileutil.MkdirAll(seedDir, paths.DirPerm755))

		// Malformed YAML for boot template
		require.NoError(t, fileutil.WriteFile(
			filepath.Join(seedDir, "prompt_boot_tpm_orchestrator.yaml"),
			[]byte(":::invalid-yaml\n\t["),
			paths.FilePerm644,
		))
		// Valid YAML with omitted ID (falls back to canonical seed ID)
		require.NoError(t, fileutil.WriteFile(
			filepath.Join(seedDir, "prompt_fanout_subagent_worker.yaml"),
			[]byte("title: Minimal Worker\nstatus: active\nprompt_body: \"Worker body\"\n"),
			paths.FilePerm644,
		))

		server := NewServer()
		server.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: tmpDir}
		prompts := server.listCASPromptTemplates(context.Background())
		require.Len(t, prompts, 1)
		assert.Equal(t, PromptIDFanoutSubagentWorker, prompts[0].Name)

		// Archived seed file is skipped
		require.NoError(t, fileutil.WriteFile(
			filepath.Join(seedDir, "prompt_fanout_subagent_worker.yaml"),
			[]byte("id: PROMPT-FANOUT-SUBAGENT-WORKER\nstatus: retired\nprompt_body: \"Retired\"\n"),
			paths.FilePerm644,
		))
		assert.Empty(t, server.listCASPromptTemplates(context.Background()))
	})
}
