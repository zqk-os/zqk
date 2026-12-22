package refactor

import (
	"context"
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

type stubProvider struct {
	lang string
	exts []string
}

func (s *stubProvider) Language() string     { return s.lang }
func (s *stubProvider) Extensions() []string { return s.exts }
func (s *stubProvider) PlanRename(_ context.Context, req RenameRequest) (*Plan, error) {
	return &Plan{Language: s.lang, Operation: OperationRename, Root: req.Root, DryRun: true}, nil
}
func (s *stubProvider) PlanMove(_ context.Context, req MoveRequest) (*Plan, error) {
	return &Plan{Language: s.lang, Operation: OperationMove, Root: req.Root, DryRun: true}, nil
}
func (s *stubProvider) PlanEdit(_ context.Context, req EditRequest) (*Plan, error) {
	return &Plan{Language: s.lang, Operation: OperationEdit, Root: req.Root, DryRun: true}, nil
}
func (s *stubProvider) AnalyzeImpact(_ context.Context, req ImpactRequest) (*ImpactResult, error) {
	return &ImpactResult{Language: s.lang, Symbol: req.Symbol}, nil
}

func writeFixtureFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := fileutil.MkdirAll(filepath.Dir(full), fileutil.StandardDirPerm); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := fileutil.WriteStandardFile(full, []byte(content)); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func createSampleGoRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixtureFile(t, root, "go.mod", "module example.com/sample\n\ngo 1.24\n")
	writeFixtureFile(t, root, "pkg/calc/calc.go", `package calc

// ComputeValue doubles the input value.
func ComputeValue(n int) int {
	return n * 2
}

// HelperFunc stays in calc.go.
func HelperFunc() int {
	return ComputeValue(3)
}
`)
	writeFixtureFile(t, root, "pkg/calc/extra.go", `package calc

func ExistingExtra() int {
	return 1
}
`)
	writeFixtureFile(t, root, "cmd/app/main.go", `package main

import (
	"fmt"

	"example.com/sample/pkg/calc"
)

func main() {
	v := calc.ComputeValue(21)
	fmt.Println(v)
}
`)
	return root
}

func TestRegistry_RegisterResolveAndConcurrency(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(nil); err == nil {
		t.Fatal("expected error registering nil provider")
	}
	if err := reg.Register(&stubProvider{lang: "  ", exts: []string{".ts"}}); err == nil {
		t.Fatal("expected error registering blank language provider")
	}

	tsProvider := &stubProvider{lang: LanguageTypeScript, exts: []string{"ts", ".tsx"}}
	if err := reg.Register(NewGoProvider()); err != nil {
		t.Fatalf("register go provider: %v", err)
	}
	if err := reg.Register(tsProvider); err != nil {
		t.Fatalf("register ts provider: %v", err)
	}

	if got := reg.Languages(); len(got) != 2 || got[0] != LanguageGo || got[1] != LanguageTypeScript {
		t.Fatalf("unexpected languages: %v", got)
	}
	if got := reg.Extensions(); len(got) != 3 || got[0] != ExtGo || got[1] != ".ts" || got[2] != ".tsx" {
		t.Fatalf("unexpected extensions: %v", got)
	}

	p, err := reg.Resolve("", "web/index.tsx")
	if err != nil || p.Language() != LanguageTypeScript {
		t.Fatalf("expected typescript provider by path, got %v err=%v", p, err)
	}
	p, err = reg.Resolve("GO", "")
	if err != nil || p.Language() != LanguageGo {
		t.Fatalf("expected go provider by language, got %v err=%v", p, err)
	}
	if _, err := reg.Resolve("cobol", ""); err == nil {
		t.Fatal("expected error for unregistered language")
	} else {
		diag := ToDiagnostic(err)
		if diag.Code != CodeUnsupportedLanguage || diag.Kind != KindUnsupportedLanguage {
			t.Fatalf("unexpected diagnostic: %+v", diag)
		}
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		goroutinelabels.NewGoroutine("refactor.test", "concurrent registry reads").StartSimple(func() {
			defer wg.Done()
			if _, ok := reg.Provider(LanguageGo); !ok {
				t.Errorf("expected registered go provider")
			}
			if _, ok := reg.ProviderForPath("foo.ts"); !ok {
				t.Errorf("expected registered ts provider for foo.ts")
			}
			if len(reg.Languages()) == 0 || len(reg.Extensions()) == 0 {
				t.Errorf("expected registered languages and extensions")
			}
		})
	}
	wg.Wait()
}

