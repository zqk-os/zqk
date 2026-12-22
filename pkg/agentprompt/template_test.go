package agentprompt

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestPromptHost_CursorSupport(t *testing.T) {
	t.Parallel()
	assert.Equal(t, HostCursor, NormalizePromptHost("cursor"))
	assert.Equal(t, HostCursor, NormalizePromptHost(" CURSOR "))
	assert.NoError(t, ValidatePromptHost("cursor"))
	assert.Equal(t, HostCursor, ResolvePromptHost("cursor", ""))

	for _, alias := range []string{"grok", "grok-build", "grok_build", " GROK-BUILD "} {
		assert.Equal(t, HostGrokBuild, NormalizePromptHost(alias))
		assert.NoError(t, ValidatePromptHost(alias))
		assert.Equal(t, HostGrokBuild, ResolvePromptHost(alias, ""))
	}

	err := ValidatePromptHost("unknown_host")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cursor")
	assert.Contains(t, err.Error(), "grok_build")
}

func TestLoadActivePromptTemplate_SuccessAndFailClosedBoundaries(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "agentprompt_tpl",
		SeedSchemaPlane: true,
	})
	fs := proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PROMPT-ACTIVE-001",
		objects.FieldKeyKind:          objects.KindPromptTemplate,
		objects.FieldKeyTitle:         "TPM Fan-Out Protocol",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPromptBody:    "Always route subagent launches through pre-subagent hook.",
	}))
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PROMPT-ARCHIVED-001",
		objects.FieldKeyKind:          objects.KindPromptTemplate,
		objects.FieldKeyTitle:         "Archived Protocol",
		objects.FieldKeyStatus:        "archived",
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPromptBody:    "Should never load.",
	}))
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PROMPT-DRAFT-001",
		objects.FieldKeyKind:          objects.KindPromptTemplate,
		objects.FieldKeyTitle:         "Draft Protocol",
		objects.FieldKeyStatus:        "draft",
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPromptBody:    "Unsealed draft.",
	}))
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PROMPT-EMPTY-001",
		objects.FieldKeyKind:          objects.KindPromptTemplate,
		objects.FieldKeyTitle:         "Empty Body",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPromptBody:    "   ",
	}))
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "POL-CODE-NOT-TEMPLATE-001",
		objects.FieldKeyKind:          objects.KindPolicy,
		objects.FieldKeyTitle:         "Not A Template",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	// 1. Active template loads cleanly (including with nil secCtx fallback).
	title, body, err := LoadActivePromptTemplate(ctx, fs, nil, "PROMPT-ACTIVE-001")
	require.NoError(t, err)
	assert.Equal(t, "TPM Fan-Out Protocol", title)
	assert.Equal(t, "Always route subagent launches through pre-subagent hook.", body)

	// 2. Empty and malformed IDs fail closed.
	_, _, err = LoadActivePromptTemplate(ctx, fs, secCtx, "   ")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fail-closed")

	_, _, err = LoadActivePromptTemplate(ctx, fs, secCtx, "../etc/passwd")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "malformed")

	// 3. Nil storage fails closed.
	_, _, err = LoadActivePromptTemplate(ctx, nil, secCtx, "PROMPT-ACTIVE-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "storage unavailable")

	// 4. Missing template fails closed.
	_, _, err = LoadActivePromptTemplate(ctx, fs, secCtx, "PROMPT-DOES-NOT-EXIST")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// 5. Archived and draft templates fail closed.
	_, _, err = LoadActivePromptTemplate(ctx, fs, secCtx, "PROMPT-ARCHIVED-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not active")
	assert.Contains(t, err.Error(), "archived")

	_, _, err = LoadActivePromptTemplate(ctx, fs, secCtx, "PROMPT-DRAFT-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not active")
	assert.Contains(t, err.Error(), "draft")

	// 6. Active template with empty prompt_body fails closed.
	_, _, err = LoadActivePromptTemplate(ctx, fs, secCtx, "PROMPT-EMPTY-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty prompt_body")

	// 7. Non-prompt_template kind fails closed.
	_, _, err = LoadActivePromptTemplate(ctx, fs, secCtx, "POL-CODE-NOT-TEMPLATE-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expected")
}

func TestFormatPromptTemplateSection(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "", FormatPromptTemplateSection("PROMPT-1", "Title", "   "))
	assert.Equal(t, "## Prompt Template: My Title (PROMPT-1)\nHello world\n", FormatPromptTemplateSection("PROMPT-1", "My Title", "Hello world"))
	assert.Equal(t, "## Prompt Template (PROMPT-1)\nHello world\n", FormatPromptTemplateSection("PROMPT-1", "", "Hello world"))
}

func TestBuildTaskPromptWithStats_TemplateCompositionAndStrictTokenBudget(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "agentprompt_tpl_build",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PROMPT-FANOUT-001",
		objects.FieldKeyKind:          objects.KindPromptTemplate,
		objects.FieldKeyTitle:         "Fan-Out Contract",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPromptBody:    "FANOUT_MARKER: Emit SubagentAttributionRecord on every launch.",
	}))
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PROMPT-FANOUT-ARCHIVED",
		objects.FieldKeyKind:          objects.KindPromptTemplate,
		objects.FieldKeyTitle:         "Old Fan-Out",
		objects.FieldKeyStatus:        "archived",
		objects.FieldKeySchemaVersion: "2.0.0",
		objects.FieldKeyPromptBody:    "OLD_MARKER",
	}))

	// 1. Active template composes into prompt with attribution.
	prompt, stats, attrs, err := BuildTaskPromptWithStats(ctx, fs, secCtx, root, TaskPromptOptions{
		TaskTitle:        "Cursor hook parity",
		Host:             HostCursor,
		Scope:            ContextScopeNarrow,
		PromptTemplateID: "PROMPT-FANOUT-001",
	})
	require.NoError(t, err)
	assert.Contains(t, prompt, "## Prompt Template: Fan-Out Contract (PROMPT-FANOUT-001)")
	assert.Contains(t, prompt, "FANOUT_MARKER: Emit SubagentAttributionRecord on every launch.")
	assert.Greater(t, stats.EstimatedTokens, 0)
	var foundAttr bool
	for _, a := range attrs {
		if a.ID == "prompt_template" && a.Included && strings.Contains(a.Source, "PROMPT-FANOUT-001") {
			foundAttr = true
		}
	}
	assert.True(t, foundAttr, "expected prompt_template block attribution")

	// 2. Missing template fails closed.
	_, _, _, err = BuildTaskPromptWithStats(ctx, fs, secCtx, root, TaskPromptOptions{
		TaskTitle:        "Cursor hook parity",
		Host:             HostCursor,
		PromptTemplateID: "PROMPT-MISSING-999",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// 3. Archived template fails closed.
	_, _, _, err = BuildTaskPromptWithStats(ctx, fs, secCtx, root, TaskPromptOptions{
		TaskTitle:        "Cursor hook parity",
		Host:             HostCursor,
		PromptTemplateID: "PROMPT-FANOUT-ARCHIVED",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not active")

	// 4. StrictTokenBudget overflow fails closed.
	_, _, _, err = BuildTaskPromptWithStats(ctx, fs, secCtx, root, TaskPromptOptions{
		TaskTitle:         "Cursor hook parity",
		Host:              HostCursor,
		PromptTemplateID:  "PROMPT-FANOUT-001",
		TokenBudget:       5,
		StrictTokenBudget: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "token budget overflow")
}
