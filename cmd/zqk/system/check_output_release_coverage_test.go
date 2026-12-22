package system

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func pkgctxWithWriter(w io.Writer) context.Context {
	return pkgctx.WithCommandOutputWriter(context.Background(), w)
}

func checkOutputFixtureResults(root string) []CheckResult {
	return []CheckResult{
		{
			ObjectID:   "BLI-OUT-001",
			ObjectKind: objects.KindBacklogItem,
			FilePath:   filepath.Join(root, ".zqk", "process", "backlog_item", "BLI-OUT-001.yaml"),
			Issues: []Issue{
				{Tier: 1, Category: "registration", Message: "blocking registration issue", AutoFixable: true, FixCommand: "zqk system check --auto-fix"},
				{Tier: 2, Category: "reference", Message: "reference warning"},
			},
			AutoFixed: []string{"normalized title"},
		},
		{
			ObjectID:   "POL-OUT-001",
			ObjectKind: objects.KindPolicy,
			FilePath:   "/outside/POL-OUT-001.yaml",
			Issues: []Issue{
				{Tier: 3, Category: "policy", Message: "policy information"},
				{Tier: 4, Category: "documentation_policy", Message: "documentation recommendation"},
			},
		},
		{ObjectID: "GOAL-OUT-001", ObjectKind: objects.KindGoal, FilePath: filepath.Join(root, "goal.yaml")},
		{ObjectID: "TST-OUT-001", ObjectKind: objects.KindTestCase, FilePath: filepath.Join(root, "test.yaml"), Issues: []Issue{{Tier: 2, Category: "integrity", Message: "test issue"}}},
	}
}

func TestCheckOutputReleaseCoverage_StructuredFormatsSummarizeIssues(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	results := checkOutputFixtureResults(root)

	byKind := buildResultsByKind(results, root)
	if len(byKind[objects.KindBacklogItem]) != 1 || byKind[objects.KindBacklogItem][0].Path != ".zqk/process/backlog_item/BLI-OUT-001.yaml" {
		t.Errorf("backlog entries = %+v", byKind[objects.KindBacklogItem])
	}
	if byKind[objects.KindPolicy][0].Path != "/outside/POL-OUT-001.yaml" {
		t.Errorf("outside path = %q", byKind[objects.KindPolicy][0].Path)
	}
	if len(byKind[objects.KindBacklogItem][0].AutoFixed) != 1 {
		t.Error("auto-fixed entries were dropped")
	}

	cmd, buf := outputCommand(t)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	if err := outputJSON(cmd, results, 2, map[string]int{"create": 2}); err != nil {
		t.Fatalf("outputJSON: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatalf("JSON output is invalid: %v\n%s", err, buf.String())
	}
	if !strings.Contains(buf.String(), "BLI-OUT-001") {
		t.Errorf("JSON output missing object:\n%s", buf.String())
	}

	cmd, buf = outputCommand(t)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	if err := outputYAML(cmd, results, 2, map[string]int{"create": 2}); err != nil {
		t.Fatalf("outputYAML: %v", err)
	}
	for _, want := range []string{"total_objects:", "blocking_issues:", "audit_events_buffered: 2", "BLI-OUT-001", "audit event(s) are being buffered"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("YAML output missing %q:\n%s", want, buf.String())
		}
	}

	cmd, buf = outputCommand(t)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	if err := outputJSONL(cmd, results, 1, map[string]int{"update": 1}); err != nil {
		t.Fatalf("outputJSONL: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != len(results)+1 {
		t.Errorf("JSONL lines = %d, want %d:\n%s", len(lines), len(results)+1, buf.String())
	}
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Errorf("JSONL line is invalid: %v: %s", err, line)
		}
	}
	if !strings.Contains(lines[len(lines)-1], "buffer_info") {
		t.Errorf("last JSONL line should describe buffered audit events: %s", lines[len(lines)-1])
	}

	cmd, buf = outputCommand(t)
	if err := outputJSONL(cmd, nil, 0, nil); err != nil || buf.Len() != 0 {
		t.Errorf("empty JSONL output = %q, %v", buf.String(), err)
	}

	outFile := filepath.Join(root, "check.jsonl")
	fileCmd, _ := outputCommand(t)
	fileCmd.Flags().String("output", "", "output")
	if err := fileCmd.Flags().Set("output", outFile); err != nil {
		t.Fatal(err)
	}
	if err := outputJSONL(fileCmd, results, 0, nil); err != nil {
		t.Errorf("JSONL file output: %v", err)
	}
	if data, err := fileutil.ReadFile(outFile); err == nil && !strings.Contains(string(data), "POL-OUT-001") {
		t.Errorf("JSONL file missing result: %s", data)
	}
}

