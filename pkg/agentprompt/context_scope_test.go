package agentprompt

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestContextScopeParsingAndValidation(t *testing.T) {
	t.Parallel()

	s, ok := ParseContextScope("")
	assert.True(t, ok)
	assert.Equal(t, ContextScopeStandard, s)

	for _, tc := range []struct {
		raw  string
		want ContextScope
	}{
		{"narrow", ContextScopeNarrow},
		{"  NARROW  ", ContextScopeNarrow},
		{"standard", ContextScopeStandard},
		{"broad", ContextScopeBroad},
		{"Broad", ContextScopeBroad},
	} {
		got, ok := ParseContextScope(tc.raw)
		assert.True(t, ok, "raw=%q", tc.raw)
		assert.Equal(t, tc.want, got, "raw=%q", tc.raw)
		assert.NoError(t, ValidateContextScope(tc.raw))
	}

	_, ok = ParseContextScope("mega")
	assert.False(t, ok)
	assert.Equal(t, ContextScopeStandard, NormalizeContextScope("mega"))
	err := ValidateContextScope("mega")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --scope")
}

func TestComputeContextHashDeterminismAndMarkers(t *testing.T) {
	t.Parallel()

	inA := ContextHashInput{
		TaskID:           "BLI-1449",
		TaskTitle:        "Universal prepare-context",
		Scope:            ContextScopeStandard,
		PersonaID:        "PER-COMMUNITY-SOFTWARE-ENGINEER",
		TargetAgent:      "general-purpose",
		Host:             HostClaudeCode,
		WorkClass:        WorkClassCoding,
		RecommendedTier:  "standard",
		RecommendedModel: "sonnet",
		PolicyIDs:        []string{"POL-B", "POL-A", "POL-B"},
	}
	inB := inA
	inB.PolicyIDs = []string{"POL-A", "POL-B"}

	hA := ComputeContextHash(inA)
	hB := ComputeContextHash(inB)
	assert.Len(t, hA, 12)
	assert.Equal(t, hA, hB, "hash must be deterministic and order/duplicate independent for policies")

	inC := inA
	inC.Scope = ContextScopeBroad
	hC := ComputeContextHash(inC)
	assert.NotEqual(t, hA, hC, "changing scope must change context hash")

	samplePrompt := "# Orchestration Context\nzqk_context_hash: " + hA + "\nScope: standard\n"
	assert.Equal(t, hA, ExtractContextHash(samplePrompt))
	assert.True(t, HasPreparedContextMarker(samplePrompt))
	assert.True(t, HasPreparedContextMarker("custom header\nzqk_context_hash: "+hA+"\n"))
	assert.False(t, HasPreparedContextMarker("just a raw subagent prompt"))
}

func TestBuildBaseStandardsSection_ScalesByScopeAndWorkClass(t *testing.T) {
	t.Parallel()

	// ZQK Go repository: emits Go + zqk-vet + core package invariants for coding work class.
	zqkRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(zqkRoot, "go.mod"), []byte("module github.com/zqk-os/zqk\n"), 0o600))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(zqkRoot, "cmd", "zqk-vet"), 0o755))
	archDir := filepath.Join(zqkRoot, "docs", "architecture")
	require.NoError(t, fileutil.MkdirAll(archDir, 0o755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "ADR_0049_SAMPLE.md"), []byte("# ADR 49\n"), 0o600))

	narrowCoding := BuildBaseStandardsSection(ContextScopeNarrow, WorkClassCoding, zqkRoot)
	standardCoding := BuildBaseStandardsSection(ContextScopeStandard, WorkClassCoding, zqkRoot)
	broadCoding := BuildBaseStandardsSection(ContextScopeBroad, WorkClassCoding, zqkRoot)

	assert.Contains(t, narrowCoding, "## Coding Standards & Architecture Base Layer (scope: narrow)")
	assert.Contains(t, narrowCoding, "grep --ast -f compact")
	assert.Contains(t, narrowCoding, "zqk-vet ./...")
	assert.Contains(t, narrowCoding, "alloc_size_overflow")
	assert.NotContains(t, narrowCoding, "Architectural Invariants")
	assert.NotContains(t, narrowCoding, "ADR_0049_SAMPLE.md")

	assert.Contains(t, standardCoding, "## Coding Standards & Architecture Base Layer (scope: standard)")
	assert.Contains(t, standardCoding, "Architectural Invariants")
	assert.NotContains(t, standardCoding, "ADR_0049_SAMPLE.md")

	assert.Contains(t, broadCoding, "## Coding Standards & Architecture Base Layer (scope: broad)")
	assert.Contains(t, broadCoding, "Surrounding Workflows & Dependency Context")
	assert.Contains(t, broadCoding, "docs/architecture/ADR_0049_SAMPLE.md")

	assert.Less(t, len(narrowCoding), len(standardCoding))
	assert.Less(t, len(standardCoding), len(broadCoding))

	// Non-Go project (e.g. C++): omits zqk Go packages, zqk-vet, and alloc_size_overflow (#2718).
	cppRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(cppRoot, "CMakeLists.txt"), []byte("project(demo)\n"), 0o600))
	cppCoding := BuildBaseStandardsSection(ContextScopeStandard, WorkClassCoding, cppRoot)
	assert.Contains(t, cppCoding, "## Coding Standards & Architecture Base Layer (scope: standard)")
	assert.NotContains(t, cppCoding, "pkg/scheduler/")
	assert.NotContains(t, cppCoding, "zqk-vet")
	assert.NotContains(t, cppCoding, "alloc_size_overflow")

	// Non-code work classes omit code-change base layer (#2757).
	narrowRO := BuildBaseStandardsSection(ContextScopeNarrow, WorkClassReadOnly, cppRoot)
	assert.Contains(t, narrowRO, "Read-Only Discipline")
	assert.NotContains(t, narrowRO, "Verification Floor:")
	assert.NotContains(t, narrowRO, "zqk-vet")

	docsBase := BuildBaseStandardsSection(ContextScopeStandard, WorkClassDocsEval, zqkRoot)
	assert.Contains(t, docsBase, "Document & Content Standards")
	assert.NotContains(t, docsBase, "zqk-vet")
	assert.NotContains(t, docsBase, "pkg/scheduler/")

	planBase := BuildBaseStandardsSection(ContextScopeStandard, WorkClassPlanning, zqkRoot)
	assert.Contains(t, planBase, "Planning & Governance Standards")
	assert.NotContains(t, planBase, "zqk-vet")
	assert.NotContains(t, planBase, "pkg/scheduler/")
}

