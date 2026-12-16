package refactor

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func createSampleTypeScriptRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixtureFile(t, root, "src/math.ts", `// computeTotal calculates weighted sum; computeTotal appears in comment too.
export function computeTotal(a: number, b: number): number {
	const msg = "computeTotal in string";
	const tmpl = `+"`computeTotal in template`"+`;
	return a + b + msg.length + tmpl.length;
}

export class Calculator {
	run(x: number): number {
		return computeTotal(x, 1);
	}
}
`)
	writeFixtureFile(t, root, "src/app.js", `import { computeTotal } from "./math";

export function main() {
	/* computeTotal inside block comment */
	return computeTotal(10, 20);
}
`)
	writeFixtureFile(t, root, "src/extra.ts", `export function existingHelper(): number {
	return 42;
}
`)
	return root
}

func createSamplePythonRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFixtureFile(t, root, "pkg/calc.py", `"""
format_score docstring reference stays untouched.
"""

# format_score comment stays untouched.
def format_score(val: int) -> str:
    label = "format_score literal"
    return f"{label}:{val}"


def keep_helper() -> int:
    return 7
`)
	writeFixtureFile(t, root, "pkg/app.py", `from pkg.calc import format_score


def run_report(n: int) -> str:
    return format_score(n)
`)
	writeFixtureFile(t, root, "pkg/extra.py", `def existing_fn() -> int:
    return 1
`)
	return root
}

func assertRefactorErrorCode(t *testing.T, err error, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected RefactorError %s, got nil", wantCode)
	}
	var re *RefactorError
	if !errors.As(err, &re) || re.Code != wantCode {
		t.Fatalf("expected error code %s, got %v", wantCode, err)
	}
}

func TestDefaultRegistry_RegistersGoPythonTypeScriptAndAliases(t *testing.T) {
	reg := DefaultRegistry()
	langs := reg.Languages()
	for _, want := range []string{LanguageGo, LanguagePython, LanguageTypeScript} {
		if !slices.Contains(langs, want) {
			t.Fatalf("expected DefaultRegistry to contain %q, got %v", want, langs)
		}
	}
	for _, alias := range []string{"ts", "tsx", "js", "jsx", "javascript"} {
		p, ok := reg.Provider(alias)
		if !ok || p.Language() != LanguageTypeScript {
			t.Fatalf("alias %q resolved to (%v, %v), want typescript", alias, p, ok)
		}
	}
	for _, alias := range []string{"py", "python3"} {
		p, ok := reg.Provider(alias)
		if !ok || p.Language() != LanguagePython {
			t.Fatalf("alias %q resolved to (%v, %v), want python", alias, p, ok)
		}
	}
	for _, extPath := range []string{"a.ts", "b.tsx", "c.js", "d.py", "e.pyi"} {
		if _, ok := reg.ProviderForPath(extPath); !ok {
			t.Fatalf("expected provider for %s", extPath)
		}
	}
}

func TestTypeScriptProvider_RenameMoveEditAndImpact(t *testing.T) {
	root := createSampleTypeScriptRepo(t)
	reg := DefaultRegistry()
	ctx := context.Background()

	// Root auto-detection works even without --lang or --decl-path.
	impact, err := reg.AnalyzeImpact(ctx, ImpactRequest{Root: root, Symbol: "computeTotal"})
	if err != nil {
		t.Fatalf("AnalyzeImpact TS failed: %v", err)
	}
	if impact.Language != LanguageTypeScript || len(impact.Declarations) != 1 || len(impact.CallSites) != 2 {
		t.Fatalf("unexpected TS impact: %+v", impact)
	}

	// Dry-run rename leaves files untouched, then --apply preserves comments and strings.
	planDry, err := reg.ExecuteRename(ctx, RenameRequest{Root: root, Symbol: "computeTotal", NewName: "sumValues"})
	if err != nil {
		t.Fatalf("ExecuteRename TS dry-run: %v", err)
	}
	if !planDry.DryRun || planDry.Applied || planDry.Language != LanguageTypeScript || len(planDry.Changes) != 2 {
		t.Fatalf("unexpected TS dry-run plan: %+v", planDry)
	}
	if _, err := reg.ExecuteRename(ctx, RenameRequest{Root: root, Symbol: "computeTotal", NewName: "sumValues", Apply: true}); err != nil {
		t.Fatalf("ExecuteRename TS apply: %v", err)
	}

	mathBytes, err := fileutil.ReadFile(filepath.Join(root, "src/math.ts"))
	if err != nil {
		t.Fatalf("read src/math.ts: %v", err)
	}
	mathText := string(mathBytes)
	if !strings.Contains(mathText, "export function sumValues(") ||
		!strings.Contains(mathText, "// computeTotal calculates weighted sum; computeTotal appears in comment too.") ||
		!strings.Contains(mathText, `"computeTotal in string"`) ||
		!strings.Contains(mathText, "`computeTotal in template`") {
		t.Fatalf("TS rename violated comment/string safety:\n%s", mathText)
	}

	// Move Calculator class from src/math.ts to src/extra.ts.
	if _, err := reg.ExecuteMove(ctx, MoveRequest{
		Root: root, Symbol: "Calculator", FromFile: "src/math.ts", ToFile: "src/extra.ts", Apply: true,
	}); err != nil {
		t.Fatalf("ExecuteMove TS apply: %v", err)
	}
	extraBytes, err := fileutil.ReadFile(filepath.Join(root, "src/extra.ts"))
	if err != nil {
		t.Fatalf("read src/extra.ts: %v", err)
	}
	if !strings.Contains(string(extraBytes), "export class Calculator") {
		t.Fatalf("expected Calculator moved into src/extra.ts:\n%s", string(extraBytes))
	}

	// Edit sets language to typescript.
	editPlan, err := reg.ExecuteEdit(ctx, EditRequest{
		Root:  root,
		Edits: []EditInstruction{{File: "src/extra.ts", Action: EditActionAppend, Template: "export const version = 1;"}},
	})
	if err != nil || editPlan.Language != LanguageTypeScript {
		t.Fatalf("ExecuteEdit TS failed: plan=%+v err=%v", editPlan, err)
	}
}