func TestGoProvider_PlanAndApplyRename(t *testing.T) {
	root := createSampleGoRepo(t)
	reg := DefaultRegistry()

	// Dry-run by default: must not modify files on disk.
	plan, err := reg.ExecuteRename(context.Background(), RenameRequest{
		Root:    root,
		Symbol:  "ComputeValue",
		NewName: "DoubleValue",
	})
	if err != nil {
		t.Fatalf("dry-run rename failed: %v", err)
	}
	if !plan.DryRun || plan.Applied {
		t.Fatalf("expected dry-run plan, got DryRun=%v Applied=%v", plan.DryRun, plan.Applied)
	}
	if len(plan.Changes) != 2 {
		t.Fatalf("expected 2 changed files, got %d: %+v", len(plan.Changes), plan.Changes)
	}

	calcBytes, err := fileutil.ReadFile(filepath.Join(root, "pkg/calc/calc.go"))
	if err != nil {
		t.Fatalf("read calc.go: %v", err)
	}
	if !strings.Contains(string(calcBytes), "ComputeValue") {
		t.Fatal("dry-run unexpectedly mutated calc.go on disk")
	}

	// Explicit Apply=true: must atomically update both files.
	appliedPlan, err := reg.ExecuteRename(context.Background(), RenameRequest{
		Root:    root,
		Symbol:  "ComputeValue",
		NewName: "DoubleValue",
		Apply:   true,
	})
	if err != nil {
		t.Fatalf("apply rename failed: %v", err)
	}
	if appliedPlan.DryRun || !appliedPlan.Applied {
		t.Fatalf("expected applied plan, got DryRun=%v Applied=%v", appliedPlan.DryRun, appliedPlan.Applied)
	}

	calcAfter, err := fileutil.ReadFile(filepath.Join(root, "pkg/calc/calc.go"))
	if err != nil {
		t.Fatalf("read calc.go after apply: %v", err)
	}
	mainAfter, err := fileutil.ReadFile(filepath.Join(root, "cmd/app/main.go"))
	if err != nil {
		t.Fatalf("read main.go after apply: %v", err)
	}
	if !strings.Contains(string(calcAfter), "func DoubleValue") || !strings.Contains(string(mainAfter), "calc.DoubleValue(21)") {
		t.Fatalf("rename did not propagate cleanly:\ncalc.go:\n%s\nmain.go:\n%s", string(calcAfter), string(mainAfter))
	}
}

func TestGoProvider_RenameErrors(t *testing.T) {
	root := createSampleGoRepo(t)
	provider := NewGoProvider()

	if _, err := provider.PlanRename(context.Background(), RenameRequest{Root: root, Symbol: "", NewName: "X"}); err == nil {
		t.Fatal("expected error for blank symbol")
	} else if diag := ToDiagnostic(err); diag.Code != CodeRenameSymbolRequired {
		t.Fatalf("expected %s, got %s", CodeRenameSymbolRequired, diag.Code)
	}

	if _, err := provider.PlanRename(context.Background(), RenameRequest{Root: root, Symbol: "DoesNotExist", NewName: "X"}); err == nil {
		t.Fatal("expected error for missing symbol")
	} else if diag := ToDiagnostic(err); diag.Code != CodeRenameNoMatch {
		t.Fatalf("expected %s, got %s", CodeRenameNoMatch, diag.Code)
	}

	// Create duplicate symbol in another package to verify ambiguity & disambiguation.
	writeFixtureFile(t, root, "pkg/other/other.go", "package other\n\nfunc ComputeValue() int { return 0 }\n")
	if _, err := provider.PlanRename(context.Background(), RenameRequest{Root: root, Symbol: "ComputeValue", NewName: "Renamed"}); err == nil {
		t.Fatal("expected ambiguous match error")
	} else if diag := ToDiagnostic(err); diag.Code != CodeRenameAmbiguous {
		t.Fatalf("expected %s, got %s", CodeRenameAmbiguous, diag.Code)
	}

	// Disambiguate with DeclFile + SymbolKind.
	plan, err := provider.PlanRename(context.Background(), RenameRequest{
		Root:       root,
		Symbol:     "ComputeValue",
		NewName:    "OtherCompute",
		DeclFile:   "pkg/other/other.go",
		SymbolKind: SymbolKindFunction,
	})
	if err != nil {
		t.Fatalf("disambiguated rename failed: %v", err)
	}
	if len(plan.Changes) != 1 || plan.Changes[0].File != "pkg/other/other.go" {
		t.Fatalf("unexpected disambiguated changes: %+v", plan.Changes)
	}
}

