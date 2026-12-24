package vet

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeDocFixture(t *testing.T, root, relPath, content string) {
	t.Helper()
	fullPath := filepath.Join(root, filepath.FromSlash(relPath))
	if err := fileutil.MkdirAll(filepath.Dir(fullPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(fullPath), err)
	}
	if err := fileutil.WriteFile(fullPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", relPath, err)
	}
}

func assertWarnTopicBudget(t *testing.T, root string, maxConceptChars int) {
	t.Helper()
	warnCfg := &GatesConfig{}
	warnCfg.DocScrutiny.Enabled = true
	warnCfg.DocScrutiny.MaxTopicCharsConcept = maxConceptChars
	warnCfg.DocScrutiny.FailOnTopicOverflow = false
	warnFindings, err := CheckDocumentationQuality(root, warnCfg)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality(warn): %v", err)
	}
	for _, f := range warnFindings {
		if f.CheckID == checkIDTopicBudget && f.Severity == SeverityWarn {
			return
		}
	}
	t.Fatal("expected SeverityWarn topic budget finding when FailOnTopicOverflow=false")
}

func TestCheckDocumentationQuality_Comprehensive(t *testing.T) {
	// 1. Disabled config returns nil.
	disabledCfg := &GatesConfig{}
	disabledCfg.DocScrutiny.Enabled = false
	if findings, err := CheckDocumentationQuality(t.TempDir(), disabledCfg); err != nil || len(findings) != 0 {
		t.Fatalf("disabled config = (%d, %v), want 0/nil", len(findings), err)
	}

	// 2. Missing docs/ directory returns nil.
	enabledCfg := &GatesConfig{}
	enabledCfg.DocScrutiny.Enabled = true
	enabledCfg.DocScrutiny.MaxTopicCharsConcept = 50
	enabledCfg.DocScrutiny.MaxTopicCharsArchitecture = 80
	enabledCfg.DocScrutiny.FailOnTopicOverflow = true
	if findings, err := CheckDocumentationQuality(t.TempDir(), enabledCfg); err != nil || len(findings) != 0 {
		t.Fatalf("missing docs dir = (%d, %v), want 0/nil", len(findings), err)
	}

	// 3. Populate docs with violations, exempt files, non-md files, and fenced yaml blocks.
	root := t.TempDir()
	writeDocFixture(t, root, "docs/guides/notes.txt", "achieved in Cycle 99\n")
	writeDocFixture(t, root, "docs/releases/v1.md", "achieved in Cycle 99\n")

	conceptDoc := strings.Join([]string{
		strings.Repeat("intro ", 15),
		"## Details",
		strings.Repeat("body ", 15),
		"See BLI-1790000000000000000-abcdef12 for details.",
		"```yaml",
		"yaml: BLI-1790000000000000000-11111111",
		"```",
		"This was achieved in Cycle 42.",
		"VDS stands for virtual data store here.",
	}, "\n")
	writeDocFixture(t, root, "docs/guides/concept.md", conceptDoc)
	writeDocFixture(t, root, "docs/architecture/design.md", "# Arch\nShort intro.\n## Sec\nShort body.\n")

	findings, err := CheckDocumentationQuality(root, enabledCfg)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality: %v", err)
	}

	byCheck := make(map[string]int)
	for _, f := range findings {
		byCheck[f.CheckID]++
		if f.CheckID == checkIDTopicBudget && f.Severity != SeverityError {
			t.Fatalf("expected SeverityError when FailOnTopicOverflow=true, got %v", f.Severity)
		}
	}
	if byCheck[checkIDTopicBudget] != 2 {
		t.Fatalf("expected 2 topic budget findings (intro + Details), got %d", byCheck[checkIDTopicBudget])
	}
	if byCheck[checkIDKernelIDLeak] != 1 {
		t.Fatalf("expected 1 kernel ID leak finding, got %d", byCheck[checkIDKernelIDLeak])
	}
	if byCheck[checkIDCycleNarrative] != 1 {
		t.Fatalf("expected 1 cycle narrative finding, got %d", byCheck[checkIDCycleNarrative])
	}
	if byCheck[checkIDBadAcronym] != 1 {
		t.Fatalf("expected 1 contradictory acronym finding, got %d", byCheck[checkIDBadAcronym])
	}

	// Verify FailOnTopicOverflow=false emits SeverityWarn for topic budgets.
	assertWarnTopicBudget(t, root, 50)
}

