package refactor

import (
	"context"
	"errors"
	"go/ast"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/search"
)

type mockPolyglotExtractor struct {
	lang       string
	exts       []string
	matches    []search.Match
	errOnMatch func(filePath string) error
}

func (m *mockPolyglotExtractor) Language() string     { return m.lang }
func (m *mockPolyglotExtractor) Extensions() []string { return m.exts }
func (m *mockPolyglotExtractor) Extract(filePath string, _ []byte, _ search.SearchOptions) ([]search.Match, error) {
	if m.errOnMatch != nil {
		if err := m.errOnMatch(filePath); err != nil {
			return nil, err
		}
	}
	return m.matches, nil
}

type failingApplyStubProvider struct {
	stubProvider
	missingPath string
}

func (f *failingApplyStubProvider) PlanRename(_ context.Context, req RenameRequest) (*Plan, error) {
	return &Plan{
		Language:  f.lang,
		Operation: OperationRename,
		Root:      req.Root,
		DryRun:    true,
		Buffers:   map[string][]byte{f.missingPath: []byte("mutated")},
	}, nil
}

func newMockPolyglotProvider(ext *mockPolyglotExtractor) *PolyglotProvider {
	return &PolyglotProvider{
		spec: polyglotSpec{
			language:     ext.lang,
			extensions:   ext.exts,
			isBraceBlock: true,
			newSanitizer: search.NewTypeScriptJSLineSanitizer,
			extractor:    ext,
		},
	}
}

func newTypeScriptTestFixture(t *testing.T) (string, *PolyglotProvider, context.Context) {
	t.Helper()
	return createSampleTypeScriptRepo(t), NewTypeScriptJSProvider(), context.Background()
}

func TestPolyglotProvider_RenameAndImpactErrorBoundaries(t *testing.T) {
	t.Parallel()

	tsRoot, ts, ctx := newTypeScriptTestFixture(t)

	// Blank symbol / new_name on PlanRename and blank symbol on AnalyzeImpact.
	_, err := ts.PlanRename(ctx, RenameRequest{Root: tsRoot, Symbol: "", NewName: "x"})
	assertRefactorErrorCode(t, err, CodeRenameSymbolRequired)
	_, err = ts.PlanRename(ctx, RenameRequest{Root: tsRoot, Symbol: "computeTotal", NewName: "   "})
	assertRefactorErrorCode(t, err, CodeRenameSymbolRequired)
	_, err = ts.AnalyzeImpact(ctx, ImpactRequest{Root: tsRoot, Symbol: "  "})
	assertRefactorErrorCode(t, err, CodeImpactSymbolRequired)

	// Missing decl and ambiguous decl on AnalyzeImpact.
	_, err = ts.AnalyzeImpact(ctx, ImpactRequest{Root: tsRoot, Symbol: "noSuchSymbol"})
	assertRefactorErrorCode(t, err, CodeImpactNoDecl)
	writeFixtureFile(t, tsRoot, "src/dup.ts", "export function existingHelper(): number { return 1; }\n")
	_, err = ts.AnalyzeImpact(ctx, ImpactRequest{Root: tsRoot, Symbol: "existingHelper"})
	assertRefactorErrorCode(t, err, CodeImpactAmbiguous)

	// Disambiguated DeclFile & SymbolKind filtering in selectSingleDecl.
	plan, err := ts.PlanRename(ctx, RenameRequest{
		Root:       tsRoot,
		Symbol:     "existingHelper",
		NewName:    "renamedHelper",
		DeclFile:   "src/dup.ts",
		SymbolKind: "func",
	})
	if err != nil || len(plan.Changes) == 0 {
		t.Fatalf("expected disambiguated TS rename plan, got plan=%+v err=%v", plan, err)
	}
	_, err = ts.PlanRename(ctx, RenameRequest{
		Root:       tsRoot,
		Symbol:     "existingHelper",
		NewName:    "renamedHelper",
		DeclFile:   "src/dup.ts",
		SymbolKind: "class",
	})
	assertRefactorErrorCode(t, err, CodeRenameNoMatch)
}