func TestGoProvider_PlanAndApplyMove(t *testing.T) {
	root := createSampleGoRepo(t)
	reg := DefaultRegistry()

	// Cross-package move must fail closed.
	if _, err := reg.ExecuteMove(context.Background(), MoveRequest{
		Root:     root,
		Symbol:   "HelperFunc",
		FromFile: "pkg/calc/calc.go",
		ToFile:   "cmd/app/main.go",
	}); err == nil {
		t.Fatal("expected package mismatch error")
	} else if diag := ToDiagnostic(err); diag.Code != CodeMovePackageMismatch {
		t.Fatalf("expected %s, got %s", CodeMovePackageMismatch, diag.Code)
	}

	// Path traversal must fail closed.
	if _, err := reg.ExecuteMove(context.Background(), MoveRequest{
		Root:     root,
		Symbol:   "HelperFunc",
		FromFile: "../escape.go",
		ToFile:   "pkg/calc/extra.go",
	}); err == nil {
		t.Fatal("expected path traversal error")
	} else if diag := ToDiagnostic(err); diag.Code != CodePathOutsideRoot {
		t.Fatalf("expected %s, got %s", CodePathOutsideRoot, diag.Code)
	}

	// Valid same-package move with apply.
	plan, err := reg.ExecuteMove(context.Background(), MoveRequest{
		Root:     root,
		Symbol:   "HelperFunc",
		FromFile: "pkg/calc/calc.go",
		ToFile:   "pkg/calc/extra.go",
		Apply:    true,
	})
	if err != nil {
		t.Fatalf("move failed: %v", err)
	}
	if !plan.Applied || len(plan.Changes) != 2 {
		t.Fatalf("unexpected move plan: %+v", plan)
	}

	extraBytes, err := fileutil.ReadFile(filepath.Join(root, "pkg/calc/extra.go"))
	if err != nil {
		t.Fatalf("read extra.go: %v", err)
	}
	calcBytes, err := fileutil.ReadFile(filepath.Join(root, "pkg/calc/calc.go"))
	if err != nil {
		t.Fatalf("read calc.go: %v", err)
	}
	if !strings.Contains(string(extraBytes), "func HelperFunc()") || strings.Contains(string(calcBytes), "func HelperFunc()") {
		t.Fatalf("move did not transfer declaration cleanly:\ncalc.go:\n%s\nextra.go:\n%s", string(calcBytes), string(extraBytes))
	}
}

func TestGoProvider_PlanAndApplyEdit(t *testing.T) {
	root := createSampleGoRepo(t)
	reg := DefaultRegistry()

	// Empty edits rejected.
	if _, err := reg.ExecuteEdit(context.Background(), EditRequest{Root: root}); err == nil {
		t.Fatal("expected error for empty edits")
	} else if diag := ToDiagnostic(err); diag.Code != CodeEditEmpty {
		t.Fatalf("expected %s, got %s", CodeEditEmpty, diag.Code)
	}

	// Multi-edit (replace + append) on the same file.
	plan, err := reg.ExecuteEdit(context.Background(), EditRequest{
		Root: root,
		Edits: []EditInstruction{
			{
				File:     "pkg/calc/extra.go",
				Action:   EditActionReplace,
				Target:   "return 1",
				Template: "return 42",
			},
			{
				File:     "pkg/calc/extra.go",
				Action:   EditActionAppend,
				Template: "// appended comment",
			},
		},
		Apply: true,
	})
	if err != nil {
		t.Fatalf("edit failed: %v", err)
	}
	if !plan.Applied || len(plan.Changes) != 2 {
		t.Fatalf("unexpected edit plan: %+v", plan)
	}

	out, err := fileutil.ReadFile(filepath.Join(root, "pkg/calc/extra.go"))
	if err != nil {
		t.Fatalf("read extra.go: %v", err)
	}
	text := string(out)
	if !strings.Contains(text, "return 42") || !strings.Contains(text, "// appended comment") {
		t.Fatalf("edits not reflected in file:\n%s", text)
	}
}

