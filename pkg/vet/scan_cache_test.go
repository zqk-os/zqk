package vet

import (
	"bytes"
	"fmt"
	"go/parser"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeScanFixtureFile(tb testing.TB, root, relPath, content string) string {
	tb.Helper()
	full := filepath.Join(root, filepath.FromSlash(relPath))
	if err := fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755); err != nil {
		tb.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
	}
	if err := fileutil.WriteFile(full, []byte(content), paths.FilePerm644); err != nil {
		tb.Fatalf("write %s: %v", full, err)
	}
	return full
}

func newFullHygieneConfig() *GatesConfig {
	cfg := DefaultConfig()
	cfg.Hygiene.CheckMagicBuffers = true
	cfg.Hygiene.GoScanDirs = []string{"pkg/"}
	return cfg
}

func buildHygieneFixtureRepo(tb testing.TB) (string, int) {
	tb.Helper()
	root := tb.TempDir()

	goroutineAndMagic := `package sample

import "bufio"

func triggerGoroutineAndAlloc(scanner *bufio.Scanner, data []byte) []byte {
	` + "go " + `func() {}()
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	return make([]byte, len(data)+1)
}
`
	antipatternAndSecurity := `package sample

import (
	"crypto/md5"
	"fmt"
	"strings"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func triggerAntipatternAndPaths(val string) ([]byte, error) {
	if strings.TrimSpace(val) == "" {
		return nil, fmt.Errorf("empty value")
	}
	p := ".zqk/forbidden.txt"
	if err := fileutil.WriteFile(p, []byte(val), 0644); err != nil {
		return nil, err
	}
	sum := md5.Sum([]byte(val))
	return sum[:], nil
}
`
	cleanFile := `// Package sample contains clean fixture code.
package sample

// CleanAdd returns the sum of two integers.
func CleanAdd(a, b int) int {
	return a + b
}
`
	testFile := `package sample

import (
	"os"
	"testing"
)

func TestSampleFileutilViolation(t *testing.T) {
	_, _ = ` + "os." + `ReadFile("nonexistent.txt")
}
`
	writeScanFixtureFile(tb, root, "pkg/sample/goroutine_magic.go", goroutineAndMagic)
	writeScanFixtureFile(tb, root, "pkg/sample/antipattern_paths.go", antipatternAndSecurity)
	writeScanFixtureFile(tb, root, "pkg/sample/clean.go", cleanFile)
	writeScanFixtureFile(tb, root, "pkg/sample/sample_test.go", testFile)
	return root, 4
}

func buildBenchmarkFixtureRepo(b *testing.B, fileCount int) string {
	b.Helper()
	root := b.TempDir()
	for i := 0; i < fileCount; i++ {
		rel := fmt.Sprintf("pkg/benchpkg/file_%03d.go", i)
		src := fmt.Sprintf(`// Package benchpkg provides deterministic benchmark fixtures.
package benchpkg

import (
	"bufio"
	"fmt"
	"strings"
)

func BenchWorker%d(scanner *bufio.Scanner, val string, data []byte) ([]byte, error) {
	if strings.TrimSpace(val) == "" {
		return nil, fmt.Errorf("blank %d")
	}
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	out := make([]byte, len(data)+%d)
	copy(out, data)
	return out, nil
}
`, i, i, (i%5)+1)
		writeScanFixtureFile(b, root, rel, src)
	}
	return root
}