func TestPolyglotProvider_MoveAndCancelFaultPaths(t *testing.T) {
	t.Parallel()

	tsRoot, ts, ctx := newTypeScriptTestFixture(t)

	// Canceled context in PlanMove and collectFiles/prepareTarget.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ts.PlanMove(canceledCtx, MoveRequest{
		Root: tsRoot, Symbol: "Calculator", FromFile: "src/math.ts", ToFile: "src/extra.ts",
	}); ToDiagnostic(err).Kind != KindTimeoutError {
		t.Fatalf("expected timeout error on canceled PlanMove, got %v", err)
	}
	if _, err := ts.AnalyzeImpact(canceledCtx, ImpactRequest{Root: tsRoot, Symbol: "computeTotal"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from AnalyzeImpact, got %v", err)
	}

	// Blank required fields and destination path traversal on PlanMove.
	_, err := ts.PlanMove(ctx, MoveRequest{Root: tsRoot, Symbol: "", FromFile: "src/math.ts", ToFile: "src/extra.ts"})
	assertRefactorErrorCode(t, err, CodeMoveFilesRequired)
	_, err = ts.PlanMove(ctx, MoveRequest{Root: tsRoot, Symbol: "Calculator", FromFile: "src/math.ts", ToFile: "../escape.ts"})
	assertRefactorErrorCode(t, err, CodePathOutsideRoot)

	// Missing source, missing destination, and symbol absent in source.
	if _, err := ts.PlanMove(ctx, MoveRequest{
		Root: tsRoot, Symbol: "Calculator", FromFile: "src/missing.ts", ToFile: "src/extra.ts",
	}); ToDiagnostic(err).Kind != KindIOError {
		t.Fatalf("expected IOError on missing source file, got %v", err)
	}
	if _, err := ts.PlanMove(ctx, MoveRequest{
		Root: tsRoot, Symbol: "Calculator", FromFile: "src/math.ts", ToFile: "src/missing.ts",
	}); ToDiagnostic(err).Kind != KindIOError {
		t.Fatalf("expected IOError on missing destination file, got %v", err)
	}
	_, err = ts.PlanMove(ctx, MoveRequest{
		Root: tsRoot, Symbol: "NotDeclaredHere", FromFile: "src/math.ts", ToFile: "src/extra.ts",
	})
	assertRefactorErrorCode(t, err, CodeMoveSymbolNotFound)
}

func TestPolyglotProvider_MockExtractorInvariantsAndIOErrors(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	srcFile := writeFixtureFile(t, root, "a.ts", "export const alpha = 1;\n")
	writeFixtureFile(t, root, "b.ts", "export const beta = 2;\n")
	writeFixtureFile(t, root, ".hidden/skip.ts", "export const hidden = 3;\n")
	ctx := context.Background()

	// Invalid declaration line (Line == 0) triggers CodeRenameNoChanges.
	zeroLineProv := newMockPolyglotProvider(&mockPolyglotExtractor{
		lang:    LanguageTypeScript,
		exts:    []string{".ts"},
		matches: []search.Match{{SymbolName: "alpha", Line: 0, Column: 1}},
	})
	_, err := zeroLineProv.PlanRename(ctx, RenameRequest{Root: root, Symbol: "alpha", NewName: "alpha2", DeclFile: "a.ts"})
	assertRefactorErrorCode(t, err, CodeRenameNoChanges)

	// Resolved symbol with zero writable occurrences in file triggers CodeRenameNoChanges.
	ghostProv := newMockPolyglotProvider(&mockPolyglotExtractor{
		lang:    LanguageTypeScript,
		exts:    []string{".ts"},
		matches: []search.Match{{SymbolName: "ghostSym", Line: 1, Column: 1}},
	})
	_, err = ghostProv.PlanRename(ctx, RenameRequest{Root: root, Symbol: "ghostSym", NewName: "ghost2", DeclFile: "a.ts"})
	assertRefactorErrorCode(t, err, CodeRenameNoChanges)

	// Extractor errors in selectSingleDecl, buildMovePlan(dst), and buildMovePlan(src).
	extractErr := errors.New("synthetic extractor failure")
	dstFailProv := newMockPolyglotProvider(&mockPolyglotExtractor{
		lang: LanguageTypeScript,
		exts: []string{".ts"},
		errOnMatch: func(filePath string) error {
			if strings.HasSuffix(filePath, "b.ts") {
				return extractErr
			}
			return nil
		},
	})
	if _, err := dstFailProv.PlanMove(ctx, MoveRequest{Root: root, Symbol: "alpha", FromFile: "a.ts", ToFile: "b.ts"}); !errors.Is(err, extractErr) {
		t.Fatalf("expected dst extractor error, got %v", err)
	}
	srcFailProv := newMockPolyglotProvider(&mockPolyglotExtractor{
		lang: LanguageTypeScript,
		exts: []string{".ts"},
		errOnMatch: func(filePath string) error {
			if strings.HasSuffix(filePath, "a.ts") {
				return extractErr
			}
			return nil
		},
	})
	if _, err := srcFailProv.PlanMove(ctx, MoveRequest{Root: root, Symbol: "alpha", FromFile: "a.ts", ToFile: "b.ts"}); !errors.Is(err, extractErr) {
		t.Fatalf("expected src extractor error, got %v", err)
	}
	if _, err := srcFailProv.PlanRename(ctx, RenameRequest{Root: root, Symbol: "alpha", NewName: "beta2"}); !errors.Is(err, extractErr) {
		t.Fatalf("expected selectSingleDecl extractor error, got %v", err)
	}

	// Direct IO errors on missing root/files in collectFiles, selectSingleDecl, rewriteFileSymbol, scanSymbolImpact.
	ts := NewTypeScriptJSProvider()
	missingPath := filepath.Join(root, "does-not-exist.ts")
	if _, err := ts.collectFiles(ctx, filepath.Join(root, "no-such-dir")); err == nil {
		t.Fatal("expected collectFiles error for missing root")
	}
	if _, err := ts.selectSingleDecl(root, []string{missingPath}, "alpha", "", "", true); err == nil {
		t.Fatal("expected selectSingleDecl error for missing file")
	}
	if _, _, err := ts.rewriteFileSymbol(missingPath, "alpha", "beta"); err == nil {
		t.Fatal("expected rewriteFileSymbol error for missing file")
	}
	if _, _, err := ts.scanSymbolImpact(root, []string{missingPath}, "alpha", Match{File: "a.ts", Line: 1, Column: 1}); err == nil {
		t.Fatal("expected scanSymbolImpact error for missing file")
	}
	if _, _, err := ts.rewriteFileSymbol(srcFile, "notPresent", "beta"); err != nil {
		t.Fatalf("unexpected error rewriting absent symbol: %v", err)
	}
}