func TestGoProvider_AnalyzeImpact(t *testing.T) {
	root := createSampleGoRepo(t)
	reg := DefaultRegistry()

	res, err := reg.AnalyzeImpact(context.Background(), ImpactRequest{
		Root:   root,
		Symbol: "ComputeValue",
	})
	if err != nil {
		t.Fatalf("analyze impact failed: %v", err)
	}
	if res.Language != LanguageGo || res.Symbol != "ComputeValue" {
		t.Fatalf("unexpected impact header: %+v", res)
	}
	if len(res.Declarations) != 1 {
		t.Fatalf("expected 1 declaration, got %+v", res.Declarations)
	}
	if len(res.References) != 2 {
		t.Fatalf("expected 2 references (calc.go + main.go), got %+v", res.References)
	}
	if len(res.CallSites) != 2 {
		t.Fatalf("expected 2 call sites (direct + selector), got %+v", res.CallSites)
	}
}

func TestGoEngine_HealthAndDiagnostics(t *testing.T) {
	root := createSampleGoRepo(t)
	if err := CheckRepositoryHealth(context.Background(), root); err != nil {
		t.Fatalf("expected healthy repo, got: %v", err)
	}

	eng := NewGoEngine()
	if _, err := eng.ParseFile(filepath.Join(root, "pkg/calc/calc.go")); err != nil {
		t.Fatalf("expected valid parse: %v", err)
	}

	diag := ToDiagnostic(errors.New("generic failure"))
	if diag.Code != CodeUnclassified || diag.Kind != KindInternalInvariant {
		t.Fatalf("unexpected generic diagnostic: %+v", diag)
	}
}

func TestRefactorError_ErrorUnwrapAndToDiagnosticNil(t *testing.T) {
	t.Parallel()

	noCause := &RefactorError{Kind: KindConflictError, Code: CodeEditEmpty, Message: "empty"}
	if got := noCause.Error(); got != "ConflictError (EDIT_EMPTY): empty" {
		t.Fatalf("unexpected Error(): %q", got)
	}
	if noCause.Unwrap() != nil {
		t.Fatalf("expected nil Unwrap(), got %v", noCause.Unwrap())
	}

	rootCause := errors.New("disk full")
	withCause := &RefactorError{Kind: KindIOError, Code: CodeUnclassified, Message: "write failed", Cause: rootCause}
	if !strings.Contains(withCause.Error(), "disk full") {
		t.Fatalf("expected cause in Error(): %q", withCause.Error())
	}
	if !errors.Is(withCause, rootCause) {
		t.Fatal("expected errors.Is to unwrap RefactorError cause")
	}
	if zero := ToDiagnostic(nil); zero.Code != "" || zero.Message != "" {
		t.Fatalf("expected zero Diagnostic for nil error, got %+v", zero)
	}
}

