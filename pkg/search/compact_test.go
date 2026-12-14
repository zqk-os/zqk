package search

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFormatCompact_GroupsByFileAndShrinksVsJSON(t *testing.T) {
	t.Parallel()

	res := &SearchResult{
		TotalMatches: 4,
		Matches: []Match{
			{
				File:          "pkg/search/engine.go",
				Line:          10,
				Column:        5,
				LineContent:   "func (e *Engine) Search(ctx context.Context) error {",
				ContextBefore: []string{"// Search executes a query."},
			},
			{
				File:        "pkg/search/engine.go",
				Line:        25,
				Column:      2,
				LineContent: "return e.searchText(ctx)",
			},
			{
				File:        "pkg/search/budget.go",
				Line:        42,
				Column:      1,
				LineContent: "func EstimateTokens(s string) int {",
				SymbolKind:  "func",
				SymbolName:  "EstimateTokens",
			},
			{
				File:        "pkg/search/engine.go",
				Line:        99,
				Column:      1,
				LineContent: "func (e *Engine) Stop() {}",
				SymbolKind:  "method",
				Receiver:    "Engine",
				SymbolName:  "Stop",
			},
		},
	}

	compact := FormatCompact(res)
	wantSubstrings := []string{
		"pkg/search/engine.go\n",
		"  - // Search executes a query.\n",
		"  10:func (e *Engine) Search(ctx context.Context) error {\n",
		"  25:return e.searchText(ctx)\n",
		"  99:[method] (Engine) Stop: func (e *Engine) Stop() {}\n",
		"pkg/search/budget.go\n",
		"  42:[func] EstimateTokens: func EstimateTokens(s string) int {\n",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(compact, want) {
			t.Errorf("expected compact output to contain %q, got:\n%s", want, compact)
		}
	}
	if strings.Count(compact, "pkg/search/engine.go") != 1 {
		t.Errorf("expected file header to appear once for grouped matches, got:\n%s", compact)
	}
	if strings.Contains(compact, `"line_content"`) || strings.Contains(compact, `"matches"`) {
		t.Errorf("compact output must not contain JSON envelope keys, got:\n%s", compact)
	}

	jsonBytes, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		t.Fatalf("json.MarshalIndent failed: %v", err)
	}
	if len(compact)*2 >= len(jsonBytes) {
		t.Errorf("expected compact payload (%d bytes) to be less than half of JSON payload (%d bytes)", len(compact), len(jsonBytes))
	}
}

func TestEstimatedTokens_CalibratedToSerializedJSONPayload(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	var content strings.Builder
	content.WriteString("package calibration\n")
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&content, "// CalibTarget line %03d with <html & \"quotes\"> and realistic payload text\n", i)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "calib.go"), []byte(content.String()), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing fixture: %v", err)
	}

	engine := NewEngine(root)
	budget := 1500
	res, err := engine.Search(context.Background(), SearchOptions{
		Query:        "CalibTarget",
		MaxTokens:    budget,
		MaxMatches:   500,
		OutputFormat: "json",
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(res.Matches) == 0 {
		t.Fatalf("expected matches, got 0")
	}
	if res.EstimatedTokens > budget {
		t.Errorf("EstimatedTokens (%d) exceeded MaxTokens budget (%d)", res.EstimatedTokens, budget)
	}

	payload, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		t.Fatalf("json.MarshalIndent failed: %v", err)
	}
	minExpectedTokens := len(payload) / BytesPerToken
	if res.EstimatedTokens < minExpectedTokens {
		t.Errorf("EstimatedTokens (%d) undercounted serialized JSON payload (%d bytes -> %d tokens at chars/4)",
			res.EstimatedTokens, len(payload), minExpectedTokens)
	}
}

