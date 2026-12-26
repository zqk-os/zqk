package matrix

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var nilMatrixContext context.Context

type faultCheckRunner struct {
	res CheckResult
	err error
}

func (r *faultCheckRunner) Run(_ context.Context, _ string, _ *FileEntry) (CheckResult, error) {
	return r.res, r.err
}

func TestClassifier_BoundaryNilProfileExcludeAndGlobs(t *testing.T) {
	t.Parallel()

	zero := &Classifier{}
	if zero.Configs() != nil {
		t.Fatalf("expected nil configs for nil profile")
	}
	if got := zero.Classify("a.go"); got != ClassOther {
		t.Fatalf("expected ClassOther for nil profile, got %s", got)
	}

	empty := NewClassifier(&Profile{Name: "empty", Classes: map[FileClass]ClassConfig{}})
	if got := empty.Classify("a.go"); got != ClassOther {
		t.Fatalf("expected ClassOther for empty profile, got %s", got)
	}

	excl := NewClassifier(&Profile{
		Name: "exclude-only",
		Classes: map[FileClass]ClassConfig{
			ClassSource: {
				Name:            ClassSource,
				Extensions:      []string{".go"},
				ExcludePatterns: []string{"*_gen.go"},
			},
		},
	})
	if got := excl.Classify("pkg/model_gen.go"); got != ClassOther {
		t.Fatalf("expected excluded file to map to ClassOther, got %s", got)
	}
	if got := excl.Classify("pkg/model.go"); got != ClassSource {
		t.Fatalf("expected non-excluded file to map to ClassSource, got %s", got)
	}

	if !matchGlob("tests/*", "tests/unit.go") {
		t.Fatal("expected direct path match for tests/unit.go")
	}
	if !matchGlob("tests/*", "pkg/tests/unit.go") {
		t.Fatal("expected subpath match for pkg/tests/unit.go")
	}
	if !matchGlob("**/v1.0+spec(a)_?.go", "pkg/sub/v1.0+spec(a)_x.go") {
		t.Fatal("expected doublestar + wildcard + escaped meta chars to match")
	}
	if matchGlob("**/v1.0+spec(a)_?.go", "pkg/sub/v1X0+spec(a)_x.go") {
		t.Fatal("expected escaped literal dot not to match X")
	}
}

func TestCommandCheckRunner_NilContextAndZeroTimeout(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	runner := NewCommandCheckRunner("chk-nil-ctx", "echo {{path}}", []FileClass{ClassSource})
	runner.Timeout = 0

	res, err := runner.Run(nilMatrixContext, dir, &FileEntry{Path: "hello.go"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Status != CheckStatusPassed {
		t.Fatalf("expected passed status, got %s (%s)", res.Status, res.Feedback)
	}
}

func TestLoadConfig_ProfileClassesReconciliationBoundaries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	profileOnlyPath := filepath.Join(dir, "profile_only.json")
	profileOnlyJSON := `{"name":"prof-only","profile":{"name":"p","classes":{"source":{"extensions":[".go"]}}},"classes":null}`
	if err := fileutil.WriteFile(profileOnlyPath, []byte(profileOnlyJSON), paths.FilePerm644); err != nil {
		t.Fatalf("write profile_only.json: %v", err)
	}
	cfg1, err := LoadConfig(profileOnlyPath)
	if err != nil {
		t.Fatalf("LoadConfig profile_only: %v", err)
	}
	if cfg1.Classes == nil || len(cfg1.Classes[ClassSource].Extensions) != 1 {
		t.Fatalf("expected Classes populated from Profile, got %+v", cfg1.Classes)
	}

	classesOnlyPath := filepath.Join(dir, "classes_only.json")
	classesOnlyJSON := `{"name":"cls-only","profile":null,"classes":{"source":{"extensions":[".go"]}}}`
	if err := fileutil.WriteFile(classesOnlyPath, []byte(classesOnlyJSON), paths.FilePerm644); err != nil {
		t.Fatalf("write classes_only.json: %v", err)
	}
	cfg2, err := LoadConfig(classesOnlyPath)
	if err != nil {
		t.Fatalf("LoadConfig classes_only: %v", err)
	}
	if cfg2.Profile == nil || cfg2.Profile.Name != "cls-only" {
		t.Fatalf("expected Profile synthesized from Classes, got %+v", cfg2.Profile)
	}
}

func TestHasherAndInventory_ErrorAndTieBreakBoundaries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if _, err := ComputeFileHash(dir); err == nil {
		t.Fatal("expected ComputeFileHash on directory to fail")
	}

	blocker := filepath.Join(dir, "blocker")
	inv, err := NewLiteralInventory(filepath.Join(blocker, "sub", "inv.json"))
	if err != nil {
		t.Fatalf("NewLiteralInventory failed: %v", err)
	}
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	inv.Record("zeta-lit", "a.go", 1)
	inv.Record("zeta-lit", "b.go", 2)
	inv.Record("alpha-lit", "c.go", 1)
	inv.Record("alpha-lit", "d.go", 2)

	dups := inv.FindDuplicates()
	if len(dups) != 2 || dups[0].Literal != "alpha-lit" || dups[1].Literal != "zeta-lit" {
		t.Fatalf("expected alphabetical tie-break for equal counts, got %+v", dups)
	}
	if err := inv.Save(); err == nil {
		t.Fatal("expected Save to fail when parent path is a file")
	}
}

