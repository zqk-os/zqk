package refactor

import (
	"context"
	"errors"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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