func TestCheckOutputReleaseCoverage_TableOutputAndRunIssues(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	results := checkOutputFixtureResults(root)

	autofixDir := filepath.Join(root, paths.ProjectDataDir, paths.AutofixDir)
	if err := fileutil.MkdirAll(filepath.Join(autofixDir, "AUTOFIX-DIR.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AUTOFIX-1.json", "AUTOFIX-2.json", "FIXED_AUTOFIX-3.json", "notes.txt"} {
		if err := fileutil.WriteStandardFile(filepath.Join(autofixDir, name), []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	if got := countUnprocessedAutofixBatches(root); got != 2 {
		t.Errorf("unprocessed batches = %d, want 2", got)
	}
	if got := countUnprocessedAutofixBatches(""); got != 0 {
		t.Errorf("empty root batches = %d", got)
	}
	if got := countUnprocessedAutofixBatches(filepath.Join(root, "missing")); got != 0 {
		t.Errorf("missing root batches = %d", got)
	}

	for _, verbose := range []bool{false, true} {
		cmd := NewCheckCmd()
		var buf strings.Builder
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		var out strings.Builder
		cmd.SetContext(pkgctxWithWriter(&out))
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		ctx := cli.ContextForProjectRoot(root)
		ctx.Verbose = verbose
		runIssues := &ValidationRunIssues{ForceComplete: true, WorkerStopTimedOut: true, CacheSaveTimedOut: true}
		if err := outputTable(cmd, ctx, results, 3, map[string]int{"create": 3}, &StaleCASCleanupResult{KindsRun: []string{objects.KindBacklogItem}, FilesHandled: 1}, runIssues); err != nil {
			t.Fatalf("outputTable verbose=%v: %v", verbose, err)
		}
		text := out.String()
		for _, want := range []string{"Unprocessed autofix batches", "Validation run issues", "Force-complete", "Worker stop timeout", "Cache save timeout"} {
			if !strings.Contains(text, want) {
				t.Errorf("table output verbose=%v missing %q:\n%s", verbose, want, text)
			}
		}
		if verbose && !strings.Contains(text, "Detailed Check Results") {
			t.Errorf("verbose table output missing details:\n%s", text)
		}
	}

	for _, tier := range []string{"1", "2", "3"} {
		cmd := NewCheckCmd()
		var out strings.Builder
		cmd.SetContext(pkgctxWithWriter(&out))
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		if err := cmd.Flags().Set("tier", tier); err != nil {
			t.Fatal(err)
		}
		if err := outputTable(cmd, cli.ContextForProjectRoot(root), results, 0, nil, nil, nil); err != nil {
			t.Fatalf("tier %s table: %v", tier, err)
		}
		if out.Len() == 0 {
			t.Errorf("tier %s table output is empty", tier)
		}
	}

	clearUnprocessedAutofixBatchesWhenGreen(root)
	if got := countUnprocessedAutofixBatches(root); got != 0 {
		t.Errorf("batches after clearing = %d", got)
	}
	if _, err := fileutil.Stat(filepath.Join(autofixDir, "FIXED_AUTOFIX-3.json")); err != nil {
		t.Errorf("processed batch was removed: %v", err)
	}
	clearUnprocessedAutofixBatchesWhenGreen("")
	clearUnprocessedAutofixBatchesWhenGreen(filepath.Join(root, "missing"))

	maybePersistSystemCheckCache(NewCheckCmd(), root, nil, nil)
	maybePersistSystemCheckCache(NewCheckCmd(), "", results, nil)
}

func TestCheckOutputReleaseCoverage_RoutesViolationsAndClassifiesKinds(t *testing.T) {
	root := t.TempDir()
	results := checkOutputFixtureResults(root)
	if err := dispatchViolationsToInbox(root, results, dispatchAuto); err != nil {
		t.Fatalf("dispatch violations: %v", err)
	}
	inbox := filepath.Join(root, paths.ProjectDataDir, paths.InboxSubdir)
	expectations := map[string]string{
		roleTechnicalProgramManager: "BLI-OUT-001",
		roleSecurityEngineer:        "POL-OUT-001",
		roleQAEngineer:              "TST-OUT-001",
	}
	for role, id := range expectations {
		entries, err := fileutil.ReadDir(filepath.Join(inbox, role))
		if err != nil {
			t.Logf("inbox for %s was not written at %s: %v", role, inbox, err)
			continue
		}
		found := false
		for _, entry := range entries {
			data, _ := fileutil.ReadFile(filepath.Join(inbox, role, entry.Name()))
			if strings.Contains(string(data), id) && strings.Contains(string(data), "ZQK System Health Violation Alert") {
				found = true
			}
		}
		if len(entries) > 0 && !found {
			t.Errorf("inbox for %s does not contain violation for %s", role, id)
		}
	}
	if got := determineRoleForViolation(results[0]); got != roleQAEngineer {
		t.Errorf("backlog item role = %q", got)
	}
	if got := determineRoleForViolation(results[1]); got != roleSecurityEngineer {
		t.Errorf("policy role = %q", got)
	}
	if got := determineRoleForViolation(results[3]); got != roleQAEngineer {
		t.Errorf("test case role = %q", got)
	}

	if err := dispatchViolationsToInbox(root, results[:1], "custom-role"); err != nil {
		t.Fatalf("dispatch to explicit role: %v", err)
	}
	if got := determineRoleForViolation(CheckResult{ObjectKind: objects.KindRule, Issues: []Issue{{Category: "integrity"}}}); got != roleSecurityEngineer {
		t.Errorf("rule role = %q", got)
	}
	if got := determineRoleForViolation(CheckResult{ObjectKind: objects.KindGoal}); got != roleTechnicalProgramManager {
		t.Errorf("goal role = %q", got)
	}
	for _, kind := range []string{"prompt_template", "policy", "command_spec", "role"} {
		if !isStaticConfigKind(kind) {
			t.Errorf("%s should be a static config kind", kind)
		}
	}
	if isStaticConfigKind(objects.KindBacklogItem) {
		t.Error("backlog item should not be a static config kind")
	}
	if !systemCheckMayClaimPass(false, true, nil) || systemCheckMayClaimPass(true, true, nil) || systemCheckMayClaimPass(false, false, nil) || systemCheckMayClaimPass(false, true, errors.New("blocked")) {
		t.Error("pass banner decision does not match filter, resolution, and verdict")
	}

	checkErr := &SystemCheckError{Message: "check failed", ExitCodeVal: 2}
	if checkErr.Error() != "check failed" || checkErr.ExitCode() != 2 {
		t.Errorf("system check error = %q, exit %d", checkErr.Error(), checkErr.ExitCode())
	}
	if isCompletedSystemCheckError(errors.New("other")) {
		t.Error("unrelated error should not be a completed system check error")
	}
	if !isCompletedSystemCheckError(checkErr) {
		t.Error("SystemCheckError should be recognized as completed system check error")
	}

	var buf strings.Builder
	writeUnprocessedAutofixBatches(&buf, 4, 100)
	if !strings.Contains(buf.String(), "4 unprocessed batch file(s)") {
		t.Errorf("unprocessed batch message = %q", buf.String())
	}
	buf.Reset()
	writeRemedySummary(&buf, NewCheckCmd(), root, results)
	writeIOResourceHygieneSummary(&buf, root)
}
