package refactorcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/refactor"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	calcSrc  = "package calc\n\nfunc ComputeValue(n int) int { return n * 2 }\n\nfunc Helper() int { return ComputeValue(3) }\n"
	mainSrc  = "package main\n\nimport \"example.com/sample/calc\"\n\nfunc main() { _ = calc.ComputeValue(21) }\n"
	extraSrc = "package calc\n\nfunc Existing() int { return 1 }\n"
)

func writeRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":        "module example.com/sample\n\ngo 1.24\n",
		"calc/calc.go":  calcSrc,
		"calc/extra.go": extraSrc,
		"app/main.go":   mainSrc,
	}
	for rel, content := range files {
		full := filepath.Join(root, rel)
		if err := fileutil.MkdirAll(filepath.Dir(full), fileutil.StandardDirPerm); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteStandardFile(full, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		b, rerr := fileutil.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		out[p] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertSame(t *testing.T, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("file set changed: %d -> %d", len(before), len(after))
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("file %s changed during dry-run", k)
		}
	}
}

func execCmd(t *testing.T, root *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(args)
	err := root.Execute()
	return buf.String(), err
}

func newRoot() *cobra.Command {
	root := &cobra.Command{Use: "zqk", SilenceErrors: true}
	root.AddCommand(NewRefactorCmd(), NewImpactCmd())
	return root
}

func TestRenameDryRunDefaultLeavesFilesIdentical(t *testing.T) {
	t.Setenv("ZQK_ALLOW_FOREGROUND_GO_TEST", "1")
	dir := writeRepo(t)
	before := snapshot(t, dir)
	out, err := execCmd(t, newRoot(), "refactor", "rename", "ComputeValue", "Doubled", "--dir", dir)
	if err != nil {
		t.Fatalf("rename dry-run: %v", err)
	}
	var plan refactor.Plan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if !plan.DryRun || plan.Applied || len(plan.Changes) == 0 {
		t.Fatalf("expected dry-run plan with changes, got %+v", plan)
	}
	assertSame(t, before, snapshot(t, dir))
}

func TestRenameApplyWritesFiles(t *testing.T) {
	dir := writeRepo(t)
	out, err := execCmd(t, newRoot(), "refactor", "rename", "ComputeValue", "Doubled", "--dir", dir, "--apply")
	if err != nil {
		t.Fatalf("rename apply: %v", err)
	}
	var plan refactor.Plan
	if err := json.Unmarshal([]byte(out), &plan); err != nil || !plan.Applied {
		t.Fatalf("expected applied plan, err=%v plan=%+v", err, plan)
	}
	b, err := fileutil.ReadFile(filepath.Join(dir, "app", "main.go"))
	if err != nil {
		t.Fatalf("read app/main.go: %v", err)
	}
	if !strings.Contains(string(b), "calc.Doubled(21)") {
		t.Fatalf("main.go not updated: %s", b)
	}
}

func TestRenameUnknownSymbolTypedDiagnostic(t *testing.T) {
	dir := writeRepo(t)
	before := snapshot(t, dir)
	out, err := execCmd(t, newRoot(), "refactor", "rename", "NoSuchSymbol", "X", "--dir", dir)
	if err == nil {
		t.Fatal("expected non-zero exit for unknown symbol")
	}
	var re *refactor.RefactorError
	if !errors.As(err, &re) || re.Code != refactor.CodeRenameNoMatch {
		t.Fatalf("expected typed %s error, got %v", refactor.CodeRenameNoMatch, err)
	}
	var env ErrorEnvelope
	if jerr := json.Unmarshal([]byte(out), &env); jerr != nil || env.Error.Code != refactor.CodeRenameNoMatch {
		t.Fatalf("expected diagnostic envelope, err=%v out=%s", jerr, out)
	}
	assertSame(t, before, snapshot(t, dir))
}