func TestRepoScanCache_HitsMissesAndCloneIsolation(t *testing.T) {
	root := t.TempDir()
	alphaSrc := "// Package a holds alpha.\npackage a\n\n// Alpha returns 1.\nfunc Alpha() int { return 1 }\n"
	betaSrc := "package a\n\nfunc Beta() int { return 2 }\n"
	alphaAbs := writeScanFixtureFile(t, root, "pkg/a/alpha.go", alphaSrc)
	writeScanFixtureFile(t, root, "pkg/a/beta.go", betaSrc)
	writeScanFixtureFile(t, root, "docs/readme.md", "# readme\n")

	cache := NewRepoScanCache(root)
	if cache.Root() != root {
		t.Fatalf("Root() = %q, want %q", cache.Root(), root)
	}

	// GoFiles hit/miss telemetry, scanDir normalization, and slice clone isolation.
	goFiles1, err := cache.GoFiles([]string{"pkg/"})
	if err != nil {
		t.Fatalf("GoFiles first call: %v", err)
	}
	if len(goFiles1) != 2 {
		t.Fatalf("expected 2 go files, got %v", goFiles1)
	}
	origFirst := goFiles1[0]
	goFiles1[0] = "MUTATED/path.go"

	goFiles2, err := cache.GoFiles([]string{"pkg", "pkg/"})
	if err != nil {
		t.Fatalf("GoFiles second call: %v", err)
	}
	if goFiles2[0] != origFirst {
		t.Fatalf("GoFiles slice was not cloned: got %q, want %q", goFiles2[0], origFirst)
	}

	// GitFiles hit/miss telemetry and slice clone isolation.
	gitFiles1, err := cache.GitFiles()
	if err != nil {
		t.Fatalf("GitFiles first call: %v", err)
	}
	if len(gitFiles1) < 3 {
		t.Fatalf("expected >= 3 walked files, got %v", gitFiles1)
	}
	origGitFirst := gitFiles1[0]
	gitFiles1[0] = "MUTATED_GIT"

	gitFiles2, err := cache.GitFiles()
	if err != nil {
		t.Fatalf("GitFiles second call: %v", err)
	}
	if gitFiles2[0] != origGitFirst {
		t.Fatalf("GitFiles slice was not cloned: got %q, want %q", gitFiles2[0], origGitFirst)
	}

	// ReadFile hit/miss telemetry, abs/rel key normalization, and byte clone isolation.
	raw1, err := cache.ReadFile("pkg/a/alpha.go")
	if err != nil {
		t.Fatalf("ReadFile first call: %v", err)
	}
	if string(raw1) != alphaSrc {
		t.Fatalf("ReadFile mismatch: got %q", string(raw1))
	}
	raw1[0] = 'X'

	raw2, err := cache.ReadFile(alphaAbs)
	if err != nil {
		t.Fatalf("ReadFile abs path call: %v", err)
	}
	if string(raw2) != alphaSrc {
		t.Fatalf("ReadFile bytes were not cloned: got %q", string(raw2))
	}

	assertParseGoFileCacheAndClone(t, cache, "pkg/a/alpha.go", alphaAbs, alphaSrc)

	stats := cache.Stats()
	if stats.GoFileListMisses != 1 || stats.GoFileListHits != 1 {
		t.Errorf("GoFileList stats = (%d misses, %d hits), want (1, 1)", stats.GoFileListMisses, stats.GoFileListHits)
	}
	if stats.GitFileListMisses != 1 || stats.GitFileListHits != 1 {
		t.Errorf("GitFileList stats = (%d misses, %d hits), want (1, 1)", stats.GitFileListMisses, stats.GitFileListHits)
	}
	if stats.FileReadMisses != 1 || stats.FileReadHits != 3 {
		t.Errorf("FileRead stats = (%d misses, %d hits), want (1, 3)", stats.FileReadMisses, stats.FileReadHits)
	}
	if stats.ASTParseMisses != 2 || stats.ASTParseHits != 2 {
		t.Errorf("ASTParse stats = (%d misses, %d hits), want (2, 2)", stats.ASTParseMisses, stats.ASTParseHits)
	}
}

func assertParseGoFileCacheAndClone(t *testing.T, cache *RepoScanCache, relPath, absPath, wantSrc string) {
	t.Helper()
	fset1, ast1, src1, err := cache.ParseGoFile(relPath, 0)
	if err != nil {
		t.Fatalf("ParseGoFile mode 0 first call: %v", err)
	}
	if len(ast1.Comments) != 0 {
		t.Fatalf("expected 0 comments in mode 0, got %d", len(ast1.Comments))
	}
	src1[0] = 'Z'

	fset2, ast2, src2, err := cache.ParseGoFile(absPath, 0)
	if err != nil {
		t.Fatalf("ParseGoFile mode 0 second call: %v", err)
	}
	if fset1 != fset2 || ast1 != ast2 {
		t.Fatalf("expected identical cached FileSet and AST pointers on hit")
	}
	if string(src2) != wantSrc {
		t.Fatalf("ParseGoFile src bytes were not cloned: got %q", string(src2))
	}

	_, astComments1, _, err := cache.ParseGoFile(relPath, parser.ParseComments)
	if err != nil {
		t.Fatalf("ParseGoFile ParseComments first call: %v", err)
	}
	if len(astComments1.Comments) == 0 {
		t.Fatalf("expected comments in parser.ParseComments mode")
	}
	_, astComments2, _, err := cache.ParseGoFile(relPath, parser.ParseComments)
	if err != nil {
		t.Fatalf("ParseGoFile ParseComments second call: %v", err)
	}
	if astComments1 != astComments2 {
		t.Fatalf("expected cached AST pointer for ParseComments mode")
	}
}

