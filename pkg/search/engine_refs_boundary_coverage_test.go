package search

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newTestEngine(t *testing.T) (string, *Engine) {
	t.Helper()
	t.Parallel()
	root := t.TempDir()
	return root, NewEngine(root)
}

func TestEngine_PruneScopePersistAndMatcherBoundaries(t *testing.T) {
	root, eng := newTestEngine(t)

	if !isPathWithinRoot(root, root) {
		t.Fatal("expected exact root match in isPathWithinRoot")
	}

	sub := filepath.Join(root, "sub")
	scope := eng.buildPruneScope(sub, SearchOptions{
		FileExtensions:  []string{".go"},
		IncludePatterns: []string{"*.go"},
		ExcludePatterns: []string{"skip_*.go"},
	})
	if scope == nil {
		t.Fatal("expected non-nil prune scope for filtered subdir")
	}
	if scope(filepath.Join(root, "outside.go")) {
		t.Fatal("expected file outside target root to be excluded from prune scope")
	}
	if scope(filepath.Join(sub, "doc.md")) {
		t.Fatal("expected mismatched extension to be excluded from prune scope")
	}
	if scope(filepath.Join(sub, "skip_me.go")) {
		t.Fatal("expected excluded pattern to be false in prune scope")
	}
	if !scope(filepath.Join(sub, "keep.go")) {
		t.Fatal("expected matching go file to be true in prune scope")
	}
	includeOnly := eng.buildPruneScope(sub, SearchOptions{IncludePatterns: []string{"only_*.go"}})
	if includeOnly(filepath.Join(sub, "other.go")) {
		t.Fatal("expected non-matching include pattern to return false")
	}

	// persistIndex nil/empty guard and EnsureDir/SaveToFile failure when cache parent is a file.
	if p, sz := (&Engine{}).persistIndex(nil); p != "" || sz != 0 {
		t.Fatalf("expected empty persistIndex for nil idx, got (%q, %d)", p, sz)
	}
	blockedRoot := t.TempDir()
	cachePath := NewEngine(blockedRoot).CachePath()
	parentDir := filepath.Dir(cachePath)
	if err := fileutil.MkdirAll(filepath.Dir(parentDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cache grandparent: %v", err)
	}
	if err := fileutil.WriteStandardFile(parentDir, []byte("blocks-dir")); err != nil {
		t.Fatalf("write blocking cache parent file: %v", err)
	}
	if _, sz := NewEngine(blockedRoot).persistIndex(NewTrigramIndex()); sz != 0 {
		t.Fatalf("expected 0 bytes when cache dir blocked, got %d", sz)
	}

	// Empty query matchers and word-boundary rejection.
	emptyMatcher := buildTextLineMatcher(SearchOptions{Query: ""}, nil)
	if _, _, ok := emptyMatcher([]byte("anything")); ok {
		t.Fatal("expected empty query matcher to return false")
	}
	if buildQuickFileMatcher(SearchOptions{Query: ""}, nil) != nil {
		t.Fatal("expected nil quick file matcher for empty query")
	}
	wordMatcher := buildTextLineMatcher(SearchOptions{Query: "foo", WordMatch: true}, nil)
	if _, _, ok := wordMatcher([]byte("foobar")); ok {
		t.Fatal("expected non-boundary match to return false")
	}
	if !hasLineMatch([]byte("tail foo"), wordMatcher) {
		t.Fatal("expected hasLineMatch to match last line without trailing newline")
	}
	if got := countLineMatches([]byte("bar\nfoo"), wordMatcher); got != 1 {
		t.Fatalf("countLineMatches last line = %d, want 1", got)
	}
}

func TestEngine_SearchModesErrorsAndDeterministicSort(t *testing.T) {
	root, eng := newTestEngine(t)
	missing := filepath.Join(root, "does-not-exist")

	if _, err := eng.BuildTrigramIndexStats(SearchOptions{Path: missing}); err == nil {
		t.Fatal("expected BuildTrigramIndexStats error for missing path")
	}
	if _, err := eng.LoadOrBuildIndex(SearchOptions{Path: missing}); err == nil {
		t.Fatal("expected LoadOrBuildIndex error for missing path")
	}
	if _, err := eng.Search(context.Background(), SearchOptions{Path: missing, Query: "abc"}); err == nil {
		t.Fatal("expected Search text error for missing path")
	}
	if _, err := eng.Search(context.Background(), SearchOptions{Path: missing, Mode: ModeAST}); err == nil {
		t.Fatal("expected Search AST error for missing path")
	}

	// Long AST signature (>500 chars) + FilesWithMatches & Count on ModeAST.
	longParam := strings.Repeat("p", 520)
	goFile := filepath.Join(root, "sample.go")
	src := fmt.Sprintf("package sample\n\nfunc LongSig(%s int) {\n\t_ = %s\n}\n", longParam, longParam)
	if err := fileutil.WriteStandardFile(goFile, []byte(src)); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}
	binFile := filepath.Join(root, "bin.txt")
	if err := fileutil.WriteStandardFile(binFile, []byte("abc\x00def")); err != nil {
		t.Fatalf("write bin.txt: %v", err)
	}

	resAST, err := eng.Search(context.Background(), SearchOptions{Mode: ModeAST, Query: "LongSig"})
	if err != nil || len(resAST.Matches) != 1 || !strings.HasSuffix(resAST.Matches[0].LineContent, "... [truncated]") {
		t.Fatalf("expected truncated AST match, got res=%+v err=%v", resAST, err)
	}
	resASTFiles, err := eng.Search(context.Background(), SearchOptions{Mode: ModeAST, FilesWithMatches: true})
	if err != nil || len(resASTFiles.Files) != 1 {
		t.Fatalf("expected 1 AST file match, got res=%+v err=%v", resASTFiles, err)
	}
	resASTCount, err := eng.Search(context.Background(), SearchOptions{Mode: ModeAST, Count: true})
	if err != nil || len(resASTCount.FileCounts) != 1 {
		t.Fatalf("expected 1 AST file count, got res=%+v err=%v", resASTCount, err)
	}

	// processTextSearchFile edge branches (binary, no-line-match in FilesWithMatches/Count/LineSearch).
	state := newSearchExecutionState(2, 4)
	neverMatch := func([]byte) (int, int, bool) { return 0, 0, false }
	eng.processTextSearchFile(binFile, SearchOptions{Query: "abc"}, nil, neverMatch, state)
	eng.processTextSearchFile(goFile, SearchOptions{FilesWithMatches: true}, nil, neverMatch, state)
	eng.processTextSearchFile(goFile, SearchOptions{Count: true}, nil, neverMatch, state)
	eng.processTextSearchFile(goFile, SearchOptions{}, nil, neverMatch, state)
	state.collectFileMatch("dup.go", 1, SearchOptions{FilesWithMatches: true})
	state.collectFileMatch("dup.go", 1, SearchOptions{FilesWithMatches: true})
	if len(state.collectedFiles) != 1 {
		t.Fatalf("expected duplicate file suppressed, got %v", state.collectedFiles)
	}

	// sortMatchesDeterministically tie-breakers: EndLine, SymbolKind, SymbolName, LineContent.
	ties := []Match{
		{File: "a.go", Line: 1, Column: 1, EndLine: 5, SymbolKind: "func", SymbolName: "B", LineContent: "z"},
		{File: "a.go", Line: 1, Column: 1, EndLine: 2, SymbolKind: "func", SymbolName: "B", LineContent: "z"},
		{File: "a.go", Line: 1, Column: 1, EndLine: 5, SymbolKind: "const", SymbolName: "B", LineContent: "z"},
		{File: "a.go", Line: 1, Column: 1, EndLine: 5, SymbolKind: "func", SymbolName: "A", LineContent: "z"},
		{File: "a.go", Line: 1, Column: 1, EndLine: 5, SymbolKind: "func", SymbolName: "B", LineContent: "a"},
	}
	sortMatchesDeterministically(ties)
	if ties[0].EndLine != 2 || ties[1].SymbolKind != "const" || ties[2].SymbolName != "A" || ties[3].LineContent != "a" {
		t.Fatalf("unexpected tie-break order: %+v", ties)
	}
}