func TestPythonProvider_RenameMoveEditAndImpact(t *testing.T) {
	root := createSamplePythonRepo(t)
	reg := DefaultRegistry()
	ctx := context.Background()

	impact, err := reg.AnalyzeImpact(ctx, ImpactRequest{Root: root, Symbol: "format_score"})
	if err != nil {
		t.Fatalf("AnalyzeImpact Python failed: %v", err)
	}
	if impact.Language != LanguagePython || len(impact.Declarations) != 1 || len(impact.CallSites) != 1 {
		t.Fatalf("unexpected Python impact: %+v", impact)
	}

	if _, err := reg.ExecuteRename(ctx, RenameRequest{Root: root, Symbol: "format_score", NewName: "render_score", Apply: true}); err != nil {
		t.Fatalf("ExecuteRename Python apply: %v", err)
	}
	calcBytes, err := fileutil.ReadFile(filepath.Join(root, "pkg/calc.py"))
	if err != nil {
		t.Fatalf("read pkg/calc.py: %v", err)
	}
	calcText := string(calcBytes)
	if !strings.Contains(calcText, "def render_score(") ||
		!strings.Contains(calcText, "format_score docstring reference") ||
		!strings.Contains(calcText, "# format_score comment stays untouched.") ||
		!strings.Contains(calcText, `"format_score literal"`) {
		t.Fatalf("Python rename violated comment/docstring/string safety:\n%s", calcText)
	}

	if _, err := reg.ExecuteMove(ctx, MoveRequest{
		Root: root, Symbol: "keep_helper", FromFile: "pkg/calc.py", ToFile: "pkg/extra.py", Apply: true,
	}); err != nil {
		t.Fatalf("ExecuteMove Python apply: %v", err)
	}
	extraBytes, err := fileutil.ReadFile(filepath.Join(root, "pkg/extra.py"))
	if err != nil {
		t.Fatalf("read pkg/extra.py: %v", err)
	}
	if !strings.Contains(string(extraBytes), "def keep_helper() -> int:") {
		t.Fatalf("expected keep_helper moved into pkg/extra.py:\n%s", string(extraBytes))
	}
}

func TestPolyglotProviders_NegativeAdversarialBoundaries(t *testing.T) {
	tsRoot := createSampleTypeScriptRepo(t)
	pyRoot := createSamplePythonRepo(t)
	reg := DefaultRegistry()
	ctx := context.Background()

	_, err := reg.ExecuteMove(ctx, MoveRequest{
		Root: tsRoot, Symbol: "Calculator", FromFile: "../escape.ts", ToFile: "src/extra.ts", Language: LanguageTypeScript,
	})
	assertRefactorErrorCode(t, err, CodePathOutsideRoot)

	_, err = reg.ExecuteRename(ctx, RenameRequest{
		Root: pyRoot, Symbol: "missing_fn", NewName: "x", Language: LanguagePython,
	})
	assertRefactorErrorCode(t, err, CodeRenameNoMatch)

	_, err = reg.ExecuteMove(ctx, MoveRequest{
		Root: tsRoot, Symbol: "existingHelper", FromFile: "src/extra.ts", ToFile: "src/extra.ts", Language: LanguageTypeScript,
	})
	assertRefactorErrorCode(t, err, CodeMoveDestConflict)

	writeFixtureFile(t, pyRoot, "pkg/dup.py", "def keep_helper() -> int:\n    return 2\n")
	_, err = reg.ExecuteRename(ctx, RenameRequest{
		Root: pyRoot, Symbol: "keep_helper", NewName: "renamed_helper", Language: LanguagePython,
	})
	assertRefactorErrorCode(t, err, CodeRenameAmbiguous)
}
