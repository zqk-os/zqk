package vet

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckDocumentationQuality_DisabledAndMissingDocsDir(t *testing.T) {
	root := t.TempDir()

	// Disabled in config
	disabledCfg := &GatesConfig{}
	disabledCfg.DocScrutiny.Enabled = false
	findings, err := CheckDocumentationQuality(root, disabledCfg)
	if err != nil || len(findings) != 0 {
		t.Fatalf("disabled CheckDocumentationQuality = (%v, %v), want empty/nil", findings, err)
	}

	// Enabled, but no docs/ directory
	enabledCfg := &GatesConfig{}
	enabledCfg.DocScrutiny.Enabled = true
	findings, err = CheckDocumentationQuality(root, enabledCfg)
	if err != nil || len(findings) != 0 {
		t.Fatalf("missing docs/ CheckDocumentationQuality = (%v, %v), want empty/nil", findings, err)
	}
}

func TestCheckDocumentationQuality_AllChecksAndBudgets(t *testing.T) {
	root := t.TempDir()
	guidesDir := filepath.Join(root, "docs", "guides")
	archDir := filepath.Join(root, "docs", "architecture")
	releasesDir := filepath.Join(root, "docs", "releases")
	for _, d := range []string{guidesDir, archDir, releasesDir} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll %s: %v", d, err)
		}
	}

	// Non-markdown file should be ignored
	if err := fileutil.WriteFile(filepath.Join(guidesDir, "notes.txt"), []byte("BLI-1796528246079458000-7a83e4fe\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile notes.txt: %v", err)
	}

	// Default-exempt path (docs/releases/*) should be ignored
	if err := fileutil.WriteFile(filepath.Join(releasesDir, "v1.md"), []byte("BLI-1796528246079458000-7a83e4fe\nachieved in Cycle 4\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile releases/v1.md: %v", err)
	}

	// Guide triggering intro budget, H2 budget, kernel ID leak, code-block yaml skip, cycle narrative, and contradictory acronym
	longText := strings.Repeat("word ", 30)
	guideContent := strings.Join([]string{
		longText,
		"## Oversized Section",
		longText,
		"Reference BLI-1796528246079458000-7a83e4fe leaked here.",
		"```",
		"yaml: BLI-1796528246079458000-7a83e4fe",
		"```",
		"This milestone was achieved in Cycle 4.",
		"Here VDS means virtual data store.",
	}, "\n")
	if err := fileutil.WriteFile(filepath.Join(guidesDir, "bad_guide.md"), []byte(guideContent), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile bad_guide.md: %v", err)
	}

	// Architecture doc exercises architecture budget branch
	archContent := "# ADR\n\n## Design\n" + strings.Repeat("a", 80) + "\n"
	if err := fileutil.WriteFile(filepath.Join(archDir, "ADR_TEST.md"), []byte(archContent), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile ADR_TEST.md: %v", err)
	}

	cfg := &GatesConfig{}
	cfg.DocScrutiny.Enabled = true
	cfg.DocScrutiny.MaxTopicCharsConcept = 50
	cfg.DocScrutiny.MaxTopicCharsArchitecture = 60
	cfg.DocScrutiny.FailOnTopicOverflow = true

	findings, err := CheckDocumentationQuality(root, cfg)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality error: %v", err)
	}

	seen := make(map[string]int)
	for _, f := range findings {
		seen[f.CheckID]++
		if f.CheckID == checkIDTopicBudget && f.Severity != SeverityError {
			t.Errorf("expected SeverityError for topic overflow when FailOnTopicOverflow=true, got %v", f.Severity)
		}
	}

	for _, id := range []string{checkIDTopicBudget, checkIDKernelIDLeak, checkIDCycleNarrative, checkIDBadAcronym} {
		if seen[id] == 0 {
			t.Errorf("expected finding for %s, got counts %+v", id, seen)
		}
	}

	// Also exercise nil cfg (default budgets + SeverityWarn)
	warnFindings, err := CheckDocumentationQuality(root, nil)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality(nil cfg) error: %v", err)
	}
	if len(warnFindings) == 0 {
		t.Fatal("expected findings with nil cfg")
	}
}
