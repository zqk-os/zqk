package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/acronyms"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestPrepareContext_InjectsGlossaryDefinitions_GH3699(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := pkgctx.WithPromoteOnCreate(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()

	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "VOC-KERNEL-ACRONYMS",
		objects.FieldKeyKind:          "vocabulary_scheme",
		objects.FieldKeyTitle:         "Kernel Acronyms",
		objects.FieldKeyStatus:        "active",
		"context_scope":               "operational",
		"purpose":                     "mixed",
		"summary":                     "Acronyms.",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "VOC-KERNEL-ARCHITECTURE",
		objects.FieldKeyKind:          "vocabulary_scheme",
		objects.FieldKeyTitle:         "Kernel Architecture",
		objects.FieldKeyStatus:        "active",
		"context_scope":               "operational",
		"purpose":                     "mixed",
		"summary":                     "Architecture.",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))

	cefAcr := acronyms.Acronym{
		Code:       "CEF",
		FullName:   "Community Evaluation Framework",
		SchemeRef:  "VOC-KERNEL-ACRONYMS",
		Category:   "evaluation",
		Definition: "Quality scorecard and Diamond Scale rubric.",
		Context:    "operational",
	}.ToGlossaryTerm()
	require.NoError(t, provider.Create(ctx, secCtx, cefAcr))

	cefArch := acronyms.Acronym{
		Code:       "CEF",
		FullName:   "Capability Enforcement Fence",
		SchemeRef:  "VOC-KERNEL-ARCHITECTURE",
		Category:   "architecture",
		Definition: "Architecture-plane homonym for CEF.",
		Context:    "operational",
	}.ToGlossaryTerm()
	cefArch["id"] = "GLS-ARCH-CEF"
	require.NoError(t, provider.Create(ctx, secCtx, cefArch))

	unused := acronyms.Acronym{
		Code:       "XYZZY",
		FullName:   "Unreferenced Term",
		SchemeRef:  "VOC-KERNEL-ACRONYMS",
		Category:   "misc",
		Definition: "Should not be injected when unused.",
		Context:    "operational",
	}.ToGlossaryTerm()
	require.NoError(t, provider.Create(ctx, secCtx, unused))

	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PER-GLOSSARY-ENG",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "Glossary Engineer",
		objects.FieldKeyRole:          "software_engineer",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeyDescription:   "Implements features.",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))

	const reqID = "REQ-GLOSSARY-3699"
	const bliID = "BLI-GLOSSARY-3699"
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            reqID,
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Enforce CEF scoring",
		objects.FieldKeyStatus:        objects.ObjectStatusProposed,
		objects.FieldKeyDescription:   "Apply CEF rubric during evaluation.",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              bliID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Wire CEF evaluator",
		objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
		objects.FieldKeyDescription:     "Implement evaluator hook.",
		objects.FieldKeyRequirementRefs: []any{reqID},
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
	}))

	outJSON, err := executeAgentCommand(t, tempDir, provider, "prepare-context", bliID, "--persona-ref", "PER-GLOSSARY-ENG", "--format", "json")
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(outJSON), &payload))
	prompt, _ := payload["prompt"].(string)
	assert.Contains(t, prompt, "## Glossary Definitions")
	assert.Contains(t, prompt, "Community Evaluation Framework")
	assert.Contains(t, prompt, "Capability Enforcement Fence")
	assert.NotContains(t, prompt, "XYZZY")
}