func TestGoEngine_ParseFilesHealthAndFallbacks(t *testing.T) {
	t.Parallel()

	root := createSampleGoRepo(t)
	// Add .git directory with a .go file that GoFiles must skip, plus a non-.go file.
	writeFixtureFile(t, root, ".git/ignored.go", "package ignored\n")
	writeFixtureFile(t, root, "README.md", "# sample\n")

	// Zero-value GoEngine (nil Fset) parses valid file and returns typed error on broken Go.
	var zeroEng GoEngine
	if _, err := zeroEng.ParseFile(filepath.Join(root, "pkg/calc/calc.go")); err != nil {
		t.Fatalf("ParseFile with nil Fset failed: %v", err)
	}
	badFile := writeFixtureFile(t, root, "broken_tmp.go", "package broken\nfunc (\n")
	if _, err := zeroEng.ParseFile(badFile); err == nil {
		t.Fatal("expected parse error for malformed Go file")
	} else if diag := ToDiagnostic(err); diag.Code != CodeGoParseFailed {
		t.Fatalf("expected %s, got %s", CodeGoParseFailed, diag.Code)
	}
	if err := fileutil.Remove(badFile); err != nil {
		t.Fatalf("remove broken_tmp.go: %v", err)
	}

	// GoFiles skips .git and respects canceled context and missing root.
	files, err := GoFiles(context.Background(), root)
	if err != nil {
		t.Fatalf("GoFiles failed: %v", err)
	}
	for _, f := range files {
		if strings.Contains(f, ".git") {
			t.Fatalf("GoFiles did not skip .git: %s", f)
		}
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := GoFiles(canceledCtx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from GoFiles, got %v", err)
	}
	missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := GoFiles(context.Background(), missingRoot); err == nil {
		t.Fatal("expected error from GoFiles on missing root")
	}
	if err := parseOnlyHealth(context.Background(), missingRoot); err == nil {
		t.Fatal("expected error from parseOnlyHealth on missing root")
	}

	// Repo with type error (syntactically valid) falls back to parseOnlyHealth == nil.
	typeErrRoot := t.TempDir()
	writeFixtureFile(t, typeErrRoot, "go.mod", "module example.com/te\n\ngo 1.24\n")
	writeFixtureFile(t, typeErrRoot, "main.go", "package main\n\nfunc main() { var x int = \"bad\"; _ = x }\n")
	if err := CheckRepositoryHealth(context.Background(), typeErrRoot); err != nil {
		t.Fatalf("expected parse-only fallback to succeed on type-only error, got %v", err)
	}

	// Repo with syntax error fails CheckRepositoryHealth with CodePreflightTypecheck.
	syntaxErrRoot := t.TempDir()
	writeFixtureFile(t, syntaxErrRoot, "go.mod", "module example.com/se\n\ngo 1.24\n")
	writeFixtureFile(t, syntaxErrRoot, "main.go", "package main\nfunc (\n")
	if err := CheckRepositoryHealth(context.Background(), syntaxErrRoot); err == nil {
		t.Fatal("expected CheckRepositoryHealth failure on syntax error")
	} else if diag := ToDiagnostic(err); diag.Code != CodePreflightTypecheck {
		t.Fatalf("expected %s, got %s", CodePreflightTypecheck, diag.Code)
	}
}

func TestApplyPlan_NilEmptyErrorsAndRollback(t *testing.T) {
	t.Parallel()

	if err := ApplyPlan(nil); err == nil {
		t.Fatal("expected error applying nil plan")
	}
	emptyPlan := &Plan{DryRun: true}
	if err := ApplyPlan(emptyPlan); err != nil || emptyPlan.DryRun || !emptyPlan.Applied {
		t.Fatalf("expected empty plan to apply cleanly, got err=%v plan=%+v", err, emptyPlan)
	}

	tmp := t.TempDir()
	// Stat error on missing target.
	missingErr := ApplyPlan(&Plan{Buffers: map[string][]byte{filepath.Join(tmp, "missing.go"): []byte("x")}})
	if missingErr == nil {
		t.Fatal("expected stat error for missing file")
	}

	// Read error when target path is a directory.
	dirTarget := filepath.Join(tmp, "as_dir")
	if err := fileutil.MkdirAll(dirTarget, fileutil.StandardDirPerm); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := ApplyPlan(&Plan{Buffers: map[string][]byte{dirTarget: []byte("x")}}); err == nil {
		t.Fatal("expected read error when target is a directory")
	}

	// Write failure on 2nd file triggers rollback of 1st file.
	fileA := writeFixtureFile(t, tmp, "a.go", "original-a")
	roDir := filepath.Join(tmp, "z_ro")
	fileB := writeFixtureFile(t, tmp, "z_ro/b.go", "original-b")
	if err := fileutil.Chmod(roDir, 0o500); err != nil {
		t.Fatalf("chmod roDir: %v", err)
	}
	t.Cleanup(func() {
		if chErr := fileutil.Chmod(roDir, fileutil.StandardDirPerm); chErr != nil {
			t.Errorf("restore roDir perms: %v", chErr)
		}
	})

	err := ApplyPlan(&Plan{Buffers: map[string][]byte{
		fileA: []byte("mutated-a"),
		fileB: []byte("mutated-b"),
	}})
	if err == nil {
		t.Fatal("expected atomic write failure on read-only dir")
	}
	afterA, readErr := fileutil.ReadFile(fileA)
	if readErr != nil {
		t.Fatalf("read fileA: %v", readErr)
	}
	if string(afterA) != "original-a" {
		t.Fatalf("expected fileA rolled back to original-a, got %q", string(afterA))
	}

	// Direct rollbackFiles checks: mode==0 fallback and write error capture.
	if rbErr := rollbackFiles(map[string][]byte{fileA: []byte("original-a")}, map[string]fileutil.FileMode{}, []string{fileA}); rbErr != nil {
		t.Fatalf("rollbackFiles mode==0 failed: %v", rbErr)
	}
	if rbErr := rollbackFiles(map[string][]byte{fileB: []byte("original-b")}, map[string]fileutil.FileMode{}, []string{fileB}); rbErr == nil {
		t.Fatal("expected rollbackFiles error on read-only dir")
	}
}

func TestGoProvider_ImpactMoveEditAndRenameFailClosedBoundaries(t *testing.T) {
	t.Parallel()

	root := createSampleGoRepo(t)
	writeFixtureFile(t, root, "pkg/calc/kinds.go", `package calc

type Counter struct {
	Value int
}

const MaxCount = 10

var GlobalCount = 1

func (c *Counter) Bump() int {
	c.Value++
	return func() int { return c.Value }()
}
`)
	provider := NewGoProvider()
	ctx := context.Background()

	// Impact: blank symbol, missing symbol, ambiguous symbol + DeclPath disambiguation.
	if _, err := provider.AnalyzeImpact(ctx, ImpactRequest{Root: root, Symbol: "  "}); ToDiagnostic(err).Code != CodeImpactSymbolRequired {
		t.Fatalf("expected %s, got %v", CodeImpactSymbolRequired, err)
	}
	if _, err := provider.AnalyzeImpact(ctx, ImpactRequest{Root: root, Symbol: "NoSuchSym"}); ToDiagnostic(err).Code != CodeImpactNoDecl {
		t.Fatalf("expected %s, got %v", CodeImpactNoDecl, err)
	}
	writeFixtureFile(t, root, "pkg/dup/dup.go", "package dup\n\nfunc ComputeValue() int { return 0 }\n")
	if _, err := provider.AnalyzeImpact(ctx, ImpactRequest{Root: root, Symbol: "ComputeValue"}); ToDiagnostic(err).Code != CodeImpactAmbiguous {
		t.Fatalf("expected %s, got %v", CodeImpactAmbiguous, err)
	}
	impactDisambig, err := provider.AnalyzeImpact(ctx, ImpactRequest{Root: root, Symbol: "ComputeValue", DeclPath: "pkg/calc/calc.go"})
	if err != nil || len(impactDisambig.Declarations) != 1 {
		t.Fatalf("disambiguated impact failed: res=%+v err=%v", impactDisambig, err)
	}

	// Rename across symbol kinds (type, var, const, field, method) + direct symbolKindForObject checks.
	for _, tc := range []struct {
		sym, next, kind string
	}{
		{"Counter", "Meter", SymbolKindType},
		{"MaxCount", "MaxLimit", SymbolKindConst},
		{"GlobalCount", "SharedCount", SymbolKindVar},
		{"Value", "Amount", SymbolKindField},
		{"Bump", "Increment", SymbolKindMethod},
	} {
		if _, rErr := provider.PlanRename(ctx, RenameRequest{
			Root: root, Symbol: tc.sym, NewName: tc.next, SymbolKind: tc.kind,
		}); rErr != nil {
			t.Fatalf("PlanRename %s (%s) failed: %v", tc.sym, tc.kind, rErr)
		}
	}
	if got := symbolKindForObject(types.NewPkgName(token.NoPos, nil, "p", nil)); got != SymbolKindObject {
		t.Fatalf("expected %s for PkgName, got %q", SymbolKindObject, got)
	}
	if callTargetIdent(&ast.FuncLit{}) != nil {
		t.Fatal("expected nil callTargetIdent for FuncLit")
	}

	// sortMatches covers file, line, column, and content tiebreakers.
	matches := []Match{
		{File: "b.go", Line: 1, Column: 1, Content: "z"},
		{File: "a.go", Line: 2, Column: 1, Content: "b"},
		{File: "a.go", Line: 1, Column: 5, Content: "b"},
		{File: "a.go", Line: 1, Column: 2, Content: "b"},
		{File: "a.go", Line: 1, Column: 2, Content: "a"},
	}
	sortMatches(matches)
	if matches[0].Content != "a" || matches[len(matches)-1].File != "b.go" {
		t.Fatalf("unexpected sortMatches order: %+v", matches)
	}
}

func TestGoMoveEditAndRegistry_FailClosedEdges(t *testing.T) {
	t.Parallel()

	root := createSampleGoRepo(t)
	writeFixtureFile(t, root, "pkg/calc/decls.go", "package calc\n\ntype Box struct{}\nconst Flag = 1\nvar Global = 2")
	writeFixtureFile(t, root, "pkg/calc/bad.go", "package calc\nfunc (\n")
	provider := NewGoProvider()
	ctx := context.Background()

	// PlanRename rejects repo with parse/type errors.
	if _, err := provider.PlanRename(ctx, RenameRequest{Root: root, Symbol: "ComputeValue", NewName: "X"}); ToDiagnostic(err).Code != CodeRenameTypecheckFailed {
		t.Fatalf("expected %s, got %v", CodeRenameTypecheckFailed, err)
	}

	// PlanMove: parse errors on src and dst, dest conflict, missing symbol, type/var/const moves.
	if _, err := provider.PlanMove(ctx, MoveRequest{Root: root, Symbol: "Box", FromFile: "pkg/calc/bad.go", ToFile: "pkg/calc/extra.go"}); ToDiagnostic(err).Code != CodeGoParseFailed {
		t.Fatalf("expected src %s, got %v", CodeGoParseFailed, err)
	}
	if _, err := provider.PlanMove(ctx, MoveRequest{Root: root, Symbol: "Box", FromFile: "pkg/calc/decls.go", ToFile: "pkg/calc/bad.go"}); ToDiagnostic(err).Code != CodeGoParseFailed {
		t.Fatalf("expected dst %s, got %v", CodeGoParseFailed, err)
	}
	if _, err := provider.PlanMove(ctx, MoveRequest{Root: root, Symbol: "ExistingExtra", FromFile: "pkg/calc/decls.go", ToFile: "pkg/calc/extra.go"}); ToDiagnostic(err).Code != CodeMoveDestConflict {
		t.Fatalf("expected %s, got %v", CodeMoveDestConflict, err)
	}
	if _, err := provider.PlanMove(ctx, MoveRequest{Root: root, Symbol: "NoSuchDecl", FromFile: "pkg/calc/decls.go", ToFile: "pkg/calc/extra.go"}); ToDiagnostic(err).Code != CodeMoveSymbolNotFound {
		t.Fatalf("expected %s, got %v", CodeMoveSymbolNotFound, err)
	}
	for _, sym := range []string{"Box", "Flag", "Global"} {
		if _, err := provider.PlanMove(ctx, MoveRequest{Root: root, Symbol: sym, FromFile: "pkg/calc/decls.go", ToFile: "pkg/calc/extra.go"}); err != nil {
			t.Fatalf("PlanMove %s failed: %v", sym, err)
		}
	}

	// PlanEdit: canceled ctx, traversal, missing file, target not found, append without trailing newline, unsupported action.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := provider.PlanEdit(canceledCtx, EditRequest{Root: root, Edits: []EditInstruction{{File: "pkg/calc/decls.go", Action: EditActionAppend, Template: "// x"}}}); ToDiagnostic(err).Kind != KindTimeoutError {
		t.Fatalf("expected timeout error on canceled edit, got %v", err)
	}
	if _, err := provider.PlanEdit(ctx, EditRequest{Root: root, Edits: []EditInstruction{{File: "../escape.go", Action: EditActionAppend, Template: "// x"}}}); ToDiagnostic(err).Code != CodePathOutsideRoot {
		t.Fatalf("expected %s, got %v", CodePathOutsideRoot, err)
	}
	if _, err := provider.PlanEdit(ctx, EditRequest{Root: root, Edits: []EditInstruction{{File: "pkg/calc/missing.go", Action: EditActionAppend, Template: "// x"}}}); ToDiagnostic(err).Kind != KindIOError {
		t.Fatalf("expected IO error on missing edit file, got %v", err)
	}
	if _, err := provider.PlanEdit(ctx, EditRequest{Root: root, Edits: []EditInstruction{{File: "pkg/calc/decls.go", Action: EditActionReplace, Target: "NOT_PRESENT", Template: "X"}}}); ToDiagnostic(err).Code != CodeEditTargetNotFound {
		t.Fatalf("expected %s, got %v", CodeEditTargetNotFound, err)
	}
	if _, err := provider.PlanEdit(ctx, EditRequest{Root: root, Edits: []EditInstruction{{File: "pkg/calc/decls.go", Action: EditAction("delete"), Template: "X"}}}); ToDiagnostic(err).Code != CodeEditActionUnsupported {
		t.Fatalf("expected %s, got %v", CodeEditActionUnsupported, err)
	}
	if plan, err := provider.PlanEdit(ctx, EditRequest{Root: root, Edits: []EditInstruction{{File: "pkg/calc/decls.go", Action: EditActionAppend, Template: "// eof"}}}); err != nil || len(plan.Changes) != 1 {
		t.Fatalf("append without trailing newline failed: plan=%+v err=%v", plan, err)
	}
}