func TestHygiene_RunnerParseOnceAndTelemetry(t *testing.T) {
	root, goFileCount := buildHygieneFixtureRepo(t)
	cfg := newFullHygieneConfig()
	runner := NewRunner(root, cfg)
	cache := NewRepoScanCache(root)

	findings1, err := runner.runHygieneWithCache(nil, cache)
	if err != nil {
		t.Fatalf("first runHygieneWithCache failed: %v", err)
	}
	if len(findings1) == 0 {
		t.Fatalf("expected findings on hygiene fixture repo")
	}

	stats1 := cache.Stats()
	if stats1.ASTParseMisses <= 0 || stats1.ASTParseMisses > int64(goFileCount) {
		t.Errorf("ASTParseMisses = %d, want in (0, %d]", stats1.ASTParseMisses, goFileCount)
	}
	if stats1.ASTParseHits <= 0 {
		t.Errorf("expected ASTParseHits > 0 across hygiene checks, got %d", stats1.ASTParseHits)
	}
	if stats1.GoFileListMisses != 1 {
		t.Errorf("GoFileListMisses = %d, want 1", stats1.GoFileListMisses)
	}
	if stats1.GoFileListHits <= 0 {
		t.Errorf("expected GoFileListHits > 0 across hygiene checks, got %d", stats1.GoFileListHits)
	}
	if stats1.FileReadMisses <= 0 || stats1.FileReadMisses > int64(goFileCount) {
		t.Errorf("FileReadMisses = %d, want in (0, %d]", stats1.FileReadMisses, goFileCount)
	}
	if stats1.FileReadHits <= 0 {
		t.Errorf("expected FileReadHits > 0 across hygiene checks, got %d", stats1.FileReadHits)
	}

	// Second run reusing the warm cache must incur zero new misses.
	findings2, err := runner.runHygieneWithCache(nil, cache)
	if err != nil {
		t.Fatalf("second runHygieneWithCache failed: %v", err)
	}
	stats2 := cache.Stats()
	if stats2.ASTParseMisses != stats1.ASTParseMisses {
		t.Errorf("warm cache incurred extra ASTParseMisses: %d -> %d", stats1.ASTParseMisses, stats2.ASTParseMisses)
	}
	if stats2.GoFileListMisses != stats1.GoFileListMisses {
		t.Errorf("warm cache incurred extra GoFileListMisses: %d -> %d", stats1.GoFileListMisses, stats2.GoFileListMisses)
	}
	if stats2.FileReadMisses != stats1.FileReadMisses {
		t.Errorf("warm cache incurred extra FileReadMisses: %d -> %d", stats1.FileReadMisses, stats2.FileReadMisses)
	}
	assertExactFindingParity(t, findings1, findings2)
}

func TestHygiene_UncachedVsCachedExactParity(t *testing.T) {
	root, _ := buildHygieneFixtureRepo(t)
	cfg := newFullHygieneConfig()
	runner := NewRunner(root, cfg)

	uncached, err := runner.runHygieneWithCache(nil, nil)
	if err != nil {
		t.Fatalf("uncached runHygieneWithCache failed: %v", err)
	}
	cached, err := runner.runHygieneWithCache(nil, NewRepoScanCache(root))
	if err != nil {
		t.Fatalf("cached runHygieneWithCache failed: %v", err)
	}

	requiredChecks := []string{
		"hygiene/raw_goroutine",
		"hygiene/magic_buffer",
		checkIDAllocSizeOverflow,
		"hygiene/anti_pattern_blank_check",
		"hygiene/hardcoded-path",
		"hygiene/magic-perms",
		"security/weak_crypto_hash",
		"hygiene/unmanaged_test_fileutil",
	}
	seen := make(map[string]bool, len(uncached))
	for _, f := range uncached {
		seen[f.CheckID] = true
	}
	for _, wantID := range requiredChecks {
		if !seen[wantID] {
			t.Errorf("fixture did not trigger expected check %q (seen: %v)", wantID, seen)
		}
	}

	assertExactFindingParity(t, uncached, cached)
}

