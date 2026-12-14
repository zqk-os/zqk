package search

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func createMultiFileDeterminismTree(t *testing.T) (string, int, int) {
	t.Helper()
	root := t.TempDir()

	// Create 19 Markdown files across nested directories with 356 total matching lines
	// (mirrors the multi-file scenario in issue #2866).
	subdirs := []string{"alpha", "beta", "gamma", "delta"}
	for _, sd := range subdirs {
		if err := fileutil.EnsureDir(filepath.Join(root, sd)); err != nil {
			t.Fatalf("failed creating subdir %s: %v", sd, err)
		}
	}

	totalFiles := 19
	totalMatches := 0
	for i := 0; i < totalFiles; i++ {
		sd := subdirs[i%len(subdirs)]
		fileName := fmt.Sprintf("doc_%02d.md", i)
		linesInFile := 18
		if i < 14 {
			linesInFile = 19 // 14*19 + 5*18 = 266 + 90 = 356
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# Document %02d\n\n", i)
		for l := 1; l <= linesInFile; l++ {
			fmt.Fprintf(&b, "Line %02d discusses SRT protocol alignment details for file %02d.\n", l, i)
			totalMatches++
		}
		if err := fileutil.WriteFile(filepath.Join(root, sd, fileName), []byte(b.String()), paths.FilePerm644); err != nil {
			t.Fatalf("failed writing %s: %v", fileName, err)
		}
	}

	return root, totalMatches, totalFiles
}

func assertMatchesSortedByPathAndLine(t *testing.T, matches []Match) {
	t.Helper()
	for i := 1; i < len(matches); i++ {
		prev := matches[i-1]
		curr := matches[i]
		pPrev := normalizeMatchPath(prev.File)
		pCurr := normalizeMatchPath(curr.File)
		if pPrev > pCurr || (pPrev == pCurr && prev.Line > curr.Line) {
			t.Fatalf("matches out of deterministic order at index %d: (%s:%d) before (%s:%d)",
				i, prev.File, prev.Line, curr.File, curr.Line)
		}
	}
}

func TestSearch_DeterministicOrderingAndTotalsUnderMaxTokens(t *testing.T) {
	t.Parallel()
	root, wantMatches, wantFiles := createMultiFileDeterminismTree(t)
	engine := NewEngine(root)

	const runs = 20
	var baselineCompact string
	var baselineFiles []string

	for run := 0; run < runs; run++ {
		res, err := engine.Search(context.Background(), SearchOptions{
			Query:        "SRT",
			MaxTokens:    300,
			MaxMatches:   500,
			OutputFormat: "compact",
		})
		if err != nil {
			t.Fatalf("run %d: Search failed: %v", run, err)
		}
		if !res.Truncated || res.TruncateReason != "max_tokens" {
			t.Fatalf("run %d: expected truncation by max_tokens, got truncated=%v reason=%q", run, res.Truncated, res.TruncateReason)
		}
		if res.TotalMatches != wantMatches {
			t.Fatalf("run %d: TotalMatches = %d, want %d", run, res.TotalMatches, wantMatches)
		}
		if res.TotalFiles != wantFiles {
			t.Fatalf("run %d: TotalFiles = %d, want %d", run, res.TotalFiles, wantFiles)
		}
		if len(res.Matches) == 0 || len(res.Matches) >= wantMatches {
			t.Fatalf("run %d: expected partial subset of matches, got %d of %d", run, len(res.Matches), wantMatches)
		}
		assertMatchesSortedByPathAndLine(t, res.Matches)

		compact := FormatCompact(res)
		shownFiles := countUniqueMatchFiles(res.Matches)
		wantFooter := fmt.Sprintf("# ... truncated (showing %d of %d matches in %d of %d files; max_tokens)\n",
			len(res.Matches), wantMatches, shownFiles, wantFiles)
		if !strings.HasSuffix(compact, wantFooter) {
			t.Fatalf("run %d: expected compact output to end with %q, got:\n%s", run, wantFooter, compact)
		}

		if run == 0 {
			baselineCompact = compact
			for _, m := range res.Matches {
				baselineFiles = append(baselineFiles, fmt.Sprintf("%s:%d", m.File, m.Line))
			}
		} else if compact != baselineCompact {
			t.Fatalf("run %d: non-deterministic compact output!\n--- baseline ---\n%s\n--- run %d ---\n%s",
				run, baselineCompact, run, compact)
		}
	}
	if len(baselineFiles) == 0 {
		t.Fatal("expected non-empty baseline matches")
	}
}

func TestSearch_DeterministicOrderingWithoutTruncation(t *testing.T) {
	t.Parallel()
	root, wantMatches, wantFiles := createMultiFileDeterminismTree(t)
	engine := NewEngine(root)

	var baseline string
	for run := 0; run < 20; run++ {
		res, err := engine.Search(context.Background(), SearchOptions{
			Query:        "SRT",
			MaxTokens:    50000,
			MaxMatches:   500,
			OutputFormat: "compact",
		})
		if err != nil {
			t.Fatalf("run %d: Search failed: %v", run, err)
		}
		if res.Truncated {
			t.Fatalf("run %d: expected untruncated result", run)
		}
		if res.TotalMatches != wantMatches || len(res.Matches) != wantMatches {
			t.Fatalf("run %d: got TotalMatches=%d len(Matches)=%d, want %d", run, res.TotalMatches, len(res.Matches), wantMatches)
		}
		if res.TotalFiles != wantFiles {
			t.Fatalf("run %d: TotalFiles=%d, want %d", run, res.TotalFiles, wantFiles)
		}
		assertMatchesSortedByPathAndLine(t, res.Matches)

		compact := FormatCompact(res)
		if run == 0 {
			baseline = compact
		} else if compact != baseline {
			t.Fatalf("run %d: non-deterministic untruncated output", run)
		}
	}
}

func TestSearch_ASTAndRefsDeterministicUnderMaxTokens(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Create 12 Go files with functions and references to SharedHelper.
	const numFiles = 12
	for i := 0; i < numFiles; i++ {
		var b strings.Builder
		fmt.Fprintf(&b, "package sample\n\n")
		if i == 0 {
			b.WriteString("func SharedHelper(x int) int { return x + 1 }\n\n")
		}
		for f := 0; f < 4; f++ {
			fmt.Fprintf(&b, "func Worker_%02d_%02d(v int) int {\n\treturn SharedHelper(v + %d)\n}\n\n", i, f, f)
		}
		fileName := fmt.Sprintf("pkg_%02d.go", i)
		if err := fileutil.WriteFile(filepath.Join(root, fileName), []byte(b.String()), paths.FilePerm644); err != nil {
			t.Fatalf("failed writing %s: %v", fileName, err)
		}
	}

	engine := NewEngine(root)

	t.Run("ast_mode_deterministic", func(t *testing.T) {
		var baseline string
		for run := 0; run < 20; run++ {
			res, err := engine.Search(context.Background(), SearchOptions{
				Mode:         ModeAST,
				ASTKind:      "func",
				MaxTokens:    200,
				MaxMatches:   200,
				OutputFormat: "compact",
			})
			if err != nil {
				t.Fatalf("run %d: AST Search failed: %v", run, err)
			}
			if !res.Truncated || res.TruncateReason != "max_tokens" {
				t.Fatalf("run %d: expected max_tokens truncation, got truncated=%v reason=%q", run, res.Truncated, res.TruncateReason)
			}
			// 12*4 Worker funcs + 1 SharedHelper = 49 funcs across 12 files.
			if res.TotalMatches != 49 || res.TotalFiles != numFiles {
				t.Fatalf("run %d: got TotalMatches=%d TotalFiles=%d, want 49 and %d", run, res.TotalMatches, res.TotalFiles, numFiles)
			}
			assertMatchesSortedByPathAndLine(t, res.Matches)

			out := FormatCompact(res)
			if run == 0 {
				baseline = out
			} else if out != baseline {
				t.Fatalf("run %d: non-deterministic AST output", run)
			}
		}
	})

	t.Run("refs_mode_deterministic", func(t *testing.T) {
		var baseline string
		for run := 0; run < 20; run++ {
			res, err := engine.Search(context.Background(), SearchOptions{
				Mode:         ModeRefs,
				RefsSymbol:   "SharedHelper",
				MaxTokens:    200,
				MaxMatches:   200,
				OutputFormat: "compact",
			})
			if err != nil {
				t.Fatalf("run %d: Refs Search failed: %v", run, err)
			}
			if !res.Truncated || res.TruncateReason != "max_tokens" {
				t.Fatalf("run %d: expected max_tokens truncation, got truncated=%v reason=%q", run, res.Truncated, res.TruncateReason)
			}
			// 1 definition + 48 references = 49 matches across 12 files.
			if res.TotalMatches != 49 || res.TotalFiles != numFiles {
				t.Fatalf("run %d: got TotalMatches=%d TotalFiles=%d, want 49 and %d", run, res.TotalMatches, res.TotalFiles, numFiles)
			}
			if len(res.Matches) == 0 || res.Matches[0].RefRole != RefRoleDefinition {
				t.Fatalf("run %d: expected definition first in refs output, got %+v", run, res.Matches)
			}

			out := FormatCompact(res)
			if run == 0 {
				baseline = out
			} else if out != baseline {
				t.Fatalf("run %d: non-deterministic Refs output", run)
			}
		}
	})
}

func TestSearch_FilesWithMatchesAndCountDeterministicUnderMaxMatches(t *testing.T) {
	t.Parallel()
	root, _, _ := createMultiFileDeterminismTree(t)
	engine := NewEngine(root)

	var baselineFiles, baselineCounts string
	for run := 0; run < 20; run++ {
		resL, err := engine.Search(context.Background(), SearchOptions{
			Query:            "SRT",
			FilesWithMatches: true,
			MaxMatches:       5,
			OutputFormat:     "compact",
		})
		if err != nil {
			t.Fatalf("run %d: -l Search failed: %v", run, err)
		}
		if !resL.Truncated || len(resL.Files) != 5 {
			t.Fatalf("run %d: expected 5 truncated files, got truncated=%v len=%d", run, resL.Truncated, len(resL.Files))
		}
		outL := FormatFilesWithMatches(resL)
		if run == 0 {
			baselineFiles = outL
		} else if outL != baselineFiles {
			t.Fatalf("run %d: non-deterministic -l output:\n%s\nvs\n%s", run, outL, baselineFiles)
		}

		resC, err := engine.Search(context.Background(), SearchOptions{
			Query:        "SRT",
			Count:        true,
			MaxMatches:   5,
			OutputFormat: "compact",
		})
		if err != nil {
			t.Fatalf("run %d: -c Search failed: %v", run, err)
		}
		if !resC.Truncated || len(resC.FileCounts) != 5 {
			t.Fatalf("run %d: expected 5 truncated file counts, got truncated=%v len=%d", run, resC.Truncated, len(resC.FileCounts))
		}
		outC := FormatFileCounts(resC)
		if run == 0 {
			baselineCounts = outC
		} else if outC != baselineCounts {
			t.Fatalf("run %d: non-deterministic -c output:\n%s\nvs\n%s", run, outC, baselineCounts)
		}
	}
}