func TestIsSubagentReadOnly_PlanAndExplore(t *testing.T) {
	t.Parallel()

	assert.True(t, IsSubagentReadOnly("", "Explore"))
	assert.True(t, IsSubagentReadOnly("", "Plan"))
	assert.False(t, IsSubagentReadOnly("", "general-purpose"))
}

func TestBuildTaskPrompt_ScopeBreadthBaseLayerAndHash(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "agentprompt_scope_1449",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()

	archDir := filepath.Join(root, "docs", "architecture")
	require.NoError(t, fileutil.MkdirAll(archDir, 0o755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "ADR_0050_BOUNDARY.md"), []byte("# ADR 50\n"), 0o600))

	// Seed an extra active policy not bound to a specific persona so broad scope picks it up.
	require.NoError(t, fs.Create(context.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            "POL-ARCH-901",
		objects.FieldKeyKind:          objects.KindPolicy,
		objects.FieldKeyTitle:         "Broad Scope Governance Policy",
		objects.FieldKeyDescription:   "Applies across broad architectural tasks.",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	build := func(scope ContextScope) string {
		p, err := BuildTaskPrompt(context.Background(), fs, secCtx, root, TaskPromptOptions{
			TaskTitle:   "Refactor routing adapter",
			PlanID:      "BLI-1449-TEST",
			TargetAgent: "general-purpose",
			Host:        HostClaudeCode,
			WorkClass:   WorkClassCoding,
			IncludeTDD:  true,
			Scope:       scope,
		})
		require.NoError(t, err)
		return p
	}

	pNarrow := build(ContextScopeNarrow)
	pStandard := build(ContextScopeStandard)
	pBroad := build(ContextScopeBroad)

	for _, tc := range []struct {
		scope  string
		prompt string
	}{
		{"narrow", pNarrow},
		{"standard", pStandard},
		{"broad", pBroad},
	} {
		assert.Contains(t, tc.prompt, "## Coding Standards & Architecture Base Layer (scope: "+tc.scope+")")
		assert.Contains(t, tc.prompt, "Scope: "+tc.scope)
		hash := ExtractContextHash(tc.prompt)
		assert.Len(t, hash, 12, "scope=%s must emit 12-char context hash", tc.scope)
		assert.True(t, strings.Contains(tc.prompt, ContextHashPrefix+" "+hash))
	}

	assert.Contains(t, pBroad, "docs/architecture/ADR_0050_BOUNDARY.md")
	assert.Contains(t, pBroad, "POL-ARCH-901")
	assert.NotContains(t, pNarrow, "docs/architecture/ADR_0050_BOUNDARY.md")
	assert.Less(t, len(pNarrow), len(pBroad))
	assert.NotEqual(t, ExtractContextHash(pNarrow), ExtractContextHash(pBroad))
}
