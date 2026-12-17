package grep

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

func TestGrepROI_EmptyProject(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	cmd := NewGrepCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--roi", "--path", root})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected --roi on empty project to succeed, got: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"zgrep Pilot ROI Scorecard",
		"Total Search Invocations:      0",
		"zgrep Compliance Ratio:        0.0%",
		"Estimated Tokens Saved:        0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected output to contain %q, got:\n%s", want, out)
		}
	}
}

func TestGrepROI_ScorecardFormats(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	events := []interceptor.ComplianceEvent{
		{
			Kind:                 interceptor.ComplianceKindZgrep,
			Compliant:            true,
			CommandLine:          "zqk grep --ast --kind struct Engine",
			EstimatedTokensSaved: 6000,
		},
		{
			Kind:                 interceptor.ComplianceKindZgrep,
			Compliant:            true,
			CommandLine:          "zgrep 'SearchResult' pkg/search",
			EstimatedTokensSaved: 6000,
		},
		{
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Compliant:            false,
			CommandLine:          "grep -rn TODO .",
			RewrittenCommand:     "zqk grep --regex \"TODO\" --max-tokens 2000 -f json",
			EstimatedTokensSaved: 6000,
		},
		{
			Kind:                 interceptor.ComplianceKindRawFindNudge,
			Compliant:            false,
			CommandLine:          "find . -name '*.ts'",
			EstimatedTokensSaved: 0,
		},
	}
	for _, ev := range events {
		if err := interceptor.RecordComplianceEvent(root, ev); err != nil {
			t.Fatalf("RecordComplianceEvent failed: %v", err)
		}
	}

	t.Run("json", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "-f", "json", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("json --roi failed: %v", err)
		}
		var got interceptor.ComplianceSummary
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatalf("invalid json output: %v\n%s", err, buf.String())
		}
		if got.TotalSearchInvocations != 4 || got.ZgrepCompliantCount != 2 || got.RawSearchNonCompliantCount != 2 {
			t.Fatalf("unexpected counts: %+v", got)
		}
		if got.ComplianceRatioPct != 50.0 {
			t.Errorf("expected 50.0%% compliance ratio, got %.2f", got.ComplianceRatioPct)
		}
		if got.EstimatedTokensSaved != 18000 {
			t.Errorf("expected 18000 tokens saved, got %d", got.EstimatedTokensSaved)
		}
	})

	t.Run("yaml", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "-f", "yaml", "--path", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("yaml --roi failed: %v", err)
		}
		var got interceptor.ComplianceSummary
		if err := yaml.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatalf("invalid yaml output: %v\n%s", err, buf.String())
		}
		if got.TotalSearchInvocations != 4 || got.EstimatedTokensSaved != 18000 {
			t.Fatalf("unexpected yaml summary: %+v", got)
		}
	})

	t.Run("text", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("text --roi failed: %v", err)
		}
		out := buf.String()
		for _, want := range []string{
			"Total Search Invocations:      4",
			"zgrep Compliant Invocations:   2",
			"Raw Shell Search Intercepted:  2",
			"zgrep Compliance Ratio:        50.0%",
			"Estimated Tokens Saved:        18000",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("expected text output to contain %q, got:\n%s", want, out)
			}
		}
	})

	t.Run("markdown", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "-f", "markdown", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("markdown --roi failed: %v", err)
		}
		out := buf.String()
		for _, want := range []string{
			"## zgrep Pilot ROI Scorecard",
			"| Total Search Invocations | 4 |",
			"| **zgrep Compliance Ratio** | **50.0%** |",
			"| **Estimated Context Tokens Saved** | **18000** |",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("expected markdown output to contain %q, got:\n%s", want, out)
			}
		}
	})

	t.Run("min_compliance_pass", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "--min-compliance", "50", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("expected --min-compliance 50 to pass at 50.0%%, got: %v", err)
		}
	})

	t.Run("min_compliance_fail_closed", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "--min-compliance", "80", root})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "below required --min-compliance threshold 80.0%") {
			t.Fatalf("expected fail-closed threshold error, got: %v", err)
		}
	})

	t.Run("min_compliance_invalid_range", func(t *testing.T) {
		for _, bad := range []string{"-5", "105"} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs([]string{"--roi", "--min-compliance", bad, root})
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), "must be between 0 and 100") {
				t.Fatalf("expected range validation error for %s, got: %v", bad, err)
			}
		}
	})
}