func TestGitIgnore_AncestorDirAndMalformedRuleBoundaries(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	// Create .git marker and ancestor .gitignore + nested sub directory.
	if err := fileutil.MkdirAll(filepath.Join(repo, ".git"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(repo, ".gitignore"), []byte("# comment\n!\n/\n!/\nsecrets/\nnested/only/\n")); err != nil {
		t.Fatalf("write root .gitignore: %v", err)
	}
	sub := filepath.Join(repo, "sub")
	if err := fileutil.MkdirAll(sub, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	// Make nested .gitignore a directory to exercise ReadFile error path cleanly.
	if err := fileutil.MkdirAll(filepath.Join(sub, ".gitignore"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested .gitignore dir: %v", err)
	}

	m := loadGitIgnoreForRoot(sub)
	if !m.hasRules() {
		t.Fatal("expected ancestor .gitignore rules loaded across .git boundary")
	}
	m.loadNestedGitIgnore(sub, "sub")

	var nilMatcher *gitIgnoreMatcher
	nilMatcher.loadNestedGitIgnore(sub, "sub")
	if nilMatcher.IsIgnored("a.go", false) {
		t.Fatal("expected nil matcher to return false")
	}
	if m.IsIgnored(".", false) || m.IsIgnored("", false) {
		t.Fatal("expected empty/dot path to return false")
	}
	if !m.IsIgnored("deep/secrets/key.pem", false) {
		t.Fatal("expected file under unanchored dir-only rule secrets/ to be ignored")
	}
	if !m.IsIgnored("nested/only/file.txt", false) {
		t.Fatal("expected file under anchored dir-only rule nested/only/ to be ignored")
	}
	if m.IsIgnored("other/file.txt", false) {
		t.Fatal("expected unrelated file not to be ignored")
	}

	// Root .gitignore as directory hits ReadFile continue branch in loadGitIgnoreForRoot.
	badGitRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(badGitRoot, ".gitignore"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir root .gitignore dir: %v", err)
	}
	if loadGitIgnoreForRoot(badGitRoot).hasRules() {
		t.Fatal("expected unreadable directory .gitignore to yield no rules")
	}

	// matchesAsAncestorDir when rule baseDir does not match rel.
	scoped := gitIgnoreRule{baseDir: "pkg", pattern: "tmp", dirOnly: true}
	if scoped.matchesAsAncestorDir("other/tmp/a.txt") {
		t.Fatal("expected scoped rule not to match outside baseDir")
	}
}

func TestWalkerAndPolyglotStats_BoundaryPaths(t *testing.T) {
	t.Parallel()

	// Walker ShouldSkipDir custom exclude and IncludeVendor branches.
	if !ShouldSkipDir("Generated", false, []string{"generated"}) {
		t.Fatal("expected case-insensitive custom exclude match")
	}
	if !shouldSkipDirForOptions("vendor", "vendor", SearchOptions{IncludeVendor: true, ExcludePatterns: []string{"vendor"}}) {
		t.Fatal("expected vendor excluded when explicitly listed in ExcludePatterns")
	}
	if shouldSkipDirForOptions("vendor", "vendor", SearchOptions{IncludeVendor: true}) {
		t.Fatal("expected vendor included when IncludeVendor=true and not excluded")
	}

	root := t.TempDir()
	goFile := filepath.Join(root, "alpha.go")
	if err := fileutil.WriteStandardFile(goFile, []byte("package alpha\n\nfunc Hello() {}\nconst A = 1\n")); err != nil {
		t.Fatalf("write alpha.go: %v", err)
	}
	binFile := filepath.Join(root, "raw.go")
	if err := fileutil.WriteStandardFile(binFile, []byte("bin\x00data")); err != nil {
		t.Fatalf("write raw.go: %v", err)
	}
	execFile := filepath.Join(root, "compiled_tool")
	if err := fileutil.WriteFile(execFile, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatalf("write compiled_tool: %v", err)
	}
	cacheFile := filepath.Join(root, "meta_cache.json")
	if err := fileutil.WriteStandardFile(cacheFile, []byte("{}")); err != nil {
		t.Fatalf("write meta_cache.json: %v", err)
	}
	bigFile := filepath.Join(root, "huge.go")
	if err := fileutil.WriteStandardFile(bigFile, bytes.Repeat([]byte("a"), maxCollectedFileBytes+16)); err != nil {
		t.Fatalf("write huge.go: %v", err)
	}

	// collectFilesWithMeta invalid include pattern + single-file filter rejections.
	if _, err := collectFilesWithMeta(root, SearchOptions{IncludePatterns: []string{"["}}); err == nil {
		t.Fatal("expected error for invalid IncludePatterns")
	}
	if files, err := CollectFiles(goFile, SearchOptions{IncludePatterns: []string{"*.py"}}); err != nil || len(files) != 0 {
		t.Fatalf("expected single file filtered by IncludePatterns, got %v err=%v", files, err)
	}
	if files, err := CollectFiles(goFile, SearchOptions{ExcludePatterns: []string{"*.go"}}); err != nil || len(files) != 0 {
		t.Fatalf("expected single file filtered by ExcludePatterns, got %v err=%v", files, err)
	}
	if files, err := CollectFiles(binFile, SearchOptions{}); err != nil || len(files) != 0 {
		t.Fatalf("expected binary single file skipped, got %v err=%v", files, err)
	}
	// Directory walk skips huge.go and extensionless executable compiled_tool.
	walked, err := CollectFiles(root, SearchOptions{})
	if err != nil {
		t.Fatalf("CollectFiles dir: %v", err)
	}
	for _, f := range walked {
		if filepath.Base(f) == "huge.go" || filepath.Base(f) == "compiled_tool" {
			t.Fatalf("expected %s to be skipped by walker", f)
		}
	}

	// PolyglotIndexStats: nil ctx, single-file root, skipped files, tie-break formatting, canceled ctx.
	//nolint:staticcheck // deliberately verifying nil-context normalization guard
	stSingle, err := ComputePolyglotIndexStats(nil, goFile, PolyglotIndexStatsOptions{})
	if err != nil || stSingle.TotalFiles != 1 {
		t.Fatalf("ComputePolyglotIndexStats single file = %+v err=%v", stSingle, err)
	}
	stDir, err := ComputePolyglotIndexStats(context.Background(), root, PolyglotIndexStatsOptions{})
	if err != nil || stDir.TotalFiles != 1 {
		t.Fatalf("ComputePolyglotIndexStats dir = %+v err=%v", stDir, err)
	}
	if got := formatKindBreakdown(map[string]int{"func": 2, "const": 2}); got != "const:2, func:2" {
		t.Fatalf("formatKindBreakdown tie-break = %q", got)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := processPolyglotStatsFile(cancelCtx, goFile, PolyglotIndexStatsOptions{}, nil, map[string]*LanguageSymbolStats{}, &PolyglotIndexStats{}); err == nil {
		t.Fatal("expected error for canceled ctx in processPolyglotStatsFile")
	}
	if err := walkPolyglotStatsRoot(cancelCtx, root, mustStat(t, root), PolyglotIndexStatsOptions{}, nil, map[string]*LanguageSymbolStats{}, &PolyglotIndexStats{}); err == nil {
		t.Fatal("expected error for canceled ctx in walkPolyglotStatsRoot")
	}
}

func mustStat(t *testing.T, p string) fs.FileInfo {
	t.Helper()
	st, err := fileutil.Stat(p)
	if err != nil {
		t.Fatalf("stat %s: %v", p, err)
	}
	return st
}

func TestRefs_TrigramAndBoundaryPaths(t *testing.T) {
	root, eng := newTestEngine(t)

	// searchRefs and RefsSearchFile validation + error boundaries.
	if _, err := eng.searchRefs(context.Background(), root, SearchOptions{RefsSymbol: "  "}, time.Now()); err == nil {
		t.Fatal("expected error for blank RefsSymbol in searchRefs")
	}
	if _, err := eng.searchRefs(context.Background(), filepath.Join(root, "nope"), SearchOptions{RefsSymbol: "Target"}, time.Now()); err == nil {
		t.Fatal("expected error for missing path in searchRefs")
	}
	if _, err := RefsSearchFile("a.go", []byte("x"), SearchOptions{RefsSymbol: "  "}); err == nil {
		t.Fatal("expected error for blank RefsSymbol in RefsSearchFile")
	}
	if _, err := RefsSearchFile(filepath.Join(root, "missing.go"), nil, SearchOptions{RefsSymbol: "Target"}); err == nil {
		t.Fatal("expected error reading missing file in RefsSearchFile")
	}
	if got := narrowFilesByTrigramCandidates(nil, "abc", []string{"a.go"}); len(got) != 1 {
		t.Fatalf("expected nil idx to pass through files, got %v", got)
	}

	// Create 52 files (> trigramCacheThreshold) plus binary, long-line ref, and receiver/kind filters.
	for i := 0; i < 52; i++ {
		p := filepath.Join(root, fmt.Sprintf("f_%02d.go", i))
		content := fmt.Sprintf("package p\nfunc Helper%02d() {}\n", i)
		if i == 0 {
			longPad := strings.Repeat("x", 520)
			content = fmt.Sprintf("package p\ntype Svc struct{}\nfunc (s *Svc) TargetSym() {}\nfunc CallIt() {\n\tTargetSym() // %s\n}\n", longPad)
		}
		if err := fileutil.WriteStandardFile(p, []byte(content)); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	if err := fileutil.WriteStandardFile(filepath.Join(root, "bin.go"), []byte("TargetSym\x00bin")); err != nil {
		t.Fatalf("write bin.go: %v", err)
	}

	// Disk read path when data==nil + CaseInsensitive + ASTKind/ASTReceiver mismatches.
	f0 := filepath.Join(root, "f_00.go")
	m1, err := RefsSearchFile(f0, nil, SearchOptions{RefsSymbol: "targetsym", CaseInsensitive: true, ASTKind: "struct"})
	if err != nil || len(m1) == 0 {
		t.Fatalf("RefsSearchFile disk+caseInsensitive = (%+v, %v)", m1, err)
	}
	m2, err := RefsSearchFile(f0, nil, SearchOptions{RefsSymbol: "TargetSym", ASTReceiver: "OtherRecv"})
	if err != nil || len(m2) == 0 {
		t.Fatalf("RefsSearchFile receiver filter = (%+v, %v)", m2, err)
	}
	if mBin, err := RefsSearchFile(filepath.Join(root, "bin.go"), nil, SearchOptions{RefsSymbol: "TargetSym"}); err != nil || len(mBin) != 0 {
		t.Fatalf("expected binary file skipped, got %+v err=%v", mBin, err)
	}

	// searchRefs with >50 files triggers LoadOrBuildIndex + long-line truncation + FilesWithMatches + Count.
	rFull, err := eng.Search(context.Background(), SearchOptions{Mode: ModeRefs, RefsSymbol: "TargetSym"})
	if err != nil || len(rFull.Matches) < 2 {
		t.Fatalf("searchRefs full = %+v err=%v", rFull, err)
	}
	rFiles, err := eng.Search(context.Background(), SearchOptions{Mode: ModeRefs, RefsSymbol: "TargetSym", FilesWithMatches: true})
	if err != nil || len(rFiles.Files) != 1 {
		t.Fatalf("searchRefs FilesWithMatches = %+v err=%v", rFiles, err)
	}
	rCount, err := eng.Search(context.Background(), SearchOptions{Mode: ModeRefs, RefsSymbol: "TargetSym", Count: true})
	if err != nil || len(rCount.FileCounts) != 1 {
		t.Fatalf("searchRefs Count = %+v err=%v", rCount, err)
	}

	// computePythonDeclEndLines, computeBraceDeclEndLines, and leadingIndentWidth edge cases.
	pyDecls := []Match{{Line: 0}, {Line: 99}}
	computePythonDeclEndLines([][]byte{[]byte("\tdef f():")}, pyDecls)
	braceDecls := []Match{{Line: 0}, {Line: 1}}
	computeBraceDeclEndLines([][]byte{[]byte("fn a();"), []byte("b"), []byte("c"), []byte("d"), []byte("e"), []byte("f")}, braceDecls)
	if w := leadingIndentWidth([]byte("\t  x")); w != 6 {
		t.Fatalf("leadingIndentWidth = %d, want 6", w)
	}
}

func TestTrigramIndex_RefreshAddOnlySerializationAndLineSearch(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	f1 := filepath.Join(root, "one.txt")
	f2 := filepath.Join(root, "two.txt")
	if err := fileutil.WriteStandardFile(f1, []byte("alpha beta gamma\n")); err != nil {
		t.Fatalf("write one.txt: %v", err)
	}
	if err := fileutil.WriteStandardFile(f2, []byte("delta epsilon zeta\n")); err != nil {
		t.Fatalf("write two.txt: %v", err)
	}

	// BuildIndex with a missing file covers buildTrigramFileResult read-error skip.
	idx, err := BuildIndex([]string{f1, filepath.Join(root, "gone.txt")})
	if err != nil {
		t.Fatalf("BuildIndex: %v", err)
	}
	// FilterCandidates with disjoint trigrams hits len(candidateSet) == 0.
	if got := idx.FilterCandidates("alpha zeta"); len(got) != 0 {
		t.Fatalf("expected empty candidate intersection, got %v", got)
	}

	// Refresh: nil postings + legacy version rebuild, then duplicate file + fast add-only path.
	legacy := &TrigramIndex{version: 0, files: []string{f1}}
	cf1 := collectedFile{path: f1, meta: IndexedFileMeta{ModTimeUnixNano: mustStat(t, f1).ModTime().UnixNano(), Size: mustStat(t, f1).Size()}}
	cf2 := collectedFile{path: f2, meta: IndexedFileMeta{ModTimeUnixNano: mustStat(t, f2).ModTime().UnixNano(), Size: mustStat(t, f2).Size()}}
	if changed, err := legacy.Refresh([]collectedFile{cf1}, nil); err != nil || !changed {
		t.Fatalf("legacy Refresh = (%v, %v)", changed, err)
	}
	// Push builtAtUnixNano far past mtime so cf1 is outside racy window and add-only fast path executes.
	legacy.builtAtUnixNano = cf1.meta.ModTimeUnixNano + int64(trigramRacyWindow)*10
	if changed, err := legacy.Refresh([]collectedFile{cf1, cf1, cf2}, nil); err != nil || !changed {
		t.Fatalf("add-only Refresh = (%v, %v)", changed, err)
	}
	// isFileModified returns false on unreadable file inside racy window.
	legacy.builtAtUnixNano = cf1.meta.ModTimeUnixNano
	if mod, preRead := legacy.isFileModified(cf1.meta, collectedFile{path: filepath.Join(root, "deleted.txt"), meta: cf1.meta}); mod || len(preRead) != 0 {
		t.Fatal("expected unreadable racy-window file to return modified=false")
	}

	// SaveToFile with version==0 defaults version, and LoadIndexFromFile with nil Postings initializes map.
	zeroVer := &TrigramIndex{files: []string{f1}, fileMeta: []IndexedFileMeta{cf1.meta}}
	savePath := filepath.Join(root, "zero.idx")
	if err := zeroVer.SaveToFile(savePath); err != nil {
		t.Fatalf("SaveToFile zero version: %v", err)
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(&SerializedTrigramIndex{Version: TrigramIndexFormatVersion}); err != nil {
		t.Fatalf("gob encode: %v", err)
	}
	nilPostPath := filepath.Join(root, "nilpost.idx")
	if err := fileutil.WriteStandardFile(nilPostPath, buf.Bytes()); err != nil {
		t.Fatalf("write nilpost.idx: %v", err)
	}
	loaded, err := LoadIndexFromFile(nilPostPath)
	if err != nil || loaded.postings == nil {
		t.Fatalf("LoadIndexFromFile nil postings = (%+v, %v)", loaded, err)
	}

	// LineSearch context clamping at first and last lines.
	ms := LineSearch("a.txt", []byte("hit\nmid\nhit"), func(b []byte) (int, int, bool) {
		if bytes.Equal(b, []byte("hit")) {
			return 0, 3, true
		}
		return 0, 0, false
	}, 5)
	if len(ms) != 2 {
		t.Fatalf("LineSearch matches = %d, want 2", len(ms))
	}
}

func TestCallersAndImpact_BoundaryAndCyclePaths(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	longComment := strings.Repeat("c", 520)
	goSrc := fmt.Sprintf(`package demo

type A struct{}
type B struct{}

func Target() {}
func (a *A) Target() { Target() }
func (a *A) Shared() { Target() // %s
}
func (b *B) Shared() { Target() }
func Top() { var a A; a.Shared() }
`, longComment)
	if err := fileutil.WriteStandardFile(filepath.Join(root, "code.go"), []byte(goSrc)); err != nil {
		t.Fatalf("write code.go: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(root, "types_only.go"), []byte("package demo\ntype OnlyType struct { Ref int }\n// Target\n")); err != nil {
		t.Fatalf("write types_only.go: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(root, "empty.go"), []byte("package demo\n// Target only in comment\n")); err != nil {
		t.Fatalf("write empty.go: %v", err)
	}

	eng := NewEngine(root)
	// Absolute opts.Path + MaxMatches truncation + missing path error.
	res, err := eng.FindCallers(SearchOptions{Path: root, MaxMatches: 1}, "Target")
	if err != nil || len(res.Callers) != 1 {
		t.Fatalf("FindCallers abs+maxMatches = (%+v, %v)", res, err)
	}
	if _, err := eng.FindCallers(SearchOptions{Path: filepath.Join(root, "missing")}, "Target"); err == nil {
		t.Fatal("expected FindCallers error for missing path")
	}

	// dedupeAndSortCallers tie-break on CallerName and duplicate suppression.
	deduped := dedupeAndSortCallers([]CallerMatch{
		{File: "a.go", CallerLine: 10, CallLine: 12, CallerName: "B"},
		{File: "a.go", CallerLine: 10, CallLine: 12, CallerName: "A"},
	})
	if len(deduped) != 1 || deduped[0].CallerName != "A" {
		t.Fatalf("dedupeAndSortCallers = %+v", deduped)
	}

	// Impact: empty Root defaults to ".", invalid Paths/Root propagate errors, BFS skips already-queried families.
	if _, err := FindImpact(ImpactOptions{Root: "", Symbol: ""}); err == nil {
		t.Fatal("expected error for blank symbol in FindImpact")
	}
	if _, err := NewEngine(filepath.Join(root, "missing")).FindImpact(ImpactOptions{Symbol: "Target"}); err == nil {
		t.Fatal("expected error for missing root in FindImpact")
	}
	if _, err := eng.FindImpact(ImpactOptions{Symbol: "Target", Paths: []string{"missing-sub"}}); err == nil {
		t.Fatal("expected error for missing sub-path in FindImpact")
	}
	imp, err := eng.FindImpact(ImpactOptions{Symbol: "Target", MaxDepth: 3, MaxNodes: 50})
	if err != nil || imp.DirectCount == 0 {
		t.Fatalf("FindImpact = (%+v, %v)", imp, err)
	}

	// extensionsForImpactLang react/tsx/jsx/vue branches.
	exts, err := extensionsForImpactLang("react,tsx,jsx,vue")
	if err != nil || len(exts) != 3 {
		t.Fatalf("extensionsForImpactLang = (%v, %v)", exts, err)
	}
}
