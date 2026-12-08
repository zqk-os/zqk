package vet

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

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
	guidesDir := filepath.Join(root, "docs", "guides")
	archDir := filepath.Join(root, "docs", "architecture")
	relDir := filepath.Join(root, "docs", "releases")
	for _, d := range []string{guidesDir, archDir, relDir} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	// Non-markdown and exempt release files must be ignored.
	if err := fileutil.WriteFile(filepath.Join(guidesDir, "notes.txt"), []byte("achieved in Cycle 99\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(relDir, "v1.md"), []byte("achieved in Cycle 99\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write release md: %v", err)
	}

	// Concept doc triggering intro overflow, H2 overflow, kernel ID leak (outside fenced yaml),
	// cycle narrative leak, and contradictory acronym.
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
	if err := fileutil.WriteFile(filepath.Join(guidesDir, "concept.md"), []byte(conceptDoc), paths.FilePerm644); err != nil {
		t.Fatalf("write concept.md: %v", err)
	}

	// Architecture doc under budget produces no topic overflow findings.
	if err := fileutil.WriteFile(filepath.Join(archDir, "design.md"), []byte("# Arch\nShort intro.\n## Sec\nShort body.\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write design.md: %v", err)
	}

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
	warnCfg := &GatesConfig{}
	warnCfg.DocScrutiny.Enabled = true
	warnCfg.DocScrutiny.MaxTopicCharsConcept = 50
	warnCfg.DocScrutiny.FailOnTopicOverflow = false
	warnFindings, err := CheckDocumentationQuality(root, warnCfg)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality(warn): %v", err)
	}
	sawWarn := false
	for _, f := range warnFindings {
		if f.CheckID == checkIDTopicBudget && f.Severity == SeverityWarn {
			sawWarn = true
		}
	}
	if !sawWarn {
		t.Fatal("expected SeverityWarn topic budget finding when FailOnTopicOverflow=false")
	}
}
