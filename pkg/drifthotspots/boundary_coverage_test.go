package drifthotspots

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAnalyze_ColumnSortTieBreakerCharAndStructTags(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	specs := filepath.Join(tmp, "specs")
	srcDir := filepath.Join(tmp, "src")
	if err := fileutil.MkdirAll(specs, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(srcDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(specs, "goal.yaml"), []byte("ontology: goal\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	// Same-line findings exercise Column tie-breaker; rune literal exercises non-STRING BasicLit;
	// struct tag and short strings exercise shouldTrackRepeatedStringLiteral; switch body exercises containsLit==false.
	goSrc := "package p\n\n" +
		"type S struct {\n" +
		"\tName string `json:\"name_field\"`\n" +
		"\tAlt  string `json:\"name_field\"`\n" +
		"}\n\n" +
		"func f(st string, statuses []string) {\n" +
		"\t_ = 42 + 99 + 123\n" +
		"\t_ = 'x'\n" +
		"\t_ = \"\"\n" +
		"\t_ = \"ab\"\n" +
		"\tif statuses[0] == \"pending\" {}\n" +
		"\tswitch st {\n" +
		"\tcase \"draft\":\n" +
		"\t\t_ = \"case_body_literal\"\n" +
		"\t}\n" +
		"\tplain(\"a_b\")\n" +
		"\tgetLog().String(\"c_d\", \"v\")\n" +
		"\tlogging.Any(\"any_key\", 1)\n" +
		"\tlogging.Any(\"any_key\", 2)\n" +
		"}\n"
	if err := fileutil.WriteFile(filepath.Join(srcDir, "sample.go"), []byte(goSrc), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	findings, err := Analyze(Options{RootDir: srcDir, SpecsDir: specs, MinRisk: RiskLow})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if len(findings) == 0 {
		t.Fatal("expected findings from sample.go")
	}
	for i := 1; i < len(findings); i++ {
		prev, cur := findings[i-1], findings[i]
		if prev.File == cur.File && prev.Line == cur.Line && prev.Column > cur.Column {
			t.Fatalf("findings not sorted by column: %+v before %+v", prev, cur)
		}
	}
}

func TestBuildReport_EqualCountFileTieBreaker(t *testing.T) {
	t.Parallel()

	findings := []Finding{
		{File: "z.go", Line: 1, Column: 1, Risk: RiskMedium, Category: CategoryKindLiteralAssign, Literal: "goal"},
		{File: "a.go", Line: 1, Column: 1, Risk: RiskMedium, Category: CategoryKindLiteralAssign, Literal: "goal"},
		{File: "m.go", Line: 1, Column: 1, Risk: RiskMedium, Category: CategoryKindLiteralAssign, Literal: "goal"},
	}
	rep := BuildReport(Options{RootDir: ".", SpecsDir: "."}, findings)
	if rep.MinRiskFloor != RiskLow {
		t.Fatalf("expected default MinRiskFloor=low, got %q", rep.MinRiskFloor)
	}
	if len(rep.FileSummaries) != 3 {
		t.Fatalf("expected 3 summaries, got %d", len(rep.FileSummaries))
	}
	if rep.FileSummaries[0].File != "a.go" || rep.FileSummaries[1].File != "m.go" || rep.FileSummaries[2].File != "z.go" {
		t.Fatalf("unexpected tie-breaker order: %+v", rep.FileSummaries)
	}
}

func TestASTPredicates_NilShortAndNegativeBoundaries(t *testing.T) {
	t.Parallel()

	lit := &ast.BasicLit{Kind: token.STRING, Value: `"x"`}
	if isMapIndexKey(nil, lit) || isMapIndexKey([]ast.Node{lit}, lit) {
		t.Fatal("isMapIndexKey should return false for short path")
	}
	if _, _, ok := callSelectorForLiteral(nil, lit); ok {
		t.Fatal("callSelectorForLiteral should return false for short path")
	}
	callWithNilSel := &ast.CallExpr{Fun: &ast.SelectorExpr{X: &ast.Ident{Name: "x"}, Sel: nil}}
	if _, _, ok := callSelectorForLiteral([]ast.Node{lit, callWithNilSel}, lit); ok {
		t.Fatal("callSelectorForLiteral should return false for nil Sel")
	}
	if callHasArg(&ast.CallExpr{Args: []ast.Expr{&ast.Ident{Name: "other"}}}, lit) {
		t.Fatal("callHasArg should return false when lit not in Args")
	}
	if exprHasStatusSignal(&ast.UnaryExpr{Op: token.NOT, X: &ast.Ident{Name: "ok"}}) {
		t.Fatal("exprHasStatusSignal should return false for UnaryExpr")
	}
	if isFilepathJoinSegmentLiteral(nil, lit) {
		t.Fatal("isFilepathJoinSegmentLiteral should return false for short path")
	}
	plainCall := &ast.CallExpr{Fun: &ast.Ident{Name: "Join"}, Args: []ast.Expr{lit}}
	if isFilepathJoinSegmentLiteral([]ast.Node{lit, plainCall}, lit) {
		t.Fatal("isFilepathJoinSegmentLiteral should return false for non-selector fun")
	}
	emptyJoin := &ast.CallExpr{Fun: &ast.SelectorExpr{X: &ast.Ident{Name: "filepath"}, Sel: &ast.Ident{Name: "Join"}}}
	if isFilepathJoinSegmentLiteral([]ast.Node{lit, emptyJoin}, lit) {
		t.Fatal("isFilepathJoinSegmentLiteral should return false when lit missing from Args")
	}
	if isLoggingFieldKeyLiteral([]ast.Node{lit}, "a_b") {
		t.Fatal("isLoggingFieldKeyLiteral should return false for short path")
	}
	if isLoggingFieldKeyLiteral([]ast.Node{lit, plainCall}, "a_b") {
		t.Fatal("isLoggingFieldKeyLiteral should return false for non-selector fun")
	}
	nonIdentRecv := &ast.CallExpr{
		Fun:  &ast.SelectorExpr{X: &ast.CallExpr{Fun: &ast.Ident{Name: "log"}}, Sel: &ast.Ident{Name: "String"}},
		Args: []ast.Expr{lit},
	}
	if isLoggingFieldKeyLiteral([]ast.Node{lit, nonIdentRecv}, "a_b") {
		t.Fatal("isLoggingFieldKeyLiteral should return false for non-ident receiver")
	}
	if isGeneratedSource(append(make([]byte, 2100), []byte("Code generated")...)) {
		t.Fatal("isGeneratedSource must only inspect first 2048 bytes")
	}
}

func TestInspectNode_NilAndMalformedLiteralBranches(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, "badlit.go", "package p\nvar s = \"ok\"\n", 0)
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}
	var findings []Finding
	var candidates []stringOccur
	ins := &astInspector{
		parsed:                   parsed,
		fset:                     fset,
		path:                     "badlit.go",
		minRank:                  1,
		kindSet:                  map[string]struct{}{},
		out:                      &findings,
		repeatedStringCandidates: &candidates,
		stringCounts:             map[string]int{},
	}

	if !ins.inspectNode(nil) {
		t.Fatal("inspectNode(nil) should return true")
	}
	// Detached literal with NoPos exercises !ok from PathEnclosingInterval.
	detached := &ast.BasicLit{Kind: token.STRING, Value: `"detached"`}
	if !ins.inspectNode(detached) {
		t.Fatal("inspectNode(detached) should return true")
	}

	// Mutate parsed BasicLit to an invalid Go string literal to hit strconv.Unquote error branch.
	ast.Inspect(parsed, func(n ast.Node) bool {
		if bl, ok := n.(*ast.BasicLit); ok && bl.Kind == token.STRING {
			bl.Value = "\"unterminated"
			if !ins.inspectNode(bl) {
				t.Error("inspectNode(unterminated) should return true")
			}
		}
		return true
	})
	if len(findings) != 0 {
		t.Fatalf("expected 0 findings for malformed literal, got %+v", findings)
	}
}

func TestFieldKeyFix_ErrorAndBoundaryPaths(t *testing.T) {
	t.Parallel()

	if _, err := LoadFieldKeyWireToConstFromModuleRoot(""); err == nil {
		t.Fatal("expected error for empty moduleRoot")
	}

	// Short path and empty CallExpr args on isFieldKeyLiteralFixSite.
	lit := &ast.BasicLit{Kind: token.STRING, Value: `"id"`}
	if isFieldKeyLiteralFixSite(nil, lit) || isFieldKeyLiteralFixSite([]ast.Node{lit}, lit) {
		t.Fatal("isFieldKeyLiteralFixSite should return false for short path")
	}
	emptyCall := &ast.CallExpr{Fun: &ast.Ident{Name: "SetField"}}
	if isFieldKeyLiteralFixSite([]ast.Node{lit, emptyCall}, lit) {
		t.Fatal("isFieldKeyLiteralFixSite should return false for empty Args")
	}

	// Import matching wire key must be skipped (hasImportAncestor) and empty pkgName infers package.
	srcWithImport := []byte("package demo\n\nimport (\n\t\"fmt\"\n\t\"github.com/zqk-os/zqk/pkg/objects\"\n)\n\nvar _ = objects.FieldKeyID\nfunc f() { _ = fmt.Sprint(map[string]any{\"id\": 1}) }\n")
	out, n, err := FixFieldKeyLiteralsInFile("demo.go", srcWithImport, map[string]string{
		"fmt": "FieldKeyFmt",
		"id":  "FieldKeyID",
	}, "")
	if err != nil {
		t.Fatalf("FixFieldKeyLiteralsInFile failed: %v", err)
	}
	if n != 1 || !strings.Contains(string(out), `"fmt"`) || !strings.Contains(string(out), "objects.FieldKeyID") {
		t.Fatalf("unexpected fix result n=%d:\n%s", n, string(out))
	}

	// Replacement yielding invalid Go syntax forces imports.Process error branch.
	if _, _, err := FixFieldKeyLiteralsInFile("bad.go", []byte("package objects\nvar m = map[string]any{\"id\": 1}\n"), map[string]string{
		"id": "123 invalid syntax",
	}, "objects"); err == nil {
		t.Fatal("expected imports.Process error for syntactically invalid replacement")
	}
}

func TestWalkAndFixFieldKeyLiterals_GitEmptyAndEscapeBoundaries(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	fkDir := filepath.Join(tmp, "pkg", "objects")
	if err := fileutil.MkdirAll(fkDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	fkPath := filepath.Join(fkDir, "field_keys.go")

	// Empty field_keys.go triggers LoadFieldKeyWireToConstName error inside resolveFieldKeyFixInputs.
	if err := fileutil.WriteFile(fkPath, []byte("package objects\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, err := WalkAndFixFieldKeyLiterals(WalkFieldKeyFixConfig{RepoRoot: tmp}); err == nil {
		t.Fatal("expected error when field_keys.go defines zero constants")
	}

	// Valid field_keys.go in non-git directory with empty FilePaths triggers gitListGoFiles error.
	if err := fileutil.WriteFile(fkPath, []byte("package objects\nconst (\n\tFieldKeyID = \"id\"\n)\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, err := WalkAndFixFieldKeyLiterals(WalkFieldKeyFixConfig{RepoRoot: tmp}); err == nil {
		t.Fatal("expected git ls-files error for non-git RepoRoot")
	}

	// Initialize an empty git repo so gitListGoFiles exercises len(out)==0 -> nil, nil.
	initCmd := execwrap.Command("git", "-C", tmp, "init", "-q")
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}
	res, err := WalkAndFixFieldKeyLiterals(WalkFieldKeyFixConfig{RepoRoot: tmp})
	if err != nil {
		t.Fatalf("expected clean walk on empty git repo, got %v", err)
	}
	if res.FilesScanned != 0 || res.FilesChanged != 0 {
		t.Fatalf("expected 0 scanned/changed on empty git repo, got %+v", res)
	}

	// Direct fixSingleFieldKeyFile escape check + zero-change file + matchesAnyPathPrefix exact & miss.
	fixRes := &WalkFieldKeyFixResult{}
	fixSingleFieldKeyFile(tmp, "../outside.go", map[string]string{"id": "FieldKeyID"}, false, fixRes)
	if len(fixRes.Errors) != 1 || !strings.Contains(fixRes.Errors[0], "escapes repo root") {
		t.Fatalf("expected repo escape error, got %+v", fixRes.Errors)
	}
	cleanPath := filepath.Join(tmp, "pkg", "clean", "clean.go")
	if err := fileutil.MkdirAll(filepath.Dir(cleanPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(cleanPath, []byte("package clean\nfunc f() {}\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	fixSingleFieldKeyFile(tmp, "pkg/clean/clean.go", map[string]string{"id": "FieldKeyID"}, false, fixRes)
	if fixRes.FilesScanned != 1 || fixRes.FilesChanged != 0 {
		t.Fatalf("expected 1 scanned and 0 changed for clean file, got %+v", fixRes)
	}
	if !matchesAnyPathPrefix("pkg/clean/clean.go", []string{"pkg/clean/clean.go"}) {
		t.Fatal("expected exact match in matchesAnyPathPrefix")
	}
	if matchesAnyPathPrefix("pkg/clean/clean.go", []string{"cmd/zqk"}) {
		t.Fatal("expected non-match in matchesAnyPathPrefix")
	}
}