func TestMoveDryRunAndApply(t *testing.T) {
	dir := writeRepo(t)
	before := snapshot(t, dir)
	if _, err := execCmd(t, newRoot(), "refactor", "move", "Helper", "calc/calc.go", "calc/extra.go", "--dir", dir, "-f", "table"); err != nil {
		t.Fatalf("move dry-run: %v", err)
	}
	assertSame(t, before, snapshot(t, dir))
	if _, err := execCmd(t, newRoot(), "refactor", "move", "Helper", "calc/calc.go", "calc/extra.go", "--dir", dir, "--apply"); err != nil {
		t.Fatalf("move apply: %v", err)
	}
	b, err := fileutil.ReadFile(filepath.Join(dir, "calc", "extra.go"))
	if err != nil {
		t.Fatalf("read calc/extra.go: %v", err)
	}
	if !strings.Contains(string(b), "func Helper()") {
		t.Fatalf("Helper not moved: %s", b)
	}
}

func TestMoveUnknownSymbolFails(t *testing.T) {
	dir := writeRepo(t)
	_, err := execCmd(t, newRoot(), "refactor", "move", "Nope", "calc/calc.go", "calc/extra.go", "--dir", dir)
	var re *refactor.RefactorError
	if !errors.As(err, &re) || re.Code != refactor.CodeMoveSymbolNotFound {
		t.Fatalf("expected %s, got %v", refactor.CodeMoveSymbolNotFound, err)
	}
}

func TestEditDryRunAppendAndInvalidAction(t *testing.T) {
	dir := writeRepo(t)
	before := snapshot(t, dir)
	out, err := execCmd(t, newRoot(), "refactor", "edit", "calc/extra.go", "--action", "append",
		"--template", "func Added() int { return 2 }", "--dir", dir, "-f", "yaml")
	if err != nil || !strings.Contains(out, "dry_run: true") {
		t.Fatalf("edit dry-run err=%v out=%s", err, out)
	}
	assertSame(t, before, snapshot(t, dir))
	if _, err := execCmd(t, newRoot(), "refactor", "edit", "calc/extra.go", "--action", "bogus", "--dir", dir); err == nil {
		t.Fatal("expected error for unsupported action")
	}
}

func TestEditReplaceApply(t *testing.T) {
	dir := writeRepo(t)
	if _, err := execCmd(t, newRoot(), "refactor", "edit", "calc/extra.go", "--target", "return 1",
		"--template", "return 7", "--dir", dir, "--apply"); err != nil {
		t.Fatalf("edit replace apply: %v", err)
	}
	b, err := fileutil.ReadFile(filepath.Join(dir, "calc", "extra.go"))
	if err != nil {
		t.Fatalf("read replaced calc/extra.go: %v", err)
	}
	if !strings.Contains(string(b), "return 7") {
		t.Fatalf("replace not applied: %s", b)
	}
	if _, err := execCmd(t, newRoot(), "refactor", "edit", "calc/extra.go", "--target", "absent",
		"--template", "x", "--dir", dir); err == nil {
		t.Fatal("expected EDIT_TARGET_NOT_FOUND")
	}
}

func TestImpactReport(t *testing.T) {
	dir := writeRepo(t)
	out, err := execCmd(t, newRoot(), "impact", "ComputeValue", "--dir", dir)
	if err != nil {
		t.Fatalf("impact: %v", err)
	}
	var rep ImpactReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if rep.BlastRadius.Declarations != 1 || rep.BlastRadius.References < 2 || rep.BlastRadius.FileCount != 2 {
		t.Fatalf("unexpected blast radius: %+v", rep.BlastRadius)
	}
	tbl, err := execCmd(t, newRoot(), "impact", "ComputeValue", "--dir", dir, "-f", "table")
	if err != nil || !strings.Contains(tbl, "declaration") {
		t.Fatalf("table err=%v out=%s", err, tbl)
	}
}

func TestImpactUnknownSymbolAndBadFormat(t *testing.T) {
	dir := writeRepo(t)
	_, err := execCmd(t, newRoot(), "impact", "Missing", "--dir", dir)
	var re *refactor.RefactorError
	if !errors.As(err, &re) || re.Code != refactor.CodeImpactNoDecl {
		t.Fatalf("expected %s, got %v", refactor.CodeImpactNoDecl, err)
	}
	if _, err := execCmd(t, newRoot(), "impact", "X", "--dir", dir, "-f", "xml"); err == nil {
		t.Fatal("expected error for unsupported format")
	}
	if _, err := execCmd(t, newRoot(), "impact", "X", "--dir", " "); err == nil {
		t.Fatal("expected error for blank dir")
	}
}

