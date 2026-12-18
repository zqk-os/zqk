package docman

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// POL-DOC-001: public CEF v0.2.0 scorecard ADR/report must exist, stay within
// deep-guide budget, and never leak project-specific kernel object IDs.
func TestCEFV020ScorecardDocsPublished(t *testing.T) {
	t.Parallel()

	root := findRepoRoot(t)
	adrRel := filepath.Join("docs", "architecture", "ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md")
	reportRel := filepath.Join("docs", "quality", "CEF_V020_DIAMOND_SCALE_SCORECARD.md")
	indexRel := filepath.Join("docs", "architecture", "INDEX.md")
	readmeRel := filepath.Join("docs", "architecture", "README.md")

	adrBody := mustReadDoc(t, filepath.Join(root, adrRel))
	reportBody := mustReadDoc(t, filepath.Join(root, reportRel))
	indexBody := mustReadDoc(t, filepath.Join(root, indexRel))
	readmeBody := mustReadDoc(t, filepath.Join(root, readmeRel))

	const deepGuideBudget = 8000
	if len(adrBody) > deepGuideBudget {
		t.Fatalf("%s exceeds deep-guide budget: %d > %d", adrRel, len(adrBody), deepGuideBudget)
	}
	if len(reportBody) > deepGuideBudget {
		t.Fatalf("%s exceeds deep-guide budget: %d > %d", reportRel, len(reportBody), deepGuideBudget)
	}

	// Project kernel IDs carry a long numeric stem (e.g. BLI-1797…); finding codes
	// like F-TST-001 must not trip the sanitizer.
	kernelIDLeak := regexp.MustCompile(`\b(?:BLI|REQ|PRI|TST|CRIT|GOAL|MIL|ACC)-\d{10,}`)
	for _, pair := range []struct {
		path string
		body string
	}{
		{adrRel, adrBody},
		{reportRel, reportBody},
	} {
		if kernelIDLeak.MatchString(pair.body) {
			t.Fatalf("%s leaks project-specific kernel IDs (POL-DOC-001)", pair.path)
		}
	}

	needle := "ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md"
	if !strings.Contains(indexBody, needle) {
		t.Fatalf("%s missing index entry for %s", indexRel, needle)
	}
	if !strings.Contains(readmeBody, needle) {
		t.Fatalf("%s missing README entry for %s", readmeRel, needle)
	}
	if !strings.Contains(reportBody, "CEF v0.2.0") {
		t.Fatalf("%s must identify CEF v0.2.0", reportRel)
	}
	if !strings.Contains(adrBody, "Diamond Scale") {
		t.Fatalf("%s must reference Diamond Scale", adrRel)
	}
}

func mustReadDoc(t *testing.T, path string) string {
	t.Helper()
	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("expected published doc at %s: %v", path, err)
	}
	return string(data)
}
