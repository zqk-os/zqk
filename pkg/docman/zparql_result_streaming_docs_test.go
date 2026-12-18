package docman

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// POL-DOC-001: ZPARQL result-streaming architecture and operator guides must
// exist, stay within deep-guide budget, avoid kernel-ID leakage, and remain
// indexed from architecture and guides entry points.
func TestZPARQLResultStreamingDocsPublished(t *testing.T) {
	t.Parallel()

	root := findRepoRoot(t)
	archRel := filepath.Join("docs", "architecture", "ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md")
	opRel := filepath.Join("docs", "guides", "ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md")
	specRel := filepath.Join("docs", "specs", "SPEC-ZPARQL-RESULT-STREAMING.md")
	indexRel := filepath.Join("docs", "architecture", "INDEX.md")
	readmeRel := filepath.Join("docs", "architecture", "README.md")
	guidesReadmeRel := filepath.Join("docs", "guides", "README.md")
	docsIndexRel := filepath.Join("docs", "INDEX.md")

	archBody := mustReadDoc(t, filepath.Join(root, archRel))
	opBody := mustReadDoc(t, filepath.Join(root, opRel))
	specBody := mustReadDoc(t, filepath.Join(root, specRel))
	indexBody := mustReadDoc(t, filepath.Join(root, indexRel))
	readmeBody := mustReadDoc(t, filepath.Join(root, readmeRel))
	guidesReadmeBody := mustReadDoc(t, filepath.Join(root, guidesReadmeRel))
	docsIndexBody := mustReadDoc(t, filepath.Join(root, docsIndexRel))

	const deepGuideBudget = 8000
	for _, pair := range []struct {
		path string
		body string
	}{
		{archRel, archBody},
		{opRel, opBody},
	} {
		if len(pair.body) > deepGuideBudget {
			t.Fatalf("%s exceeds deep-guide budget: %d > %d", pair.path, len(pair.body), deepGuideBudget)
		}
	}

	kernelIDLeak := regexp.MustCompile(`\b(?:BLI|REQ|PRI|TST|CRIT|GOAL|MIL|ACC)-\d{10,}`)
	for _, pair := range []struct {
		path string
		body string
	}{
		{archRel, archBody},
		{opRel, opBody},
	} {
		if kernelIDLeak.MatchString(pair.body) {
			t.Fatalf("%s leaks project-specific kernel IDs (POL-DOC-001)", pair.path)
		}
	}

	archNeedle := "ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md"
	opNeedle := "ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md"
	for _, pair := range []struct {
		path   string
		body   string
		needle string
	}{
		{indexRel, indexBody, archNeedle},
		{readmeRel, readmeBody, archNeedle},
		{guidesReadmeRel, guidesReadmeBody, opNeedle},
		{docsIndexRel, docsIndexBody, archNeedle},
		{docsIndexRel, docsIndexBody, opNeedle},
	} {
		if !strings.Contains(pair.body, pair.needle) {
			t.Fatalf("%s missing index entry for %s", pair.path, pair.needle)
		}
	}

	for _, pair := range []struct {
		path string
		body string
		want string
	}{
		{archRel, archBody, "SPEC-ZPARQL-RESULT-STREAMING"},
		{archRel, archBody, "EOS_FINALIZED"},
		{archRel, archBody, "ERR_ZPARQL_STREAM_TRUNCATED"},
		{archRel, archBody, "header"},
		{archRel, archBody, "chunk"},
		{archRel, archBody, "trailer"},
		{archRel, archBody, "C_{\\text{cap}}"},
		{archRel, archBody, "--format stream"},
		{opRel, opBody, "EOS_FINALIZED"},
		{opRel, opBody, "ERR_ZPARQL_STREAM_TRUNCATED"},
		{opRel, opBody, "--format stream"},
		{opRel, opBody, "header"},
		{specRel, specBody, "EOS_FINALIZED"},
		{specRel, specBody, "C_{\\text{cap}}"},
	} {
		if !strings.Contains(pair.body, pair.want) {
			t.Fatalf("%s must reference %q", pair.path, pair.want)
		}
	}
}