func TestEngine_InitStoragePathsAndLedgerNullFields(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	customStore := filepath.Join(dir, "custom-store")
	eng, err := NewEngine("", customStore, nil)
	if err != nil {
		t.Fatalf("NewEngine with empty repoRoot and custom store dir failed: %v", err)
	}
	if eng.StorageDir() != customStore {
		t.Fatalf("expected StorageDir=%s, got %s", customStore, eng.StorageDir())
	}

	corruptStore := filepath.Join(dir, "corrupt-inv-store")
	if err := fileutil.MkdirAll(corruptStore, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir corruptStore: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(corruptStore, "literal_inventory.json"), []byte("{bad"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt inventory: %v", err)
	}
	if _, err := NewEngine(dir, corruptStore, nil); err == nil {
		t.Fatal("expected NewEngine to fail with corrupt literal_inventory.json")
	}

	nullLedgerPath := filepath.Join(dir, "null_ledger.json")
	if err := fileutil.WriteFile(nullLedgerPath, []byte(`{"schema_version":"1.0.0"}`), paths.FilePerm644); err != nil {
		t.Fatalf("write null_ledger.json: %v", err)
	}
	engNull, err := NewEngine(dir, nullLedgerPath, nil)
	if err != nil {
		t.Fatalf("NewEngine with null maps ledger failed: %v", err)
	}
	ledger := engNull.GetLedger()
	if ledger.Files == nil || len(ledger.Classes) == 0 {
		t.Fatalf("expected initialized Files and Classes maps, got %+v", ledger)
	}

	blocker := filepath.Join(dir, "ledger_blocker")
	engBadSave, err := NewEngine(dir, filepath.Join(blocker, "sub", "ledger.json"), nil)
	if err != nil {
		t.Fatalf("NewEngine for SaveLedger failure setup failed: %v", err)
	}
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write ledger_blocker: %v", err)
	}
	if err := engBadSave.SaveLedger(); err == nil {
		t.Fatal("expected SaveLedger to fail when parent is a file")
	}
}