func assertExactFindingParity(t *testing.T, want, got []Finding) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("finding count mismatch: uncached=%d cached=%d\nuncached=%+v\ncached=%+v", len(want), len(got), want, got)
	}
	for i := range want {
		if want[i] != got[i] {
			t.Errorf("finding[%d] mismatch:\n  want: %+v\n  got:  %+v", i, want[i], got[i])
		}
		if want[i].String() != got[i].String() {
			t.Errorf("finding[%d].String() mismatch:\n  want: %q\n  got:  %q", i, want[i].String(), got[i].String())
		}
	}
}

func TestRepoScanCache_NegativeBoundary_CorruptSyntaxAndUnreadable(t *testing.T) {
	root := t.TempDir()
	corruptSrc := "package broken\n\nfunc ((( {\n"
	writeScanFixtureFile(t, root, "pkg/broken/corrupt.go", corruptSrc)
	writeScanFixtureFile(t, root, "pkg/broken/valid.go", "package broken\n\nfunc Spawn() { go func() {}() }\n")

	dirAsFile := filepath.Join(root, "pkg", "adir")
	if err := fileutil.MkdirAll(dirAsFile, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir adir: %v", err)
	}

	cache := NewRepoScanCache(root)

	// 1. Corrupt Go syntax fails closed deterministically on first and cached repeat calls.
	fset1, ast1, src1, err1 := cache.ParseGoFile("pkg/broken/corrupt.go", 0)
	if err1 == nil {
		t.Fatalf("expected parse error for corrupt Go file")
	}
	if fset1 != nil || ast1 != nil {
		t.Fatalf("expected nil FileSet and AST on parse error")
	}
	if string(src1) != corruptSrc {
		t.Fatalf("expected raw source on parse error, got %q", string(src1))
	}
	src1[0] = 'M'

	fset2, ast2, src2, err2 := cache.ParseGoFile("pkg/broken/corrupt.go", 0)
	if err2 == nil || err2.Error() != err1.Error() {
		t.Fatalf("repeat corrupt parse error mismatch: got %v, want %v", err2, err1)
	}
	if fset2 != nil || ast2 != nil || string(src2) != corruptSrc {
		t.Fatalf("repeat corrupt parse returned corrupted state")
	}

	// 2. Nonexistent file fails closed deterministically.
	if _, err := cache.ReadFile("pkg/missing/nope.go"); err == nil {
		t.Fatalf("expected error for missing file ReadFile")
	}
	if _, err := cache.ReadFile("pkg/missing/nope.go"); err == nil {
		t.Fatalf("expected cached error for repeat missing file ReadFile")
	}
	if _, _, _, err := cache.ParseGoFile("pkg/missing/nope.go", 0); err == nil {
		t.Fatalf("expected error for missing file ParseGoFile")
	}
	if _, _, _, err := cache.ParseGoFile("pkg/missing/nope.go", 0); err == nil {
		t.Fatalf("expected cached error for repeat missing file ParseGoFile")
	}

	// 3. Directory path (always unreadable across all UIDs) fails closed.
	if _, err := cache.ReadFile("pkg/adir"); err == nil {
		t.Fatalf("expected error reading directory path")
	}
	if _, _, _, err := cache.ParseGoFile("pkg/adir", 0); err == nil {
		t.Fatalf("expected error parsing directory path")
	}

	// 4. Runner tolerates corrupt syntax alongside valid files with exact uncached parity.
	cfg := newFullHygieneConfig()
	runner := NewRunner(root, cfg)
	uncached, err := runner.runHygieneWithCache(nil, nil)
	if err != nil {
		t.Fatalf("uncached runner with corrupt file failed: %v", err)
	}
	cached, err := runner.runHygieneWithCache(nil, NewRepoScanCache(root))
	if err != nil {
		t.Fatalf("cached runner with corrupt file failed: %v", err)
	}
	assertExactFindingParity(t, uncached, cached)

	// 5. Permission-denied file (0000) fails closed in both cache and runner when non-root.
	if os.Geteuid() != 0 {
		lockedPath := writeScanFixtureFile(t, root, "pkg/locked/unreadable.go", "package locked\n")
		if err := fileutil.Chmod(lockedPath, 0); err != nil {
			t.Fatalf("chmod 0000: %v", err)
		}
		t.Cleanup(func() {
			if err := fileutil.Chmod(lockedPath, paths.FilePerm600); err != nil {
				t.Errorf("restore chmod: %v", err)
			}
		})
		if _, err := cache.ReadFile("pkg/locked/unreadable.go"); err == nil {
			t.Fatalf("expected error reading unreadable file")
		}
		if _, _, _, err := cache.ParseGoFile("pkg/locked/unreadable.go", 0); err == nil {
			t.Fatalf("expected error parsing unreadable file")
		}
		if _, err := runner.runHygieneWithCache(nil, nil); err == nil {
			t.Fatalf("expected uncached runner to fail closed on unreadable file")
		}
		if _, err := runner.runHygieneWithCache(nil, NewRepoScanCache(root)); err == nil {
			t.Fatalf("expected cached runner to fail closed on unreadable file")
		}
	}
}