func TestGrepROI_MultiRepoRollup(t *testing.T) {
	t.Parallel()
	repoA := t.TempDir()
	repoB := t.TempDir()

	if err := interceptor.RecordComplianceEvent(repoA, interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindZgrep,
		Compliant:            true,
		CommandLine:          "zqk grep --ast --kind struct",
		EstimatedTokensSaved: 6000,
	}); err != nil {
		t.Fatalf("record repoA failed: %v", err)
	}
	if err := interceptor.RecordComplianceEvent(repoB, interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindZgrep,
		Compliant:            true,
		CommandLine:          "zgrep Engine pkg/search",
		EstimatedTokensSaved: 6000,
	}); err != nil {
		t.Fatalf("record repoB compliant failed: %v", err)
	}
	if err := interceptor.RecordComplianceEvent(repoB, interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
		Compliant:            false,
		CommandLine:          "grep -rn foo .",
		EstimatedTokensSaved: 6000,
	}); err != nil {
		t.Fatalf("record repoB non-compliant failed: %v", err)
	}

	cmd := NewGrepCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--roi", "--repos", repoA + "," + repoB, "-f", "json", "--min-compliance", "60"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("multi-repo --roi failed: %v", err)
	}
	var got interceptor.ComplianceSummary
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, buf.String())
	}
	if got.TotalSearchInvocations != 3 || got.ZgrepCompliantCount != 2 || got.RawSearchNonCompliantCount != 1 {
		t.Fatalf("unexpected multi-repo rollup counts: %+v", got)
	}
	if got.EstimatedTokensSaved != 18000 {
		t.Errorf("expected 18000 tokens saved across 2 repos, got %d", got.EstimatedTokensSaved)
	}
}

func TestGrepROI_SinceWindowFiltering(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	now := time.Now().UTC()

	// Week-1 old non-compliant event (14 days ago) should be excluded by --since 7d.
	if err := interceptor.RecordComplianceEvent(root, interceptor.ComplianceEvent{
		Timestamp:            now.Add(-14 * 24 * time.Hour).Format(time.RFC3339),
		Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
		Compliant:            false,
		CommandLine:          "grep -rn legacy .",
		EstimatedTokensSaved: 6000,
	}); err != nil {
		t.Fatalf("record old event failed: %v", err)
	}
	// Recent compliant event (2 hours ago) should be included by --since 7d.
	if err := interceptor.RecordComplianceEvent(root, interceptor.ComplianceEvent{
		Timestamp:            now.Add(-2 * time.Hour).Format(time.RFC3339),
		Kind:                 interceptor.ComplianceKindZgrep,
		Compliant:            true,
		CommandLine:          "zqk grep --ast --kind struct",
		EstimatedTokensSaved: 6000,
	}); err != nil {
		t.Fatalf("record recent event failed: %v", err)
	}

	// Rolling 7-day window sees 100% compliance and passes --min-compliance 90.
	cmd := NewGrepCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--roi", "--since", "7d", "--min-compliance", "90", "-f", "json", root})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected --since 7d --min-compliance 90 to pass, got: %v", err)
	}
	var got interceptor.ComplianceSummary
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, buf.String())
	}
	if got.TotalSearchInvocations != 1 || got.ZgrepCompliantCount != 1 || got.ComplianceRatioPct != 100.0 {
		t.Fatalf("expected only recent event inside 7d window, got: %+v", got)
	}

	// Invalid --since fails closed.
	badCmd := NewGrepCmd()
	badCmd.SetOut(&bytes.Buffer{})
	badCmd.SetErr(&bytes.Buffer{})
	badCmd.SetArgs([]string{"--roi", "--since", "not-a-duration", root})
	if err := badCmd.Execute(); err == nil || !strings.Contains(err.Error(), "invalid --since") {
		t.Fatalf("expected invalid --since error, got: %v", err)
	}
}

