package search

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeStatsFixtureFile(t *testing.T, root, relPath string, content []byte) {
	t.Helper()
	fullPath := filepath.Join(root, relPath)
	if err := fileutil.MkdirAll(filepath.Dir(fullPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(fullPath), err)
	}
	if err := fileutil.WriteFile(fullPath, content, paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", fullPath, err)
	}
}

func TestPolyglotIndexStatsStaticFloor(t *testing.T) {
	t.Run("empty directory with zero-value options", func(t *testing.T) {
		dir := t.TempDir()
		stats, err := ComputePolyglotIndexStats(context.Background(), dir, PolyglotIndexStatsOptions{})
		if err != nil {
			t.Fatalf("unexpected error on empty dir: %v", err)
		}
		if stats.TotalFiles != 0 || stats.TotalIndexedFiles != 0 || stats.TotalSymbols != 0 {
			t.Fatalf("expected all zero totals, got %+v", stats)
		}
		if stats.LanguagesDetected != 0 || len(stats.ByLanguage) != 0 {
			t.Fatalf("expected zero languages, got %+v", stats)
		}
		if stats.Truncated {
			t.Fatalf("expected Truncated=false on empty dir")
		}
		formatted := FormatPolyglotIndexStats(stats)
		if !strings.Contains(formatted, "No recognized source files found.") {
			t.Fatalf("expected empty summary message, got:\n%s", formatted)
		}
	})

	t.Run("non-existent root returns error", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		if _, err := ComputePolyglotIndexStats(context.Background(), missing, PolyglotIndexStatsOptions{}); err == nil {
			t.Fatalf("expected error for non-existent root, got nil")
		}
	})

	t.Run("empty root returns error", func(t *testing.T) {
		if _, err := ComputePolyglotIndexStats(context.Background(), "   ", PolyglotIndexStatsOptions{}); err == nil {
			t.Fatalf("expected error for empty root, got nil")
		}
	})

	t.Run("nil stats formatting", func(t *testing.T) {
		formatted := FormatPolyglotIndexStats(nil)
		if !strings.Contains(formatted, "No polyglot index stats available.") {
			t.Fatalf("unexpected nil formatting: %q", formatted)
		}
	})
}