func TestRegistry_NilEmptyAndMixedDetection(t *testing.T) {
	t.Parallel()

	root := createSampleGoRepo(t)
	provider := NewGoProvider()
	ctx := context.Background()

	// Registry nil/empty/mixed-language auto-detection edges.
	var nilReg *Registry
	if err := nilReg.Register(provider); err == nil {
		t.Fatal("expected nil registry Register error")
	}
	if _, ok := nilReg.Provider(LanguageGo); ok {
		t.Fatal("expected false on nil registry Provider")
	}
	if _, ok := nilReg.ProviderForPath("a.go"); ok {
		t.Fatal("expected false on nil registry ProviderForPath")
	}
	if _, err := nilReg.Resolve("", ""); err == nil {
		t.Fatal("expected error on nil registry Resolve")
	}
	if nilReg.Languages() != nil || nilReg.Extensions() != nil {
		t.Fatal("expected nil slices from nil registry")
	}
	if _, err := nilReg.AnalyzeImpact(ctx, ImpactRequest{Root: root, Symbol: "X"}); err == nil {
		t.Fatal("expected error from nil registry AnalyzeImpact")
	}

	emptyReg := NewRegistry()
	if _, ok := emptyReg.Provider("  "); ok {
		t.Fatal("expected false for blank language")
	}
	if _, ok := emptyReg.ProviderForPath("noext"); ok {
		t.Fatal("expected false for extensionless path")
	}
	if _, err := emptyReg.Resolve("", ""); ToDiagnostic(err).Code != CodeUnsupportedLanguage {
		t.Fatalf("expected %s on empty registry, got %v", CodeUnsupportedLanguage, err)
	}
	if _, err := emptyReg.ExecuteRename(ctx, RenameRequest{Root: root, Symbol: "X", NewName: "Y"}); err == nil {
		t.Fatal("expected resolve failure from empty registry ExecuteRename")
	}
	if defaultRoot("   ") != dotPrefix || normalizeExt("   ") != "" {
		t.Fatal("unexpected defaultRoot/normalizeExt behavior")
	}

	// Mixed non-Go repo (both .py and .rs, zero .go) causes singleDetectedLanguage to return "".
	mixedRoot := t.TempDir()
	writeFixtureFile(t, mixedRoot, "a.py", "def a():\n    return 1\n")
	writeFixtureFile(t, mixedRoot, "b.rs", "pub fn b() -> i32 { 1 }\n")
	if got := DefaultRegistry().detectLanguageInRoot(mixedRoot); got != "" {
		t.Fatalf("expected empty detection for mixed non-Go repo, got %q", got)
	}
}

func TestASTCompliance(t *testing.T) {
	auditor := qa.NewASTAuditor()
	files := []string{
		"apply.go",
		"go_engine.go",
		"go_impact.go",
		"go_move_edit.go",
		"go_provider.go",
		"polyglot_provider.go",
		"polyglot_provider_test.go",
		"registry.go",
		"types.go",
	}
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		if err != nil {
			t.Fatalf("audit %s: %v", f, err)
		}
		for _, item := range violations {
			if item.Severity == "high" || item.Severity == "medium" {
				t.Errorf("[%s] %s:%d: %s (%s)", item.Severity, f, item.Pos.Line, item.Message, item.Type)
			}
		}
	}
}