func TestGrepROI_EmptyProjectZeroEventsUnchanged(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "text", args: []string{"--roi", "--path", root}},
		{name: "markdown", args: []string{"--roi", "-f", "markdown", "--path", root}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(tc.args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("%s --roi on empty project failed: %v", tc.name, err)
			}
			if strings.Contains(buf.String(), "Top Intercepted Legacy Tools") {
				t.Errorf("expected zero-event %s output to omit Top Intercepted Legacy Tools, got:\n%s", tc.name, buf.String())
			}
		})
	}
}

func TestGrepROI_ToolBreakdownAllFormatsAndSince(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	now := time.Now().UTC()

	events := []interceptor.ComplianceEvent{
		// Old event outside --since 7d window (should only appear without --since).
		{
			Timestamp:            now.Add(-14 * 24 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "ag",
			Compliant:            false,
			CommandLine:          "ag legacy_symbol .",
			EstimatedTokensSaved: 6000,
		},
		// Recent events inside --since 7d window: grep x3, rg x2, find x1, zgrep x2.
		{
			Timestamp:            now.Add(-6 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			CommandLine:          "zgrep Engine pkg/search",
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            now.Add(-5 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zqk grep",
			Compliant:            true,
			CommandLine:          "zqk grep --ast --kind struct",
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            now.Add(-4 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "grep",
			Compliant:            false,
			CommandLine:          "grep -rn TODO .",
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            now.Add(-3 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "grep",
			Compliant:            false,
			CommandLine:          "grep -rn FIXME .",
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            now.Add(-2 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "grep",
			Compliant:            false,
			CommandLine:          "grep -rn HACK .",
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            now.Add(-90 * time.Minute).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "rg",
			Compliant:            false,
			CommandLine:          "rg ComplianceSummary .",
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            now.Add(-60 * time.Minute).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "rg",
			Compliant:            false,
			CommandLine:          "rg TopIntercepted .",
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            now.Add(-30 * time.Minute).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawFindNudge,
			Tool:                 "find",
			Compliant:            false,
			CommandLine:          "find . -name '*.go'",
			EstimatedTokensSaved: 0,
		},
	}
	for _, ev := range events {
		if err := interceptor.RecordComplianceEvent(root, ev); err != nil {
			t.Fatalf("RecordComplianceEvent failed: %v", err)
		}
	}

	t.Run("text_since_7d", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "--since", "7d", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("text --roi --since 7d failed: %v", err)
		}
		out := buf.String()
		wantLine := "Top Intercepted Legacy Tools:  grep (3), rg (2), find (1)"
		if !strings.Contains(out, wantLine) {
			t.Errorf("expected text output to contain %q, got:\n%s", wantLine, out)
		}
		if strings.Contains(out, "ag (1)") {
			t.Errorf("expected old tool outside --since 7d to be excluded, got:\n%s", out)
		}
	})

	t.Run("markdown_since_7d", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "--since", "7d", "-f", "markdown", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("markdown --roi --since 7d failed: %v", err)
		}
		out := buf.String()
		for _, want := range []string{
			"### Top Intercepted Legacy Tools",
			"| Tool | Intercepted Count |",
			"| `grep` | 3 |",
			"| `rg` | 2 |",
			"| `find` | 1 |",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("expected markdown output to contain %q, got:\n%s", want, out)
			}
		}
		if strings.Contains(out, "| `ag` |") {
			t.Errorf("expected old tool outside --since 7d to be excluded from markdown, got:\n%s", out)
		}
	})

	t.Run("json_since_7d", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "--since", "7d", "-f", "json", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("json --roi --since 7d failed: %v", err)
		}
		var got interceptor.ComplianceSummary
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatalf("invalid json output: %v\n%s", err, buf.String())
		}
		if len(got.TopIntercepted) != 3 ||
			got.TopIntercepted[0] != (interceptor.InterceptedToolStat{Tool: "grep", Count: 3}) ||
			got.TopIntercepted[1] != (interceptor.InterceptedToolStat{Tool: "rg", Count: 2}) ||
			got.TopIntercepted[2] != (interceptor.InterceptedToolStat{Tool: "find", Count: 1}) {
			t.Fatalf("unexpected TopIntercepted in json: %+v", got.TopIntercepted)
		}
		if got.InterceptedByTool["grep"] != 3 || got.InterceptedByTool["rg"] != 2 || got.InterceptedByTool["find"] != 1 {
			t.Fatalf("unexpected InterceptedByTool in json: %+v", got.InterceptedByTool)
		}
		if _, exists := got.InterceptedByTool["ag"]; exists {
			t.Fatalf("expected old tool 'ag' excluded by --since 7d in json, got: %+v", got.InterceptedByTool)
		}
		if got.CompliantByTool["zgrep"] != 1 || got.CompliantByTool["zqk grep"] != 1 {
			t.Fatalf("unexpected CompliantByTool in json: %+v", got.CompliantByTool)
		}
	})

	t.Run("yaml_since_7d", func(t *testing.T) {
		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"--roi", "--since", "7d", "-f", "yaml", root})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("yaml --roi --since 7d failed: %v", err)
		}
		var got interceptor.ComplianceSummary
		if err := yaml.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatalf("invalid yaml output: %v\n%s", err, buf.String())
		}
		if len(got.TopIntercepted) != 3 ||
			got.TopIntercepted[0] != (interceptor.InterceptedToolStat{Tool: "grep", Count: 3}) ||
			got.TopIntercepted[1] != (interceptor.InterceptedToolStat{Tool: "rg", Count: 2}) ||
			got.TopIntercepted[2] != (interceptor.InterceptedToolStat{Tool: "find", Count: 1}) {
			t.Fatalf("unexpected TopIntercepted in yaml: %+v", got.TopIntercepted)
		}
		if got.InterceptedByTool["grep"] != 3 || got.InterceptedByTool["rg"] != 2 || got.InterceptedByTool["find"] != 1 {
			t.Fatalf("unexpected InterceptedByTool in yaml: %+v", got.InterceptedByTool)
		}
	})

	t.Run("compliant_only_omits_top_intercepted", func(t *testing.T) {
		compliantRoot := t.TempDir()
		if err := interceptor.RecordComplianceEvent(compliantRoot, interceptor.ComplianceEvent{
			Timestamp:            now.Add(-1 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			CommandLine:          "zgrep Engine pkg/search",
			EstimatedTokensSaved: 6000,
		}); err != nil {
			t.Fatalf("RecordComplianceEvent failed: %v", err)
		}
		for _, format := range []string{"", "markdown"} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			args := []string{"--roi", compliantRoot}
			if format != "" {
				args = []string{"--roi", "-f", format, compliantRoot}
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("compliant-only format=%q failed: %v", format, err)
			}
			if strings.Contains(buf.String(), "Top Intercepted Legacy Tools") {
				t.Errorf("expected compliant-only format=%q to omit Top Intercepted Legacy Tools, got:\n%s", format, buf.String())
			}
		}
	})
}