func TestEstimatedTokens_CalibratedToCompactPayload(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	var content strings.Builder
	content.WriteString("package compactcal\n")
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&content, "// CompactTarget line %03d with realistic code context for compact budget check\n", i)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "compact.go"), []byte(content.String()), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing fixture: %v", err)
	}

	engine := NewEngine(root)
	budget := 400
	res, err := engine.Search(context.Background(), SearchOptions{
		Query:        "CompactTarget",
		MaxTokens:    budget,
		MaxMatches:   500,
		OutputFormat: "compact",
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(res.Matches) == 0 {
		t.Fatalf("expected matches, got 0")
	}
	if !res.Truncated || res.TruncateReason != "max_tokens" {
		t.Errorf("expected truncation by max_tokens, got truncated=%v reason=%q", res.Truncated, res.TruncateReason)
	}
	if res.EstimatedTokens > budget {
		t.Errorf("EstimatedTokens (%d) exceeded MaxTokens budget (%d)", res.EstimatedTokens, budget)
	}

	compactPayload := FormatCompact(res)
	if !strings.Contains(compactPayload, "# ... truncated") || !strings.Contains(compactPayload, "max_tokens") {
		t.Errorf("expected compact truncated payload to include truncation footer with max_tokens, got:\n%s", compactPayload)
	}
	wantTokens := EstimateTokensFromBytes(len(compactPayload))
	if res.EstimatedTokens != wantTokens {
		t.Errorf("EstimatedTokens (%d) != EstimateTokensFromBytes(len(compact)) (%d, payload=%d bytes)",
			res.EstimatedTokens, wantTokens, len(compactPayload))
	}
	if res.EstimatedTokens < len(compactPayload)/BytesPerToken {
		t.Errorf("EstimatedTokens (%d) undercounted compact payload (%d bytes)", res.EstimatedTokens, len(compactPayload))
	}
}

func TestFormatCompact_TruncationFooter(t *testing.T) {
	t.Parallel()

	sampleMatch := Match{
		File:        "pkg/search/engine.go",
		Line:        12,
		LineContent: "func NewEngine() {}",
	}

	t.Run("omits_footer_when_not_truncated", func(t *testing.T) {
		t.Parallel()
		out := FormatCompact(&SearchResult{
			TotalMatches: 1,
			Matches:      []Match{sampleMatch},
			Truncated:    false,
		})
		if strings.Contains(out, "# ... truncated") {
			t.Errorf("expected no truncation footer when Truncated=false, got:\n%s", out)
		}
	})

	t.Run("emits_footer_with_total_and_reason", func(t *testing.T) {
		t.Parallel()
		out := FormatCompact(&SearchResult{
			TotalMatches:   10,
			Matches:        []Match{sampleMatch},
			Truncated:      true,
			TruncateReason: "max_tokens",
		})
		want := "# ... truncated (showing 1 of 10 matches; max_tokens)\n"
		if !strings.HasSuffix(out, want) {
			t.Errorf("expected compact output to end with %q, got:\n%s", want, out)
		}
	})

	t.Run("emits_footer_with_total_matches_and_files", func(t *testing.T) {
		t.Parallel()
		out := FormatCompact(&SearchResult{
			TotalMatches:   356,
			TotalFiles:     19,
			Matches:        []Match{sampleMatch},
			Truncated:      true,
			TruncateReason: "max_tokens",
		})
		want := "# ... truncated (showing 1 of 356 matches in 1 of 19 files; max_tokens)\n"
		if !strings.HasSuffix(out, want) {
			t.Errorf("expected compact output to end with %q, got:\n%s", want, out)
		}
		if got := FormatTruncationFooter(&SearchResult{
			TotalMatches:   356,
			TotalFiles:     19,
			Matches:        []Match{sampleMatch},
			Truncated:      true,
			TruncateReason: "max_tokens",
		}); got != want {
			t.Errorf("FormatTruncationFooter() = %q, want %q", got, want)
		}
	})

	t.Run("emits_footer_when_total_equals_shown", func(t *testing.T) {
		t.Parallel()
		out := FormatCompact(&SearchResult{
			TotalMatches:   1,
			Matches:        []Match{sampleMatch},
			Truncated:      true,
			TruncateReason: "max_matches",
		})
		want := "# ... truncated (showing 1 matches; max_matches)\n"
		if !strings.HasSuffix(out, want) {
			t.Errorf("expected compact output to end with %q, got:\n%s", want, out)
		}
	})
}