func TestRepoScanCache_NegativeBoundary_NilReceiver(t *testing.T) {
	root := t.TempDir()
	okSrc := "package niltest\n\nfunc OK() int { return 42 }\n"
	corruptSrc := "package niltest\nfunc (((\n"
	writeScanFixtureFile(t, root, "pkg/sample/ok.go", okSrc)
	writeScanFixtureFile(t, root, "pkg/sample/corrupt.go", corruptSrc)
	t.Chdir(root)

	var nilCache *RepoScanCache

	if got := nilCache.Root(); got != "" {
		t.Errorf("nilCache.Root() = %q, want empty", got)
	}
	if got := nilCache.Stats(); got != (ScanCacheStats{}) {
		t.Errorf("nilCache.Stats() = %+v, want zero value", got)
	}

	goFiles, err := nilCache.GoFiles([]string{"pkg/"})
	if err != nil {
		t.Fatalf("nilCache.GoFiles failed: %v", err)
	}
	if !slices.Contains(goFiles, "pkg/sample/ok.go") || !slices.Contains(goFiles, "pkg/sample/corrupt.go") {
		t.Fatalf("nilCache.GoFiles missing expected files: %v", goFiles)
	}

	gitFiles, err := nilCache.GitFiles()
	if err != nil {
		t.Fatalf("nilCache.GitFiles failed: %v", err)
	}
	if !slices.Contains(gitFiles, "pkg/sample/ok.go") {
		t.Fatalf("nilCache.GitFiles missing expected file: %v", gitFiles)
	}

	data, err := nilCache.ReadFile("pkg/sample/ok.go")
	if err != nil || string(data) != okSrc {
		t.Fatalf("nilCache.ReadFile(ok.go) = (%q, %v), want (%q, nil)", string(data), err, okSrc)
	}
	if _, err := nilCache.ReadFile("pkg/sample/missing.go"); err == nil {
		t.Fatalf("nilCache.ReadFile(missing.go) expected error")
	}

	fset, astFile, src, err := nilCache.ParseGoFile("pkg/sample/ok.go", 0)
	if err != nil || fset == nil || astFile == nil || string(src) != okSrc {
		t.Fatalf("nilCache.ParseGoFile(ok.go) unexpected result: fset=%v ast=%v err=%v", fset, astFile, err)
	}

	fsetBad, astBad, srcBad, errBad := nilCache.ParseGoFile("pkg/sample/corrupt.go", 0)
	if errBad == nil || fsetBad != nil || astBad != nil || string(srcBad) != corruptSrc {
		t.Fatalf("nilCache.ParseGoFile(corrupt.go) unexpected result: fset=%v ast=%v err=%v", fsetBad, astBad, errBad)
	}
	if _, _, _, err := nilCache.ParseGoFile("pkg/sample/missing.go", 0); err == nil {
		t.Fatalf("nilCache.ParseGoFile(missing.go) expected error")
	}
}

func TestRepoScanCache_ConcurrentSingleFlightRace(t *testing.T) {
	root := t.TempDir()
	f1Src := "// Package conc tests concurrency.\npackage conc\n\nfunc F1() int { return 1 }\n"
	f2Src := "package conc\n\nfunc F2() int { return 2 }\n"
	badSrc := "package conc\nfunc (((\n"
	writeScanFixtureFile(t, root, "pkg/conc/f1.go", f1Src)
	writeScanFixtureFile(t, root, "pkg/conc/f2.go", f2Src)
	writeScanFixtureFile(t, root, "pkg/conc/bad.go", badSrc)

	cache := NewRepoScanCache(root)
	const workers = 24
	start := make(chan struct{})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go runConcurrentCacheWorker(&wg, start, cache, i, f1Src, errCh)
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent worker error: %v", err)
	}

	stats := cache.Stats()
	if stats.GoFileListMisses != 1 || stats.GoFileListHits != workers-1 {
		t.Errorf("GoFileList stats = (%d misses, %d hits), want (1, %d)", stats.GoFileListMisses, stats.GoFileListHits, workers-1)
	}
	if stats.GitFileListMisses != 1 || stats.GitFileListHits != workers-1 {
		t.Errorf("GitFileList stats = (%d misses, %d hits), want (1, %d)", stats.GitFileListMisses, stats.GitFileListHits, workers-1)
	}
	if stats.ASTParseMisses != 4 || stats.ASTParseHits != 4*(workers-1) {
		t.Errorf("ASTParse stats = (%d misses, %d hits), want (4, %d)", stats.ASTParseMisses, stats.ASTParseHits, 4*(workers-1))
	}
	if stats.FileReadMisses != 3 {
		t.Errorf("FileReadMisses = %d, want 3", stats.FileReadMisses)
	}
}

