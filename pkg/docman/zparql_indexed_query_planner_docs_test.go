package docman

import (
	"path/filepath"
	"strings"
	"testing"
)

// Documentation & knowledge-base conformance for the indexed QueryPlanner CLI
// contract (CRIT documentation gate): guides and architecture must publish the
// IndexSeek/KindScan/pushdown + O(K) + cycle/depth-guard story and link both
// SPEC-ZPARQL-QUERY-PLANNER and SPEC-ZPARQL-INDEXED-QUERY-PLANNER.
func TestZPARQLIndexedQueryPlannerDocsPublished(t *testing.T) {
	t.Parallel()

	root := findRepoRoot(t)

	adrRel := filepath.Join("docs", "architecture", "ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md")
	cliGuideRel := filepath.Join("docs", "guides", "CLI_QUERY_SUBSYSTEM_GUIDE.md")
	graphGuideRel := filepath.Join("docs", "guides", "GRAPH_TRAVERSAL_AND_QUERY_EXECUTION_GUIDE.md")
	archIndexRel := filepath.Join("docs", "architecture", "INDEX.md")
	archReadmeRel := filepath.Join("docs", "architecture", "README.md")
	guidesReadmeRel := filepath.Join("docs", "guides", "README.md")
	docsIndexRel := filepath.Join("docs", "INDEX.md")
	specsReadmeRel := filepath.Join("docs", "specs", "README.md")
	queryPlannerSpecRel := filepath.Join("docs", "specs", "SPEC-ZPARQL-QUERY-PLANNER.md")
	indexedPlannerSpecRel := filepath.Join("docs", "specs", "SPEC-ZPARQL-INDEXED-QUERY-PLANNER.md")

	adrBody := mustReadDoc(t, filepath.Join(root, adrRel))
	cliGuideBody := mustReadDoc(t, filepath.Join(root, cliGuideRel))
	graphGuideBody := mustReadDoc(t, filepath.Join(root, graphGuideRel))
	archIndexBody := mustReadDoc(t, filepath.Join(root, archIndexRel))
	archReadmeBody := mustReadDoc(t, filepath.Join(root, archReadmeRel))
	guidesReadmeBody := mustReadDoc(t, filepath.Join(root, guidesReadmeRel))
	docsIndexBody := mustReadDoc(t, filepath.Join(root, docsIndexRel))
	specsReadmeBody := mustReadDoc(t, filepath.Join(root, specsReadmeRel))
	queryPlannerSpec := mustReadDoc(t, filepath.Join(root, queryPlannerSpecRel))
	indexedPlannerSpec := mustReadDoc(t, filepath.Join(root, indexedPlannerSpecRel))

	const deepGuideBudget = 8000
	if len(adrBody) > deepGuideBudget {
		t.Fatalf("%s exceeds deep-guide budget: %d > %d", adrRel, len(adrBody), deepGuideBudget)
	}

	adrNeedle := "ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md"
	for _, pair := range []struct {
		path string
		body string
	}{
		{archIndexRel, archIndexBody},
		{archReadmeRel, archReadmeBody},
	} {
		if !strings.Contains(pair.body, adrNeedle) {
			t.Fatalf("%s missing index entry for %s", pair.path, adrNeedle)
		}
	}

	for _, needle := range []string{
		"SPEC-ZPARQL-QUERY-PLANNER",
		"SPEC-ZPARQL-INDEXED-QUERY-PLANNER",
	} {
		if !strings.Contains(docsIndexBody, needle) {
			t.Fatalf("%s must link %s", docsIndexRel, needle)
		}
		if !strings.Contains(specsReadmeBody, needle) {
			t.Fatalf("%s must link %s", specsReadmeRel, needle)
		}
		if !strings.Contains(adrBody, needle) {
			t.Fatalf("%s must reference %s", adrRel, needle)
		}
		if !strings.Contains(cliGuideBody, needle) {
			t.Fatalf("%s must reference %s", cliGuideRel, needle)
		}
		if !strings.Contains(graphGuideBody, needle) {
			t.Fatalf("%s must reference %s", graphGuideRel, needle)
		}
	}

	contractNeedles := []string{
		"QueryPlanner",
		"IndexSeek",
		"KindScan",
		"pushdown",
		"O(K)",
		"cycle",
		"depth",
	}
	for _, bodyPair := range []struct {
		path string
		body string
	}{
		{adrRel, adrBody},
		{cliGuideRel, cliGuideBody},
		{graphGuideRel, graphGuideBody},
	} {
		lower := strings.ToLower(bodyPair.body)
		for _, needle := range contractNeedles {
			if !strings.Contains(bodyPair.body, needle) && !strings.Contains(lower, strings.ToLower(needle)) {
				t.Fatalf("%s must document %q", bodyPair.path, needle)
			}
		}
	}

	if !strings.Contains(guidesReadmeBody, "CLI_QUERY_SUBSYSTEM_GUIDE.md") {
		t.Fatalf("%s must index CLI query guide", guidesReadmeRel)
	}
	if !strings.Contains(guidesReadmeBody, "QueryPlanner") &&
		!strings.Contains(guidesReadmeBody, "IndexSeek") {
		t.Fatalf("%s must surface planner-backed query contract in the CLI query guide blurb", guidesReadmeRel)
	}

	for _, pair := range []struct {
		path string
		body string
	}{
		{queryPlannerSpecRel, queryPlannerSpec},
		{indexedPlannerSpecRel, indexedPlannerSpec},
	} {
		for _, needle := range []string{"IndexSeek", "O(K)"} {
			if !strings.Contains(pair.body, needle) {
				t.Fatalf("%s must retain %q contract language", pair.path, needle)
			}
		}
	}
}