func TestPolyglotIndexStatsMultiLanguageDynamic(t *testing.T) {
	dir := t.TempDir()

	// Go: 2 files (1 with 3 symbols, 1 comments-only -> 50% coverage)
	writeStatsFixtureFile(t, dir, "cmd/app.go", []byte(`package app

type Engine struct{}

func NewEngine() *Engine { return &Engine{} }

func (e *Engine) Run() {}
`))
	writeStatsFixtureFile(t, dir, "cmd/doc.go", []byte(`// Package app contains comments only and no declarations.
package app
`))

	// Python: 1 file with 3 symbols (class + method + func -> 100% coverage)
	writeStatsFixtureFile(t, dir, "scripts/worker.py", []byte(`class Worker:
    def process(self, item):
        return item

def main():
    return Worker()
`))

	// TypeScript: 1 file with 4 symbols (interface + class + method + func -> 100% coverage)
	writeStatsFixtureFile(t, dir, "web/service.ts", []byte(`export interface Config {
  port: number;
}

export class Service {
  start() {
    return true;
  }
}

export function boot() {
  return new Service();
}
`))

	// Rust: 1 file with 2 symbols (struct + fn -> 100% coverage)
	writeStatsFixtureFile(t, dir, "core/lib.rs", []byte(`pub struct Ledger {
    pub count: u64,
}

pub fn init_ledger() -> Ledger {
    Ledger { count: 0 }
}
`))

	// Java: 1 file with 2 symbols (class + method -> 100% coverage)
	writeStatsFixtureFile(t, dir, "jvm/Main.java", []byte(`public class Main {
    public static void run() {
    }
}
`))

	// Ruby (1 symbol -> 100% coverage) & Shell (script without functions -> 0 symbols, 0% coverage)
	writeStatsFixtureFile(t, dir, "ops/helper.rb", []byte("def greet\n  puts 'hi'\nend\n"))
	writeStatsFixtureFile(t, dir, "ops/deploy.sh", []byte("#!/usr/bin/env bash\necho ok\n"))

	stats, err := ComputePolyglotIndexStats(context.Background(), dir, PolyglotIndexStatsOptions{})
	if err != nil {
		t.Fatalf("ComputePolyglotIndexStats failed: %v", err)
	}

	if stats.Truncated {
		t.Fatalf("expected Truncated=false")
	}
	if stats.TotalFiles != 8 {
		t.Fatalf("expected TotalFiles=8, got %d", stats.TotalFiles)
	}
	if stats.TotalIndexedFiles != 6 {
		t.Fatalf("expected TotalIndexedFiles=6, got %d", stats.TotalIndexedFiles)
	}
	if stats.LanguagesDetected != 7 {
		t.Fatalf("expected LanguagesDetected=7, got %d", stats.LanguagesDetected)
	}
	if stats.TotalBytes <= 0 {
		t.Fatalf("expected positive TotalBytes, got %d", stats.TotalBytes)
	}

	byLang := make(map[string]LanguageSymbolStats, len(stats.ByLanguage))
	for _, entry := range stats.ByLanguage {
		byLang[entry.Language] = entry
	}

	// Verify Go partial coverage (1 of 2 files has symbols -> 50.0%)
	goStats, ok := byLang["go"]
	if !ok {
		t.Fatalf("expected go stats present")
	}
	if goStats.FilesScanned != 2 || goStats.FilesWithSymbols != 1 || goStats.SymbolCount != 3 {
		t.Fatalf("unexpected go stats: %+v", goStats)
	}
	if goStats.CoveragePct != 50.0 {
		t.Fatalf("expected go CoveragePct=50.0, got %.2f", goStats.CoveragePct)
	}
	if goStats.Kinds["struct"] != 1 || goStats.Kinds["func"] != 1 || goStats.Kinds["method"] != 1 {
		t.Fatalf("unexpected go kinds: %+v", goStats.Kinds)
	}

	// Verify TypeScript (4 symbols, 100% coverage)
	tsStats, ok := byLang["typescript"]
	if !ok {
		t.Fatalf("expected typescript stats present")
	}
	if tsStats.FilesScanned != 1 || tsStats.FilesWithSymbols != 1 || tsStats.SymbolCount != 4 || tsStats.CoveragePct != 100.0 {
		t.Fatalf("unexpected typescript stats: %+v", tsStats)
	}

	// Verify Python (3 symbols, 100% coverage)
	pyStats, ok := byLang["python"]
	if !ok {
		t.Fatalf("expected python stats present")
	}
	if pyStats.FilesScanned != 1 || pyStats.FilesWithSymbols != 1 || pyStats.SymbolCount != 3 || pyStats.CoveragePct != 100.0 {
		t.Fatalf("unexpected python stats: %+v", pyStats)
	}

	// Verify Rust & Java (2 symbols each, 100% coverage)
	if byLang["rust"].SymbolCount != 2 || byLang["rust"].CoveragePct != 100.0 {
		t.Fatalf("unexpected rust stats: %+v", byLang["rust"])
	}
	if byLang["java"].SymbolCount != 2 || byLang["java"].CoveragePct != 100.0 {
		t.Fatalf("unexpected java stats: %+v", byLang["java"])
	}

	// Verify Ruby (1 symbol, 100% coverage) & Shell (no functions in fixture -> 0 symbols, 0% coverage)
	if byLang["ruby"].FilesScanned != 1 || byLang["ruby"].FilesWithSymbols != 1 || byLang["ruby"].SymbolCount != 1 || byLang["ruby"].CoveragePct != 100.0 {
		t.Fatalf("unexpected ruby stats: %+v", byLang["ruby"])
	}
	if byLang["shell"].FilesScanned != 1 || byLang["shell"].FilesWithSymbols != 0 || byLang["shell"].CoveragePct != 0 {
		t.Fatalf("unexpected shell stats: %+v", byLang["shell"])
	}

	// Verify deterministic sort order:
	// SymbolCount desc -> FilesScanned desc -> Language asc
	// Expected: typescript(4,1), go(3,2), python(3,1), java(2,1), rust(2,1), ruby(1,1), shell(0,1)
	expectedOrder := []string{"typescript", "go", "python", "java", "rust", "ruby", "shell"}
	if len(stats.ByLanguage) != len(expectedOrder) {
		t.Fatalf("expected %d languages, got %d", len(expectedOrder), len(stats.ByLanguage))
	}
	for i, want := range expectedOrder {
		if stats.ByLanguage[i].Language != want {
			t.Fatalf("sort order mismatch at index %d: want %s, got %s (full=%+v)", i, want, stats.ByLanguage[i].Language, stats.ByLanguage)
		}
	}

	// Verify human-readable formatter output
	formatted := FormatPolyglotIndexStats(stats)
	for _, needle := range []string{"LANGUAGE", "typescript", "go", "python", "50.00%", "100.00%", "0.00%"} {
		if !strings.Contains(formatted, needle) {
			t.Fatalf("expected formatted output to contain %q, got:\n%s", needle, formatted)
		}
	}
}

