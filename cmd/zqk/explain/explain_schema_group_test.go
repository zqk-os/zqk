package explain

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/acronyms"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func seedCEFHomonyms(t *testing.T, proj testkit.IsolatedTempProject) {
	t.Helper()
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := t.Context()

	for _, scheme := range []map[string]any{
		{
			"id": acronyms.KernelAcronymsSchemeID, "kind": "vocabulary_scheme",
			"title": "Kernel Acronym & Jargon Taxonomy", "status": "active",
			"context_scope": "operational", "purpose": "mixed",
			"summary": "Acronyms.", "namespace_id": "zqk:kernel",
			"schema_version": "2.0.0", "source_type": "internal",
		},
		{
			"id": "VOC-KERNEL-ARCHITECTURE", "kind": "vocabulary_scheme",
			"title": "Kernel Architecture & Object Kinds Taxonomy", "status": "active",
			"context_scope": "operational", "purpose": "mixed",
			"summary": "Architecture.", "namespace_id": "zqk:kernel",
			"schema_version": "2.0.0", "source_type": "internal",
		},
	} {
		require.NoError(t, proj.FileStorage.Create(ctx, secCtx, scheme))
	}

	acr := acronyms.Acronym{
		Code: "CEF", FullName: "Community Evaluation Framework",
		SchemeRef: acronyms.KernelAcronymsSchemeID, Category: "evaluation",
		Definition: "Quality scorecard and Diamond Scale rubric.", Context: "operational",
	}
	arch := acronyms.Acronym{
		Code: "CEF", FullName: "Capability Enforcement Fence",
		SchemeRef: "VOC-KERNEL-ARCHITECTURE", Category: "architecture",
		Definition: "Architecture-plane homonym for CEF.", Context: "operational",
	}
	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, acr.ToGlossaryTerm()))
	archObj := arch.ToGlossaryTerm()
	archObj["id"] = "GLS-ARCH-CEF"
	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, archObj))
}

// TestExplainCmd_SchemaGroupedListFilter_CEFHomonyms proves CRIT-1797562055343463000-f8dc863b.
func TestExplainCmd_SchemaGroupedListFilter_CEFHomonyms(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	seedCEFHomonyms(t, proj)

	// 1) list verb → schema-grouped output across schemes
	var listBuf bytes.Buffer
	listCmd := NewExplainCmd()
	baseCtx := pkgctx.WithCommandOutputWriter(context.Background(), &listBuf)
	baseCtx = pkgctx.WithSecurityContext(baseCtx, pkgctx.NewSystemSecurityContext())
	listCmd.SetContext(cli.WithStorageProvider(baseCtx, proj.FileStorage))
	initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, ".")
	cctx, err := cli.GetContextFromCommand(listCmd, initCtx)
	require.NoError(t, err)
	cctx.ProjectRoot = proj.Root
	cli.SetContext(listCmd, cctx)
	listCmd.SetArgs([]string{"list"})
	require.NoError(t, listCmd.Execute())
	listOut := listBuf.String()
	assert.Contains(t, listOut, "VOC-KERNEL-ACRONYMS")
	assert.Contains(t, listOut, "VOC-KERNEL-ARCHITECTURE")
	assert.Contains(t, listOut, "Community Evaluation Framework")
	assert.Contains(t, listOut, "Capability Enforcement Fence")

	// 2) filter verb + --scheme → single-scheme grouped section
	var filterBuf bytes.Buffer
	filterCmd := NewExplainCmd()
	filterCtx := pkgctx.WithCommandOutputWriter(context.Background(), &filterBuf)
	filterCtx = pkgctx.WithSecurityContext(filterCtx, pkgctx.NewSystemSecurityContext())
	filterCmd.SetContext(cli.WithStorageProvider(filterCtx, proj.FileStorage))
	cli.SetContext(filterCmd, cctx)
	filterCmd.SetArgs([]string{"filter", "--scheme", "VOC-KERNEL-ARCHITECTURE"})
	require.NoError(t, filterCmd.Execute())
	filterOut := filterBuf.String()
	assert.Contains(t, filterOut, "VOC-KERNEL-ARCHITECTURE")
	assert.Contains(t, filterOut, "Capability Enforcement Fence")
	assert.NotContains(t, filterOut, "Community Evaluation Framework")

	// 3) --scheme alone (no verb) also schema-grouped
	var schemeBuf bytes.Buffer
	schemeCmd := NewExplainCmd()
	schemeCtx := pkgctx.WithCommandOutputWriter(context.Background(), &schemeBuf)
	schemeCtx = pkgctx.WithSecurityContext(schemeCtx, pkgctx.NewSystemSecurityContext())
	schemeCmd.SetContext(cli.WithStorageProvider(schemeCtx, proj.FileStorage))
	cli.SetContext(schemeCmd, cctx)
	schemeCmd.SetArgs([]string{"--scheme", acronyms.KernelAcronymsSchemeID})
	require.NoError(t, schemeCmd.Execute())
	schemeOut := schemeBuf.String()
	assert.Contains(t, schemeOut, "VOC-KERNEL-ACRONYMS")
	assert.Contains(t, schemeOut, "Community Evaluation Framework")

	// 4) CEF lookup disambiguates homonyms across schemes
	var cefBuf bytes.Buffer
	cefCmd := NewExplainCmd()
	cefCtx := pkgctx.WithCommandOutputWriter(context.Background(), &cefBuf)
	cefCtx = pkgctx.WithSecurityContext(cefCtx, pkgctx.NewSystemSecurityContext())
	cefCmd.SetContext(cli.WithStorageProvider(cefCtx, proj.FileStorage))
	cli.SetContext(cefCmd, cctx)
	cefCmd.SetArgs([]string{"CEF"})
	require.NoError(t, cefCmd.Execute())
	cefOut := cefBuf.String()
	assert.True(t,
		strings.Contains(cefOut, "Community Evaluation Framework") &&
			strings.Contains(cefOut, "Capability Enforcement Fence") &&
			strings.Contains(cefOut, "VOC-KERNEL-ACRONYMS") &&
			strings.Contains(cefOut, "VOC-KERNEL-ARCHITECTURE"),
		"CEF homonym lookup must surface both scheme-scoped meanings; got:\n%s", cefOut)
}