func runConcurrentCacheWorker(wg *sync.WaitGroup, start <-chan struct{}, cache *RepoScanCache, id int, wantF1 string, errCh chan<- error) {
	defer wg.Done()
	<-start
	if err := exerciseConcurrentCacheWorker(cache, id, wantF1); err != nil {
		errCh <- err
	}
}

func exerciseConcurrentCacheWorker(cache *RepoScanCache, id int, wantF1 string) error {
	goFiles, err := cache.GoFiles([]string{"pkg/"})
	if err != nil || len(goFiles) != 3 {
		return fmt.Errorf("worker %d GoFiles: len=%d err=%v", id, len(goFiles), err)
	}
	goFiles[0] = "MUTATED"

	gitFiles, err := cache.GitFiles()
	if err != nil || len(gitFiles) < 3 {
		return fmt.Errorf("worker %d GitFiles: len=%d err=%v", id, len(gitFiles), err)
	}
	gitFiles[0] = "MUTATED"

	raw, err := cache.ReadFile("pkg/conc/f1.go")
	if err != nil || !bytes.Equal(raw, []byte(wantF1)) {
		return fmt.Errorf("worker %d ReadFile: err=%v", id, err)
	}
	raw[0] = 'X'

	_, f1AST, src1, err := cache.ParseGoFile("pkg/conc/f1.go", 0)
	if err != nil || f1AST == nil || f1AST.Name.Name != "conc" || !bytes.Equal(src1, []byte(wantF1)) {
		return fmt.Errorf("worker %d ParseGoFile(f1, 0): err=%v", id, err)
	}
	src1[0] = 'Y'

	_, f1Comments, _, err := cache.ParseGoFile("pkg/conc/f1.go", parser.ParseComments)
	if err != nil || f1Comments == nil || len(f1Comments.Comments) == 0 {
		return fmt.Errorf("worker %d ParseGoFile(f1, ParseComments): err=%v", id, err)
	}

	_, f2AST, _, err := cache.ParseGoFile("pkg/conc/f2.go", 0)
	if err != nil || f2AST == nil || f2AST.Name.Name != "conc" {
		return fmt.Errorf("worker %d ParseGoFile(f2, 0): err=%v", id, err)
	}

	if _, _, _, badErr := cache.ParseGoFile("pkg/conc/bad.go", 0); badErr == nil || !strings.Contains(badErr.Error(), "expected") {
		return fmt.Errorf("worker %d ParseGoFile(bad.go): got err=%v", id, badErr)
	}

	stats := cache.Stats()
	if stats.ASTParseMisses < 1 {
		return fmt.Errorf("worker %d Stats: expected ASTParseMisses >= 1, got %d", id, stats.ASTParseMisses)
	}
	return nil
}

func BenchmarkHygieneScanCache(b *testing.B) {
	root := buildBenchmarkFixtureRepo(b, 40)
	cfg := newFullHygieneConfig()
	runner := NewRunner(root, cfg)

	b.Run("Uncached", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			findings, err := runner.runHygieneWithCache(nil, nil)
			if err != nil {
				b.Fatalf("uncached runHygieneWithCache: %v", err)
			}
			if len(findings) == 0 {
				b.Fatalf("expected non-empty findings")
			}
		}
	})

	b.Run("Cached", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			cache := NewRepoScanCache(root)
			findings, err := runner.runHygieneWithCache(nil, cache)
			if err != nil {
				b.Fatalf("cached runHygieneWithCache: %v", err)
			}
			if len(findings) == 0 {
				b.Fatalf("expected non-empty findings")
			}
		}
	})
}