func TestPolyglotIndexStatsBoundaries(t *testing.T) {
	t.Run("language filter restricts scanned languages", func(t *testing.T) {
		dir := t.TempDir()
		writeStatsFixtureFile(t, dir, "a.go", []byte("package a\nfunc Alpha() {}\n"))
		writeStatsFixtureFile(t, dir, "b.py", []byte("def beta():\n    pass\n"))
		writeStatsFixtureFile(t, dir, "c.rs", []byte("pub fn gamma() {}\n"))

		stats, err := ComputePolyglotIndexStats(context.Background(), dir, PolyglotIndexStatsOptions{
			Languages: []string{"go", "python"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if stats.TotalFiles != 2 || stats.LanguagesDetected != 2 {
			t.Fatalf("expected 2 filtered files/languages, got %+v", stats)
		}
		for _, entry := range stats.ByLanguage {
			if entry.Language != "go" && entry.Language != "python" {
				t.Fatalf("unexpected language after filter: %s", entry.Language)
			}
		}
	})

	t.Run("MaxFiles sets Truncated flag and bounds scan", func(t *testing.T) {
		dir := t.TempDir()
		writeStatsFixtureFile(t, dir, "a.go", []byte("package a\nfunc A() {}\n"))
		writeStatsFixtureFile(t, dir, "b.go", []byte("package b\nfunc B() {}\n"))
		writeStatsFixtureFile(t, dir, "c.go", []byte("package c\nfunc C() {}\n"))

		stats, err := ComputePolyglotIndexStats(context.Background(), dir, PolyglotIndexStatsOptions{
			MaxFiles: 2,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !stats.Truncated {
			t.Fatalf("expected Truncated=true when MaxFiles=2 and 3 files exist")
		}
		if stats.TotalFiles != 2 {
			t.Fatalf("expected TotalFiles=2, got %d", stats.TotalFiles)
		}
		formatted := FormatPolyglotIndexStats(stats)
		if !strings.Contains(formatted, "[truncated]") {
			t.Fatalf("expected [truncated] marker in formatted output:\n%s", formatted)
		}
	})

	t.Run("cancelled context aborts immediately", func(t *testing.T) {
		dir := t.TempDir()
		writeStatsFixtureFile(t, dir, "a.go", []byte("package a\nfunc A() {}\n"))

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := ComputePolyglotIndexStats(ctx, dir, PolyglotIndexStatsOptions{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	})

	t.Run("binary, unrecognized, and ignored-dir files are skipped cleanly", func(t *testing.T) {
		dir := t.TempDir()
		writeStatsFixtureFile(t, dir, "good.go", []byte("package good\nfunc Valid() {}\n"))
		writeStatsFixtureFile(t, dir, "binary.go", []byte{0x00, 0x01, 0x02, 0x03, 'p', 'a', 'c', 'k'})
		writeStatsFixtureFile(t, dir, "notes.txt", []byte("plain text file\n"))
		writeStatsFixtureFile(t, dir, "blob.xyz", []byte("unrecognized extension\n"))
		writeStatsFixtureFile(t, dir, "node_modules/pkg/index.ts", []byte("export function ignored() {}\n"))
		writeStatsFixtureFile(t, dir, "vendor/lib/lib.go", []byte("package lib\nfunc Ignored() {}\n"))

		stats, err := ComputePolyglotIndexStats(context.Background(), dir, PolyglotIndexStatsOptions{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if stats.TotalFiles != 1 || stats.TotalIndexedFiles != 1 || stats.TotalSymbols != 1 {
			t.Fatalf("expected only good.go counted, got %+v", stats)
		}
		if len(stats.ByLanguage) != 1 || stats.ByLanguage[0].Language != "go" {
			t.Fatalf("expected only go language, got %+v", stats.ByLanguage)
		}
	})
}

func TestFormatPolyglotIndexStats_PinsLayout(t *testing.T) {
	stats := &PolyglotIndexStats{
		Root:              "/repo",
		TotalFiles:        12,
		TotalIndexedFiles: 9,
		TotalSymbols:      140,
		TotalBytes:        3 << 20,
		LanguagesDetected: 2,
		DurationMs:        87,
		Truncated:         true,
		ByLanguage: []LanguageSymbolStats{
			{Language: "go", FilesScanned: 10, FilesWithSymbols: 8, SymbolCount: 120, Kinds: map[string]int{"func": 80, "struct": 40}, TotalBytes: 2 << 20, CoveragePct: 80},
			{Language: "typescript", FilesScanned: 2, FilesWithSymbols: 1, SymbolCount: 20, TotalBytes: 1 << 20, CoveragePct: 50},
		},
	}

	want := strings.Join([]string{
		"Polyglot Symbol Index Stats (/repo) [truncated]\n",
		"Files: 12 | Indexed: 9 (75.00%) | Symbols: 140 | Languages: 2 | Size: 3.00 MiB | Duration: 87ms\n",
		"\n",
		"LANGUAGE    FILES  INDEXED  SYMBOLS  COVERAGE  SIZE      KINDS\n",
		"go          10     8        120      80.00%    2.00 MiB  func:80, struct:40\n",
		"typescript  2      1        20       50.00%    1.00 MiB  -\n",
	}, "")
	if got := FormatPolyglotIndexStats(stats); got != want {
		t.Errorf("FormatPolyglotIndexStats layout changed:\ngot:\n%s\nwant:\n%s", got, want)
	}
}