func TestPolyglotHelpers_BlockExtractionIndentAndBoundaryEdges(t *testing.T) {
	t.Parallel()

	ts := NewTypeScriptJSProvider()
	raw := []byte("export type Alias = string;\n")
	if rem, blk := ts.extractDeclarationBlock(raw, 0); string(rem) != string(raw) || blk != "" {
		t.Fatalf("out-of-range startLine should return original, got rem=%q blk=%q", rem, blk)
	}
	if rem, blk := ts.extractDeclarationBlock(raw, 99); string(rem) != string(raw) || blk != "" {
		t.Fatalf("past-EOF startLine should return original, got rem=%q blk=%q", rem, blk)
	}

	// Brace block helper: semicolon-only line and unclosed declaration fallback.
	if end := findBraceBlockEnd([]string{"export type Alias = string;", "next"}, 0); end != 0 {
		t.Fatalf("expected semicolon declaration end 0, got %d", end)
	}
	if end := findBraceBlockEnd([]string{"export const x = 1", "still open"}, 0); end != 0 {
		t.Fatalf("expected fallback startIdx 0, got %d", end)
	}

	// Python indent helper: blank line inside body + tab indentation + pure-whitespace line.
	pyLines := []string{"def f():", "    x = 1", "", "\treturn x", "def g():"}
	if end := findIndentBlockEnd(pyLines, 0); end != 3 {
		t.Fatalf("expected indent block end 3, got %d", end)
	}
	if w := measureIndentWidth("  \t"); w != 2+polyglotPyTabWidth {
		t.Fatalf("measureIndentWidth = %d, want %d", w, 2+polyglotPyTabWidth)
	}

	// appendMovedBlock without trailing newlines on dst or block.
	appended := string(appendMovedBlock([]byte("const a = 1;"), "const b = 2;"))
	if appended != "const a = 1;\n\nconst b = 2;\n" {
		t.Fatalf("unexpected appendMovedBlock output: %q", appended)
	}

	// findIdentifierColumns / isIdentBoundary / replaceLineColumns edge cases.
	if cols := findIdentifierColumns("x", "", false); cols != nil {
		t.Fatalf("expected nil cols for blank ident, got %v", cols)
	}
	if cols := findIdentifierColumns("fooBar barfoo foo", "foo", false); len(cols) != 1 || cols[0] != 14 {
		t.Fatalf("unexpected identifier boundary cols: %v", cols)
	}
	if got := string(replaceLineColumns([]byte("abc"), []int{-1, 10, 0}, 2, "Z")); got != "Zc" {
		t.Fatalf("replaceLineColumns out-of-bounds guard = %q, want Zc", got)
	}

	// firstSymbolMatch kind mismatch + sortPolyglotMatches ties on file and line.
	matches := []search.Match{
		{SymbolName: "A", SymbolKind: "class"},
		{SymbolName: "A", SymbolKind: "function"},
	}
	if m, ok := firstSymbolMatch(matches, "A", "function"); !ok || m.SymbolKind != "function" {
		t.Fatalf("expected function match, got (%+v, %v)", m, ok)
	}
	ms := []Match{
		{File: "b.ts", Line: 1, Column: 1},
		{File: "a.ts", Line: 2, Column: 1},
		{File: "a.ts", Line: 1, Column: 9},
		{File: "a.ts", Line: 1, Column: 2},
	}
	sortPolyglotMatches(ms)
	if ms[0].File != "a.ts" || ms[0].Line != 1 || ms[0].Column != 2 || ms[3].File != "b.ts" {
		t.Fatalf("unexpected sortPolyglotMatches order: %+v", ms)
	}
}

