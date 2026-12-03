package grep

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGrepBench_TableAndJSON(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	var content strings.Builder
	content.WriteString("package benchdemo\n")
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&content, "// SelfBenchSymbol line %03d with realistic codebase context for token reduction measurement\n", i)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "demo.go"), []byte(content.String()), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing fixture: %v", err)
	}

	t.Run("json", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--bench", "SelfBenchSymbol", root, "--max-tokens", "300", "-f", "json"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("zqk grep --bench -f json failed: %v", err)
		}
		var report search.BenchReport
		if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
			t.Fatalf("invalid json output: %v\n%s", err, buf.String())
		}
		if report.ZgrepFormat != "json" {
			t.Errorf("expected --bench -f json to measure json format, got %q", report.ZgrepFormat)
		}
		if report.MatchCap != search.DefaultMaxMatches {
			t.Errorf("expected default MatchCap=%d, got %d", search.DefaultMaxMatches, report.MatchCap)
		}
		if report.BaselineMatches != search.DefaultMaxMatches {
			t.Errorf("expected apples-to-apples BaselineMatches=%d, got %d", search.DefaultMaxMatches, report.BaselineMatches)
		}
		if report.UncappedBaselineMatches != 120 {
			t.Errorf("expected UncappedBaselineMatches=120, got %d", report.UncappedBaselineMatches)
		}
		if report.BaselineMatches < 100 || report.TokenReductionPct <= 0 {
			t.Fatalf("unexpected bench report: %+v", report)
		}
	})

	t.Run("compact_default_and_explicit", func(t *testing.T) {
		for _, args := range [][]string{
			{"--bench", "SelfBenchSymbol", root, "--max-tokens", "300"},
			{"--bench", "SelfBenchSymbol", root, "--max-tokens", "300", "-f", "compact"},
		} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("zqk grep %v failed: %v", args, err)
			}
			out := buf.String()
			for _, want := range []string{"Format: compact", "same -m 100 cap", "Uncapped Raw Baseline:"} {
				if !strings.Contains(out, want) {
					t.Errorf("expected output for %v to contain %q, got:\n%s", args, want, out)
				}
			}
		}
	})

	t.Run("json_honors_format_and_reports_cap_honestly", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--bench", "SelfBenchSymbol", root, "-m", "20", "--max-tokens", "10000", "-f", "json"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("zqk grep --bench -m 20 -f json failed: %v", err)
		}
		var report search.BenchReport
		if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
			t.Fatalf("invalid json output: %v\n%s", err, buf.String())
		}
		if report.ZgrepFormat != "json" {
			t.Errorf("expected zgrep_format=json, got %q", report.ZgrepFormat)
		}
		if report.MatchCap != 20 || report.BaselineMatches != 20 || report.ZgrepMatches != 20 {
			t.Errorf("expected apples-to-apples cap of 20 matches, got cap=%d base=%d zgrep=%d",
				report.MatchCap, report.BaselineMatches, report.ZgrepMatches)
		}
		if report.UncappedBaselineMatches != 120 {
			t.Errorf("expected uncapped_baseline_matches=120, got %d", report.UncappedBaselineMatches)
		}
		if report.TokenReductionPct >= 0 {
			t.Errorf("expected negative apples-to-apples reduction for un-truncated JSON vs raw lines at -m 20, got %.2f", report.TokenReductionPct)
		}
	})

	t.Run("table", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--bench", "SelfBenchSymbol", root, "--max-tokens", "300"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("zqk grep --bench table failed: %v", err)
		}
		out := buf.String()
		for _, want := range []string{"zgrep Self-Benchmark", "Wall-Clock Latency", "Token Reduction:", "init --lite --with-mcp --with-hooks"} {
			if !strings.Contains(out, want) {
				t.Errorf("expected table output to contain %q, got:\n%s", want, out)
			}
		}
	})

	for _, format := range []string{"markdown", "md"} {
		t.Run("format_"+format, func(t *testing.T) {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs([]string{"--bench", "SelfBenchSymbol", root, "--max-tokens", "300", "-f", format})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("zqk grep --bench -f %s failed: %v", format, err)
			}
			out := buf.String()
			for _, want := range []string{"## zgrep Self-Benchmark", "| Metric | Raw Baseline | zgrep (Budgeted) |", "**Token Reduction:**", "init --lite --with-mcp --with-hooks"} {
				if !strings.Contains(out, want) {
					t.Errorf("expected markdown output to contain %q, got:\n%s", want, out)
				}
			}
		})
	}
}

func TestGrepReindex_JSONStats(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(root, "app.ts"), []byte("export class ReindexTarget {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing fixture: %v", err)
	}

	cmd := NewGrepCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--reindex", "--path", root, "-f", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("zqk grep --reindex -f json failed: %v", err)
	}
	var stats search.IndexBuildStats
	if err := json.Unmarshal(buf.Bytes(), &stats); err != nil {
		t.Fatalf("invalid json stats: %v\n%s", err, buf.String())
	}
	if stats.IndexedFiles != 1 || stats.IndexBytes <= 0 {
		t.Fatalf("unexpected reindex stats: %+v", stats)
	}
}
