package acronyms

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

// TestFormatTableGroupedByScheme_DisambiguatesHomonyms proves CRIT-f8dc863b:
// schema-grouped table output keeps CEF meanings visible under distinct VOC schemes.
func TestFormatTableGroupedByScheme_DisambiguatesHomonyms(t *testing.T) {
	items := []Acronym{
		{
			Code:       "CEF",
			FullName:   "Community Evaluation Framework",
			SchemeRef:  KernelAcronymsSchemeID,
			Category:   "evaluation",
			Definition: "Quality scorecard and Diamond Scale rubric.",
		},
		{
			Code:       "CEF",
			FullName:   "Capability Enforcement Fence",
			SchemeRef:  "VOC-KERNEL-ARCHITECTURE",
			Category:   "architecture",
			Definition: "Homonym under architecture taxonomy.",
		},
		{
			Code:       "BLI",
			FullName:   "Backlog Item",
			SchemeRef:  KernelAcronymsSchemeID,
			Category:   "work",
			Definition: "Tracked work package.",
		},
	}

	out := FormatTableGroupedByScheme(items)
	assert.Contains(t, out, "VOC-KERNEL-ACRONYMS")
	assert.Contains(t, out, "VOC-KERNEL-ARCHITECTURE")
	assert.Contains(t, out, "Community Evaluation Framework")
	assert.Contains(t, out, "Capability Enforcement Fence")
	// Architecture section must appear before or after acronyms, but CEF rows stay under headers.
	acrIdx := strings.Index(out, "VOC-KERNEL-ACRONYMS")
	archIdx := strings.Index(out, "VOC-KERNEL-ARCHITECTURE")
	require.NotEqual(t, -1, acrIdx)
	require.NotEqual(t, -1, archIdx)
	if acrIdx < archIdx {
		cefAcr := strings.Index(out[acrIdx:archIdx], "Community Evaluation Framework")
		cefArch := strings.Index(out[archIdx:], "Capability Enforcement Fence")
		assert.NotEqual(t, -1, cefAcr)
		assert.NotEqual(t, -1, cefArch)
	}
}

func newAcronymTestStore(t *testing.T) (context.Context, *pkgctx.SecurityContext, *mockStorageProvider) {
	t.Helper()
	return context.Background(), pkgctx.NewSystemSecurityContext(), newMockStorageProvider()
}

func seedCEFHomonymStore(t *testing.T) (context.Context, *pkgctx.SecurityContext, *mockStorageProvider) {
	t.Helper()
	ctx, secCtx, store := newAcronymTestStore(t)

	require.NoError(t, store.Create(ctx, secCtx, Acronym{
		Code: "CEF", FullName: "Community Evaluation Framework",
		SchemeRef: KernelAcronymsSchemeID, Category: "acronym", Definition: "Scorecard.",
	}.ToGlossaryTerm()))
	archObj := Acronym{
		Code: "CEF", FullName: "Capability Enforcement Fence",
		SchemeRef: "VOC-KERNEL-ARCHITECTURE", Category: "architecture", Definition: "Fence.",
	}.ToGlossaryTerm()
	archObj["id"] = "GLS-ARCH-CEF"
	require.NoError(t, store.Create(ctx, secCtx, archObj))
	return ctx, secCtx, store
}

// TestListFromStore_PreservesHomonymsAcrossSchemes ensures ListFromStore does not
// collapse same-code terms that belong to different vocabulary schemes.
func TestListFromStore_PreservesHomonymsAcrossSchemes(t *testing.T) {
	ctx, secCtx, store := seedCEFHomonymStore(t)

	all, err := ListFromStore(ctx, secCtx, store, "all")
	require.NoError(t, err)
	var cefHits []Acronym
	for _, item := range all {
		if item.Code == "CEF" {
			cefHits = append(cefHits, item)
		}
	}
	require.Len(t, cefHits, 2, "expected both CEF homonyms retained across schemes")

	schemes := map[string]string{}
	for _, hit := range cefHits {
		schemes[hit.SchemeRef] = hit.FullName
	}
	assert.Equal(t, "Community Evaluation Framework", schemes[KernelAcronymsSchemeID])
	assert.Equal(t, "Capability Enforcement Fence", schemes["VOC-KERNEL-ARCHITECTURE"])
}

// TestFromGlossaryTerm_PreservesNonAcronymSchemeRef verifies CLI/architecture terms
// project with their native scheme_ref (list/filter across VOC schemas).
func TestFromGlossaryTerm_PreservesNonAcronymSchemeRef(t *testing.T) {
	obj := map[string]any{
		"id":             "GLS-CLI-EXPLAIN",
		"kind":           "glossary_term",
		"title":          "explain",
		"status":         "active",
		"scheme_ref":     "VOC-KERNEL-CLI",
		"category":       "cli",
		"definition":     "Glossary list/filter command.",
		"context_scope":  "operational",
		"machine_hints":  `{"command_name":"explain","acronym":"EXPLAIN"}`,
		"namespace_id":   "zqk:kernel",
		"schema_version": "2.0.0",
		"source_type":    "internal",
	}
	term, ok := FromGlossaryTerm(obj)
	require.True(t, ok, "non-acronym glossary_term must project")
	assert.Equal(t, "VOC-KERNEL-CLI", term.SchemeRef)
	assert.Equal(t, "EXPLAIN", term.Code)
	assert.Equal(t, "cli", term.Category)
}

// TestLookupAllInStore_CEFHomonyms returns every scheme-scoped match for a code.
func TestLookupAllInStore_CEFHomonyms(t *testing.T) {
	ctx, secCtx, store := seedCEFHomonymStore(t)

	hits, err := LookupAllInStore(ctx, secCtx, store, "CEF", "all")
	require.NoError(t, err)
	require.Len(t, hits, 2)
}

// TestLookupAllInStore_SameSchemePolysemousSenses_GH3696 ensures two glossary_term
// objects with the same code in the same vocabulary scheme are both returned.
func TestLookupAllInStore_SameSchemePolysemousSenses_GH3696(t *testing.T) {
	ctx, secCtx, store := newAcronymTestStore(t)

	sense1 := Acronym{
		Code:       "NODE",
		FullName:   "Graph Vertex",
		SchemeRef:  KernelAcronymsSchemeID,
		Category:   "graph",
		Definition: "First sense: vertex in the knowledge graph.",
	}.ToGlossaryTerm()
	sense1["id"] = "GLS-NODE-GRAPH"

	sense2 := Acronym{
		Code:       "NODE",
		FullName:   "Runtime Host",
		SchemeRef:  KernelAcronymsSchemeID,
		Category:   "runtime",
		Definition: "Second sense: sovereign host machine.",
	}.ToGlossaryTerm()
	sense2["id"] = "GLS-NODE-HOST"

	require.NoError(t, store.Create(ctx, secCtx, sense1))
	require.NoError(t, store.Create(ctx, secCtx, sense2))

	hits, err := LookupAllInStore(ctx, secCtx, store, "NODE", KernelAcronymsSchemeID)
	require.NoError(t, err)
	require.Len(t, hits, 2)
	assert.Equal(t, "GLS-NODE-GRAPH", hits[0].ID)
	assert.Equal(t, "GLS-NODE-HOST", hits[1].ID)

	listed, err := ListAllSensesFromStore(ctx, secCtx, store, KernelAcronymsSchemeID)
	require.NoError(t, err)
	var nodeHits []Acronym
	for _, item := range listed {
		if item.Code == "NODE" {
			nodeHits = append(nodeHits, item)
		}
	}
	require.Len(t, nodeHits, 2)
}