func TestGoAndRegistry_AdditionalErrorAndFallbackPaths(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	ctx := context.Background()

	// resolveContainedPath with valid absolute path inside root.
	inside := writeFixtureFile(t, tmp, "sub/file.go", "package sub\n")
	absOut, relOut, err := resolveContainedPath(tmp, inside)
	if err != nil || absOut != filepath.Clean(inside) || relOut != "sub/file.go" {
		t.Fatalf("resolveContainedPath(abs) = (%q, %q, %v)", absOut, relOut, err)
	}

	// relToRoot fallback when filepath.Rel fails (relative base vs absolute target).
	if got := relToRoot("relative/root", inside); got != inside {
		t.Fatalf("relToRoot error fallback = %q, want %q", got, inside)
	}

	// CheckRepositoryHealth canceled context fallback + withLoadedTypedPackages canceled context error.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := CheckRepositoryHealth(canceledCtx, tmp); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from CheckRepositoryHealth, got %v", err)
	}
	if _, err := NewGoProvider().PlanRename(canceledCtx, RenameRequest{
		Root: tmp, Symbol: "Foo", NewName: "Bar",
	}); err == nil {
		t.Fatal("expected error from GoProvider.PlanRename with canceled context")
	}

	// renderGoFile fallback when format.Source rejects malformed AST identifier.
	badAST := &ast.File{
		Name: ast.NewIdent("123invalid"),
	}
	rendered, err := renderGoFile(token.NewFileSet(), badAST)
	if err != nil || !strings.Contains(string(rendered), "package 123invalid") {
		t.Fatalf("renderGoFile format.Source fallback = (%q, %v)", string(rendered), err)
	}

	// Registry executeWithProvider ApplyPlan error path.
	reg := NewRegistry()
	if err := reg.Register(&failingApplyStubProvider{
		stubProvider: stubProvider{lang: "custom", exts: []string{".cust"}},
		missingPath:  filepath.Join(tmp, "cannot-apply-missing.cust"),
	}); err != nil {
		t.Fatalf("register failingApplyStubProvider: %v", err)
	}
	if _, err := reg.ExecuteRename(ctx, RenameRequest{
		Root: tmp, Symbol: "X", NewName: "Y", Language: "custom", Apply: true,
	}); err == nil {
		t.Fatal("expected ApplyPlan failure from ExecuteRename(Apply=true)")
	}

	// detectLanguageInRoot with skipped dirs and missing root, plus singleDetectedLanguage zero/Go skips.
	skipRoot := t.TempDir()
	writeFixtureFile(t, skipRoot, "node_modules/ignored.ts", "export const x = 1;\n")
	writeFixtureFile(t, skipRoot, "app.py", "def ok():\n    return 1\n")
	if got := DefaultRegistry().detectLanguageInRoot(skipRoot); got != LanguagePython {
		t.Fatalf("detectLanguageInRoot(skipRoot) = %q, want python", got)
	}
	if got := DefaultRegistry().detectLanguageInRoot(filepath.Join(tmp, "nonexistent-dir")); got != "" {
		t.Fatalf("detectLanguageInRoot(missing) = %q, want empty", got)
	}
	if got := singleDetectedLanguage(map[string]int{LanguageGo: 0, LanguagePython: 0, LanguageRust: 2}); got != LanguageRust {
		t.Fatalf("singleDetectedLanguage = %q, want rust", got)
	}
}