// TestExplainCmd_SameSchemePolysemousSenses_GH3696 proves zqk explain surfaces all
// senses of a polysemous glossary term even within the same vocabulary scheme.
func TestExplainCmd_SameSchemePolysemousSenses_GH3696(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := t.Context()

	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, map[string]any{
		"id": acronyms.KernelAcronymsSchemeID, "kind": "vocabulary_scheme",
		"title": "Kernel Acronym & Jargon Taxonomy", "status": "active",
		"context_scope": "operational", "purpose": "mixed",
		"summary": "Acronyms.", "namespace_id": "zqk:kernel",
		"schema_version": "2.0.0", "source_type": "internal",
	}))

	s1 := acronyms.Acronym{
		Code: "PORT", FullName: "Network Port",
		SchemeRef: acronyms.KernelAcronymsSchemeID, Category: "net",
		Definition: "TCP/UDP listener port.", Context: "operational",
	}.ToGlossaryTerm()
	s1["id"] = "GLS-PORT-NET"

	s2 := acronyms.Acronym{
		Code: "PORT", FullName: "Hexagonal Port",
		SchemeRef: acronyms.KernelAcronymsSchemeID, Category: "arch",
		Definition: "Interface boundary in hexagonal architecture.", Context: "operational",
	}.ToGlossaryTerm()
	s2["id"] = "GLS-PORT-ARCH"

	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, s1))
	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, s2))

	var textBuf bytes.Buffer
	textCmd := NewExplainCmd()
	textCtx := pkgctx.WithCommandOutputWriter(context.Background(), &textBuf)
	textCtx = pkgctx.WithSecurityContext(textCtx, secCtx)
	textCmd.SetContext(cli.WithStorageProvider(textCtx, proj.FileStorage))
	initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, ".")
	cctx, err := cli.GetContextFromCommand(textCmd, initCtx)
	require.NoError(t, err)
	cctx.ProjectRoot = proj.Root
	cli.SetContext(textCmd, cctx)
	textCmd.SetArgs([]string{"PORT"})
	require.NoError(t, textCmd.Execute())

	textOut := textBuf.String()
	assert.Contains(t, textOut, "GLS-PORT-NET")
	assert.Contains(t, textOut, "GLS-PORT-ARCH")
	assert.Contains(t, textOut, "Network Port")
	assert.Contains(t, textOut, "Hexagonal Port")

	var jsonBuf bytes.Buffer
	jsonCmd := NewExplainCmd()
	jsonCtx := pkgctx.WithCommandOutputWriter(context.Background(), &jsonBuf)
	jsonCtx = pkgctx.WithSecurityContext(jsonCtx, secCtx)
	jsonCmd.SetContext(cli.WithStorageProvider(jsonCtx, proj.FileStorage))
	cli.SetContext(jsonCmd, cctx)
	jsonCmd.SetArgs([]string{"PORT", "--format", "json"})
	require.NoError(t, jsonCmd.Execute())

	jsonOut := jsonBuf.String()
	assert.Contains(t, jsonOut, "GLS-PORT-NET")
	assert.Contains(t, jsonOut, "GLS-PORT-ARCH")
}