func TestGrepCompliance_InitializedRecordsAndNegativeBoundaries(t *testing.T) {
	t.Parallel()

	sampleCode := "package demo\n\ntype Engine struct{}\nfunc (e *Engine) Start() {}\nfunc Boot() { var e Engine; e.Start() }\n"

	t.Run("uninitialized_brownfield_creates_zero_zqk_artifacts", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(root, "app.go"), []byte(sampleCode), paths.FilePerm644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}

		for _, args := range [][]string{
			{"Engine", root},
			{"--ast", "--kind", "struct", root},
			{"--callers", "Start", root},
			{"--bench", "Engine", root},
		} {
			cmd := NewGrepCmd()
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("zqk grep %v failed: %v", args, err)
			}
		}
		if fileutil.Exists(filepath.Join(root, paths.ProjectDataDir)) {
			t.Fatalf("CRIT-ef89a67f violation: zqk grep created %s in uninitialized brownfield repo", paths.ProjectDataDir)
		}
	})

	t.Run("lite_repo_without_process_writes_no_telemetry", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir, paths.StateDir), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir .zqk/state: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(root, "app.go"), []byte(sampleCode), paths.FilePerm644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}

		cmd := NewGrepCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"Engine", root, "-f", "compact"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("zqk grep failed: %v", err)
		}
		if fileutil.Exists(interceptor.ComplianceLogPath(root)) {
			t.Fatalf("expected no compliance log in repo without %s", paths.ProcessDir)
		}
		if fileutil.Exists(interceptor.AmbientMetricsRollupPath(root)) {
			t.Fatalf("expected no metrics-rollup.json in repo without %s", paths.ProcessDir)
		}
	})

	t.Run("initialized_repo_records_events_and_emits_metrics_rollup", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(root, paths.ProcessDir), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", paths.ProcessDir, err)
		}
		if err := fileutil.WriteFile(filepath.Join(root, "app.go"), []byte(sampleCode), paths.FilePerm644); err != nil {
			t.Fatalf("write fixture: %v", err)
		}

		// Run literal, AST, and caller searches; stdout must stay clean JSON/compact without telemetry bloat.
		cmd1 := NewGrepCmd()
		var out1 bytes.Buffer
		cmd1.SetOut(&out1)
		cmd1.SetErr(&out1)
		cmd1.SetArgs([]string{"Engine", root, "-f", "json"})
		if err := cmd1.Execute(); err != nil {
			t.Fatalf("literal zqk grep failed: %v", err)
		}
		var parsedJSON map[string]any
		if err := json.Unmarshal(out1.Bytes(), &parsedJSON); err != nil {
			t.Fatalf("stdout was bloated/corrupted by telemetry: %v\n%s", err, out1.String())
		}

		cmd2 := NewGrepCmd()
		var out2 bytes.Buffer
		cmd2.SetOut(&out2)
		cmd2.SetErr(&out2)
		cmd2.SetArgs([]string{"--ast", "--kind", "struct", root, "-f", "compact"})
		if err := cmd2.Execute(); err != nil {
			t.Fatalf("ast zqk grep failed: %v", err)
		}

		cmd3 := NewGrepCmd()
		var out3 bytes.Buffer
		cmd3.SetOut(&out3)
		cmd3.SetErr(&out3)
		cmd3.SetArgs([]string{"--callers", "Start", root, "-f", "compact"})
		if err := cmd3.Execute(); err != nil {
			t.Fatalf("callers zqk grep failed: %v", err)
		}

		// Verify compliance log, ambient metrics-rollup.json, and `zqk grep --roi -f json`.
		rollupBytes, err := fileutil.ReadFile(interceptor.AmbientMetricsRollupPath(root))
		if err != nil {
			t.Fatalf("expected metrics-rollup.json to be emitted: %v", err)
		}
		var rollup map[string]any
		if err := json.Unmarshal(rollupBytes, &rollup); err != nil {
			t.Fatalf("invalid metrics-rollup.json: %v\n%s", err, string(rollupBytes))
		}
		if rollup["search_invocations"] != float64(3) || rollup["zgrep_compliant_count"] != float64(3) {
			t.Fatalf("unexpected rollup search counts: %+v", rollup)
		}
		savedFloat, _ := rollup["estimated_tokens_saved"].(float64)
		if savedFloat <= 0 {
			t.Fatalf("expected positive estimated_tokens_saved in rollup, got %+v", rollup)
		}

		roiCmd := NewGrepCmd()
		var roiBuf bytes.Buffer
		roiCmd.SetOut(&roiBuf)
		roiCmd.SetErr(&roiBuf)
		roiCmd.SetArgs([]string{"--roi", "-f", "json", root})
		if err := roiCmd.Execute(); err != nil {
			t.Fatalf("--roi failed: %v", err)
		}
		var summary interceptor.ComplianceSummary
		if err := json.Unmarshal(roiBuf.Bytes(), &summary); err != nil {
			t.Fatalf("invalid --roi json: %v\n%s", err, roiBuf.String())
		}
		if summary.TotalSearchInvocations != 3 || summary.ZgrepCompliantCount != 3 || summary.ComplianceRatioPct != 100.0 || summary.EstimatedTokensSaved <= 0 {
			t.Fatalf("unexpected ROI compliance summary: %+v", summary)
		}
	})
}

func TestAuditGrepCallersAndROI_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"grep.go", "callers.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", file, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