const (
	testCEFRunsExemptionPattern = "docs/quality/cef-runs/*"
	testCEFRunsCompareRelPath   = "docs/quality/cef-runs/2026-12-18-RUN/COMPARE.md"
	testCEFRunsPublicLeakPath   = "docs/quality/public_leak.md"
	testCEFRunsLeakedKernelID   = "BLI-1797566482697745000-62f66765"
	testCEFRunsOversizedIntro   = 4100
)

func newCEFRunsScrutinyConfig() *GatesConfig {
	cfg := &GatesConfig{}
	cfg.DocScrutiny.Enabled = true
	cfg.DocScrutiny.CheckPackageREADMECatalog = false
	cfg.DocScrutiny.FailOnTopicOverflow = true
	return cfg
}

func cefRunsViolatingMarkdown() string {
	return strings.Join([]string{
		"# CEF Run Artifact",
		strings.Repeat("a", testCEFRunsOversizedIntro),
		"Tracked item: " + testCEFRunsLeakedKernelID,
	}, "\n")
}

func TestCheckDocumentationQuality_CEFRuns_StaticFloor(t *testing.T) {
	exemptions := defaultDocScrutinyExemptions(nil)
	if !slices.Contains(exemptions, testCEFRunsExemptionPattern) {
		t.Fatalf("defaultDocScrutinyExemptions(nil) missing %q; got %v", testCEFRunsExemptionPattern, exemptions)
	}
	if !isPathExempt(testCEFRunsCompareRelPath, exemptions) {
		t.Fatalf("expected %q to be exempt", testCEFRunsCompareRelPath)
	}
	if isPathExempt(testCEFRunsPublicLeakPath, exemptions) {
		t.Fatalf("expected %q NOT to be exempt", testCEFRunsPublicLeakPath)
	}
	if isPathExempt(cefFollowUpDocRelPath, exemptions) {
		t.Fatalf("expected %q NOT to be exempt", cefFollowUpDocRelPath)
	}
}

func TestCheckDocumentationQuality_CEFRuns_OperationalDynamicProof(t *testing.T) {
	root := t.TempDir()
	writeDocFixture(t, root, testCEFRunsCompareRelPath, cefRunsViolatingMarkdown())

	findings, err := CheckDocumentationQuality(root, newCEFRunsScrutinyConfig())
	if err != nil {
		t.Fatalf("CheckDocumentationQuality: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected 0 findings for gitignored cef-runs artifact, got %d: %#v", len(findings), findings)
	}
}

func TestCheckDocumentationQuality_CEFRuns_NegativeAdversarialBoundary(t *testing.T) {
	root := t.TempDir()
	violatingDoc := cefRunsViolatingMarkdown()
	writeDocFixture(t, root, testCEFRunsCompareRelPath, violatingDoc)
	writeDocFixture(t, root, testCEFRunsPublicLeakPath, violatingDoc)

	findings, err := CheckDocumentationQuality(root, newCEFRunsScrutinyConfig())
	if err != nil {
		t.Fatalf("CheckDocumentationQuality: %v", err)
	}

	var sawKernelIDLeak, sawTopicBudget bool
	for _, f := range findings {
		if strings.HasPrefix(f.File, "docs/quality/cef-runs/") {
			t.Fatalf("unexpected finding for exempt cef-runs file %q: %#v", f.File, f)
		}
		if f.File != testCEFRunsPublicLeakPath {
			continue
		}
		switch f.CheckID {
		case checkIDKernelIDLeak:
			if f.Severity != SeverityError {
				t.Fatalf("expected SeverityError for %s, got %v", checkIDKernelIDLeak, f.Severity)
			}
			sawKernelIDLeak = true
		case checkIDTopicBudget:
			if f.Severity != SeverityError {
				t.Fatalf("expected SeverityError for %s, got %v", checkIDTopicBudget, f.Severity)
			}
			sawTopicBudget = true
		}
	}

	if !sawKernelIDLeak {
		t.Fatalf("expected %s finding on tracked %s, got findings: %#v", checkIDKernelIDLeak, testCEFRunsPublicLeakPath, findings)
	}
	if !sawTopicBudget {
		t.Fatalf("expected %s finding on tracked %s, got findings: %#v", checkIDTopicBudget, testCEFRunsPublicLeakPath, findings)
	}
}