func TestMCPToolExposure(t *testing.T) {
	root := newRoot()
	tools := map[string]mcp.Tool{}
	for _, c := range mcp.DiscoverCLICommands(root) {
		if c.Command.RunE != nil {
			tool := mcp.ConvertCommandToMCPTool(c)
			tools[tool.Name] = tool
		}
	}
	for _, name := range []string{"zqk_refactor_rename", "zqk_refactor_move", "zqk_refactor_edit", "zqk_impact"} {
		if _, ok := tools[name]; !ok {
			t.Fatalf("missing MCP tool %s; have %v", name, keys(tools))
		}
	}
	rename := root.Commands()[0]
	for _, sub := range rename.Commands() {
		f := sub.Flags().Lookup(flagApply)
		if f == nil || f.DefValue != "false" {
			t.Fatalf("%s must default to dry-run (--apply=false)", sub.Name())
		}
	}
}

func TestPolyglotCLIRenameAndImpact(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "app.ts"), "// calcTotal comment\nexport function calcTotal(n: number): number { return n * 2; }\nexport const res = calcTotal(3);\n")
	mustWriteFile(t, filepath.Join(dir, "worker.py"), "# py_score comment\ndef py_score(v: int) -> int:\n    return v + 1\n\nval = py_score(5)\n")
	mustWriteFile(t, filepath.Join(dir, "lib.rs"), "// rust_score comment\npub fn rust_score<'a>(label: &'a str, v: i32) -> i32 {\n    let _raw = r#\"rust_score raw\"#;\n    let _ = label;\n    v + 1\n}\npub fn call_site<'a>(s: &'a str) -> i32 { rust_score(s, 5) }\n")

	tsImpact, err := execCmd(t, newRoot(), "impact", "calcTotal", "--dir", dir, "--lang", "ts")
	if err != nil || !strings.Contains(tsImpact, `"language": "typescript"`) {
		t.Fatalf("ts impact failed: err=%v out=%s", err, tsImpact)
	}
	if _, err := execCmd(t, newRoot(), "refactor", "rename", "calcTotal", "computeTotal", "--dir", dir, "--lang", "typescript", "--apply"); err != nil {
		t.Fatalf("ts rename apply failed: %v", err)
	}
	tsData, err := fileutil.ReadFile(filepath.Join(dir, "app.ts"))
	if err != nil || !strings.Contains(string(tsData), "export function computeTotal") || !strings.Contains(string(tsData), "// calcTotal comment") {
		t.Fatalf("unexpected ts file after rename: err=%v\n%s", err, string(tsData))
	}

	if _, err := execCmd(t, newRoot(), "refactor", "rename", "py_score", "score_value", "--dir", dir, "--lang", "py", "--apply"); err != nil {
		t.Fatalf("py rename apply failed: %v", err)
	}
	pyData, err := fileutil.ReadFile(filepath.Join(dir, "worker.py"))
	if err != nil || !strings.Contains(string(pyData), "def score_value") || !strings.Contains(string(pyData), "# py_score comment") {
		t.Fatalf("unexpected py file after rename: err=%v\n%s", err, string(pyData))
	}

	rsImpact, err := execCmd(t, newRoot(), "impact", "rust_score", "--dir", dir, "--lang", "rs")
	if err != nil || !strings.Contains(rsImpact, `"language": "rust"`) {
		t.Fatalf("rs impact failed: err=%v out=%s", err, rsImpact)
	}
	if _, err := execCmd(t, newRoot(), "refactor", "rename", "rust_score", "score_rust", "--dir", dir, "--lang", "rust", "--apply"); err != nil {
		t.Fatalf("rs rename apply failed: %v", err)
	}
	rsData, err := fileutil.ReadFile(filepath.Join(dir, "lib.rs"))
	if err != nil || !strings.Contains(string(rsData), "pub fn score_rust<'a>(label: &'a str") ||
		!strings.Contains(string(rsData), "// rust_score comment") ||
		!strings.Contains(string(rsData), `r#"rust_score raw"#`) {
		t.Fatalf("unexpected rs file after rename: err=%v\n%s", err, string(rsData))
	}
}

