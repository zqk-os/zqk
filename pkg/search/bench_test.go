package search

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEngine_RunSelfBench(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Create enough matching lines that raw baseline exceeds a tight token budget.
	var content strings.Builder
	content.WriteString("package demo\n")
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&content, "// BenchmarkTarget line %03d with padding payload text to simulate verbose repository search output\n", i)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "bench_target.go"), []byte(content.String()), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing fixture: %v", err)
	}

	engine := NewEngine(root)
	report, err := engine.RunSelfBench(context.Background(), SearchOptions{
		Query:     "BenchmarkTarget",
		MaxTokens: 300,
	})
	if err != nil {
		t.Fatalf("RunSelfBench failed: %v", err)
	}
	if report.BaselineMatches < 100 {
		t.Fatalf("expected >=100 baseline matches, got %d", report.BaselineMatches)
	}
	if report.BaselineEstimatedTokens <= report.ZgrepEstimatedTokens {
		t.Fatalf("expected budgeted zgrep tokens (%d) < baseline tokens (%d)", report.ZgrepEstimatedTokens, report.BaselineEstimatedTokens)
	}
	if report.ZgrepFormat != "compact" {
		t.Errorf("expected default bench format 'compact', got %q", report.ZgrepFormat)
	}
	if report.TokenReductionPct <= 0 {
		t.Errorf("expected positive TokenReductionPct, got %.2f", report.TokenReductionPct)
	}

	table := FormatBenchTable(report, "zqk init --lite --with-mcp")
	for _, want := range []string{"zgrep Self-Benchmark", "Wall-Clock Latency", "Est. Tokens (approx chars/4)", "Token Reduction:", "Next step: zqk init --lite --with-mcp"} {
		if !strings.Contains(table, want) {
			t.Errorf("expected bench table to contain %q, got:\n%s", want, table)
		}
	}

	md := FormatBenchMarkdown(report, "zqk init --lite --with-mcp")
	for _, want := range []string{"## zgrep Self-Benchmark", "| Metric | Raw Baseline | zgrep (Budgeted) |", "Est. Tokens (approx chars/4)", "**Token Reduction:**", "`zqk init --lite --with-mcp`"} {
		if !strings.Contains(md, want) {
			t.Errorf("expected bench markdown to contain %q, got:\n%s", want, md)
		}
	}
}

func TestEngine_RunSelfBench_ReportsNegativeReductionWhenOverheadExceedsBaseline(t *testing.T) {
	t.Parallel()

	t.Run("json_overhead_on_tiny_match", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()

		if err := fileutil.WriteFile(filepath.Join(root, "tiny.go"), []byte("package tiny\n// UniqueNeedleOnce\n"), paths.FilePerm644); err != nil {
			t.Fatalf("failed writing fixture: %v", err)
		}

		engine := NewEngine(root)
		report, err := engine.RunSelfBench(context.Background(), SearchOptions{
			Query:        "UniqueNeedleOnce",
			MaxTokens:    2000,
			OutputFormat: "json",
		})
		if err != nil {
			t.Fatalf("RunSelfBench failed: %v", err)
		}
		if report.BaselineEstimatedTokens <= 0 || report.ZgrepEstimatedTokens <= report.BaselineEstimatedTokens {
			t.Fatalf("expected tiny query JSON overhead (%d) > raw baseline (%d)", report.ZgrepEstimatedTokens, report.BaselineEstimatedTokens)
		}
		if report.TokenReductionPct >= 0 {
			t.Errorf("expected negative TokenReductionPct instead of clamping to 0.0, got %.2f", report.TokenReductionPct)
		}
		if report.EstimatedCostSavedPer100TurnsUS != 0 {
			t.Errorf("expected zero cost saved when reduction is negative, got %.2f", report.EstimatedCostSavedPer100TurnsUS)
		}
	})

	t.Run("compact_header_overhead_on_single_tiny_match", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()

		// "a.go:2:// x\n" = 12 bytes (3 tokens) vs compact "a.go\n  2:// x\n" = 14 bytes (4 tokens).
		if err := fileutil.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n// x\n"), paths.FilePerm644); err != nil {
			t.Fatalf("failed writing fixture: %v", err)
		}

		engine := NewEngine(root)
		report, err := engine.RunSelfBench(context.Background(), SearchOptions{
			Query:     "// x",
			MaxTokens: 2000,
		})
		if err != nil {
			t.Fatalf("RunSelfBench failed: %v", err)
		}
		if report.BaselineEstimatedTokens <= 0 || report.ZgrepEstimatedTokens <= report.BaselineEstimatedTokens {
			t.Fatalf("expected single-match compact overhead (%d) > raw baseline (%d)", report.ZgrepEstimatedTokens, report.BaselineEstimatedTokens)
		}
		if report.TokenReductionPct >= 0 {
			t.Errorf("expected negative TokenReductionPct instead of clamping to 0.0, got %.2f", report.TokenReductionPct)
		}
		if report.EstimatedCostSavedPer100TurnsUS != 0 {
			t.Errorf("expected zero cost saved when reduction is negative, got %.2f", report.EstimatedCostSavedPer100TurnsUS)
		}
	})
}