func TestEngine_PathContainmentAndExecutionFaults(t *testing.T) {
	t.Parallel()

	if isSubpath("relative/root", "/absolute/target") {
		t.Fatal("expected isSubpath to return false when filepath.Rel fails")
	}

	dir := t.TempDir()
	srcFile := filepath.Join(dir, "main.go")
	if err := fileutil.WriteFile(srcFile, []byte("package main\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	reg := NewCheckRegistry()
	reg.Register(CheckDefinition{
		ID:     "hardcoded-logic",
		Runner: &faultCheckRunner{err: errors.New("runner boom")},
	})

	eng, err := NewEngine(dir, filepath.Join(dir, ".matrix"), reg)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	ctx := context.Background()

	if _, _, err := eng.EvaluateFile(ctx, "   ", false); err == nil {
		t.Fatal("expected error for blank path")
	}

	entry, hit, err := eng.EvaluateFile(ctx, srcFile, false)
	if err != nil || hit {
		t.Fatalf("expected abs path inside root to evaluate (hit=false), got hit=%v err=%v", hit, err)
	}
	if entry.Checks["hardcoded-logic"].Evaluator != "runner_error" {
		t.Fatalf("expected runner_error evaluator, got %+v", entry.Checks["hardcoded-logic"])
	}

	if err := eng.RecordAgentCheck(srcFile, "anti-hardcoding-czar", CheckStatusPassed, "czar", "ok", nil); err != nil {
		t.Fatalf("RecordAgentCheck failed: %v", err)
	}
	entry2, _, err := eng.EvaluateFile(ctx, srcFile, true)
	if err != nil {
		t.Fatalf("EvaluateFile force failed: %v", err)
	}
	if entry2.Checks["anti-hardcoding-czar"].Status != CheckStatusPassed {
		t.Fatalf("expected unassigned passed check to be preserved on force re-eval, got %+v", entry2.Checks["anti-hardcoding-czar"])
	}

	missingRoot := filepath.Join(dir, "does-not-exist")
	engMissing, err := NewEngine(missingRoot, filepath.Join(dir, ".matrix2"), nil)
	if err != nil {
		t.Fatalf("NewEngine missingRoot failed: %v", err)
	}
	if _, _, err := engMissing.EvaluateFile(ctx, "a.go", false); err == nil {
		t.Fatal("expected EvaluateFile to fail on missing root")
	}
	if _, err := engMissing.EvaluateAll(ctx, false); err == nil {
		t.Fatal("expected EvaluateAll to fail on missing root")
	}
}

func TestEngine_ScorecardCarryoverAndEvaluateAllFaults(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	badFile := filepath.Join(dir, "bad.go")
	if err := fileutil.WriteFile(badFile, []byte("package bad\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad.go: %v", err)
	}
	gitDir := filepath.Join(dir, ".git")
	if err := fileutil.MkdirAll(gitDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(gitDir, "config.go"), []byte("package git\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write .git/config.go: %v", err)
	}
	if err := fileutil.Symlink(filepath.Join(dir, "nonexistent_target.go"), filepath.Join(dir, "broken.go")); err != nil {
		t.Fatalf("create broken symlink: %v", err)
	}

	reg := NewCheckRegistry()
	reg.Register(CheckDefinition{
		ID: "hardcoded-logic",
		Runner: &faultCheckRunner{
			res: CheckResult{
				CheckID:  "hardcoded-logic",
				Status:   CheckStatusFailed,
				Feedback: "bad literal",
				Findings: []Finding{{Line: 1, Severity: "error", RuleID: "R1", Message: "err"}},
			},
		},
	})
	eng, err := NewEngine(dir, filepath.Join(dir, ".matrix"), reg)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	prior := &FileScorecard{
		FilePath:  "bad.go",
		Dimension: DimensionHCODE,
		PolicyEvaluation: PolicyEvaluation{
			Remediation: &RemediationBlock{
				TechnicalDebtID: "TD-99",
				BacklogItemID:   "BLI-99",
				IssueID:         "ISS-99",
				Status:          "pending",
			},
		},
	}
	if !strings.Contains(prior.ToMarkdown(), "ISS-99") {
		t.Fatal("expected ToMarkdown to render IssueID")
	}
	if err := eng.SaveScorecard(prior); err != nil {
		t.Fatalf("SaveScorecard prior failed: %v", err)
	}

	summary, err := eng.EvaluateAll(context.Background(), true)
	if err != nil {
		t.Fatalf("EvaluateAll failed: %v", err)
	}
	if summary.ViolatingFiles != 1 {
		t.Fatalf("expected 1 violating file, got %+v", summary)
	}
	ledger := eng.GetLedger()
	if !strings.Contains(ledger.Files["bad.go"].Checks["hardcoded-logic"].Feedback, "TD-99") {
		t.Fatalf("expected prior remediation carried into feedback, got %q", ledger.Files["bad.go"].Checks["hardcoded-logic"].Feedback)
	}
}

func TestEngine_RecordStampNilChecksAndScorecardIOFaults(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	fPath := filepath.Join(dir, "sample.go")
	if err := fileutil.WriteFile(fPath, []byte("package sample\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}
	hash, err := ComputeFileHash(fPath)
	if err != nil {
		t.Fatalf("ComputeFileHash failed: %v", err)
	}

	eng, err := NewEngine(dir, filepath.Join(dir, ".matrix"), nil)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	if err := eng.RecordAgentCheck("missing.go", "chk", CheckStatusPassed, "agent", "ok", nil); err == nil {
		t.Fatal("expected RecordAgentCheck error on missing file")
	}

	eng.ledger.Files["sample.go"] = FileEntry{Path: "sample.go", ContentHash: hash, Checks: nil}
	if err := eng.RecordAgentCheck("sample.go", "custom-agent", CheckStatusPassed, "agent", "ok", nil); err != nil {
		t.Fatalf("RecordAgentCheck nil checks failed: %v", err)
	}
	recs := eng.Records()
	if len(recs) != 1 || recs[0].Dimension != DimensionCode("custom-agent") {
		t.Fatalf("expected Records dimension fallback to CheckID, got %+v", recs)
	}

	eng.ledger.Files["sample.go"] = FileEntry{Path: "sample.go", ContentHash: hash, Checks: nil}
	if _, err := eng.StampFileCheck(context.Background(), StampRequest{
		Path:      "sample.go",
		CheckID:   "custom-stamp",
		Status:    CheckStatusPassed,
		Evaluator: "tester",
	}); err != nil {
		t.Fatalf("StampFileCheck nil checks failed: %v", err)
	}

	sc1 := &FileScorecard{FilePath: "a.go", Dimension: DimensionHCODE, Findings: []Finding{{Line: 1, Severity: "warning", LiteralValue: "dup-lit"}}}
	if _, err := eng.EvaluateScorecard(context.Background(), sc1, false); err != nil {
		t.Fatalf("EvaluateScorecard sc1 failed: %v", err)
	}
	sc2 := &FileScorecard{FilePath: "b.go", Dimension: DimensionHCODE, Findings: []Finding{{Line: 2, Severity: "warning", LiteralValue: "dup-lit"}}}
	eval2, err := eng.EvaluateScorecard(context.Background(), sc2, false)
	if err != nil || eval2.Passed {
		t.Fatalf("expected duplicate literal violation in EvaluateScorecard, got eval=%+v err=%v", eval2, err)
	}

	blocker := filepath.Join(dir, "blocker_file")
	engIO, err := NewEngine(dir, filepath.Join(blocker, "store"), nil)
	if err != nil {
		t.Fatalf("NewEngine engIO failed: %v", err)
	}
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker_file: %v", err)
	}
	if _, err := engIO.StampFileCheck(context.Background(), StampRequest{
		Path:      "sample.go",
		CheckID:   "chk",
		Status:    CheckStatusPassed,
		Evaluator: "tester",
	}); err == nil {
		t.Fatal("expected StampFileCheck error when inventory save fails")
	}
	if _, err := engIO.EvaluateScorecard(context.Background(), &FileScorecard{FilePath: "a.go"}, false); err == nil {
		t.Fatal("expected EvaluateScorecard error when SaveScorecard fails")
	}
}