func mustWriteFile(t *testing.T, p, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(p), fileutil.StandardDirPerm); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := fileutil.WriteStandardFile(p, []byte(content)); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func TestRefactorAndImpact_SessionAndStorageOptional(t *testing.T) {
	refactorCmd := NewRefactorCmd()
	impactCmd := NewImpactCmd()
	cmds := append([]*cobra.Command{refactorCmd, impactCmd}, refactorCmd.Commands()...)
	for _, cmd := range cmds {
		if !cli.SessionOptional(cmd) {
			t.Fatalf("%s must declare SessionOptional=true", cmd.CommandPath())
		}
		if cmd.Annotations[cli.AnnRequiresStorage] != "false" {
			t.Fatalf("%s must set %s=false, got %q", cmd.CommandPath(), cli.AnnRequiresStorage, cmd.Annotations[cli.AnnRequiresStorage])
		}
		if cmd.Annotations[cli.AnnRequiresSession] != "false" {
			t.Fatalf("%s must set %s=false, got %q", cmd.CommandPath(), cli.AnnRequiresSession, cmd.Annotations[cli.AnnRequiresSession])
		}
		if cmd.Annotations[cli.AnnRequiresSchedulerCheck] != "false" {
			t.Fatalf("%s must set %s=false, got %q", cmd.CommandPath(), cli.AnnRequiresSchedulerCheck, cmd.Annotations[cli.AnnRequiresSchedulerCheck])
		}
	}
}

func keys(m map[string]mcp.Tool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestRefactorTables_PinLayout(t *testing.T) {
	t.Parallel()
	var plan bytes.Buffer
	err := renderPlanTable(&plan, &refactor.Plan{
		Language:  "go",
		Operation: "rename",
		Root:      "/repo",
		Changes: []refactor.Change{
			{File: "calc/calc.go", Kind: "rename", Description: "ComputeValue -> Compute", DiffPreview: "-a\n+b"},
			{File: "main.go", Kind: "rename", Description: "call site"},
		},
		Diagnostics: []refactor.Diagnostic{{Severity: "warning", Code: "R100", Message: "shadowed"}},
	})
	if err != nil {
		t.Fatalf("renderPlanTable: %v", err)
	}
	var impact bytes.Buffer
	err = renderImpactTable(&impact, &ImpactReport{
		ImpactResult: &refactor.ImpactResult{
			Language:     "go",
			Symbol:       "ComputeValue",
			Declarations: []refactor.Match{{File: "calc/calc.go", Line: 3, Column: 6, Content: " func ComputeValue(n int) int "}},
			CallSites:    []refactor.Match{{File: "main.go", Line: 12, Column: 9, Content: "ComputeValue(3)"}},
		},
		BlastRadius: ImpactSummary{Declarations: 1, CallSites: 1, FileCount: 2},
	})
	if err != nil {
		t.Fatalf("renderImpactTable: %v", err)
	}
	const wantPlan = "go rename (dry-run, root /repo)\n" +
		"FILE          KIND    DESCRIPTION\n" +
		"calc/calc.go  rename  ComputeValue -> Compute\n" +
		"main.go       rename  call site\n" +
		"\n--- calc/calc.go\n-a\n+b\n" +
		"warning [R100] shadowed\n"
	const wantImpact = "impact of ComputeValue (go): 1 declaration(s), 0 reference(s), 1 call site(s) across 2 file(s)\n" +
		"ROLE         LOCATION          CONTENT\n" +
		"declaration  calc/calc.go:3:6  func ComputeValue(n int) int\n" +
		"call         main.go:12:9      ComputeValue(3)\n"
	if plan.String() != wantPlan {
		t.Errorf("plan table:\n got: %q\nwant: %q", plan.String(), wantPlan)
	}
	if impact.String() != wantImpact {
		t.Errorf("impact table:\n got: %q\nwant: %q", impact.String(), wantImpact)
	}
}
