package router

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	routerpkg "github.com/zqk-os/zqk/pkg/router"
)

func TestNewRouterCmd_Structure(t *testing.T) {
	t.Parallel()

	cmd := NewRouterCmd()
	if cmd.Use != "router" {
		t.Errorf("expected use 'router', got %q", cmd.Use)
	}

	evalCmd, _, err := cmd.Find([]string{"eval"})
	if err != nil || evalCmd == nil {
		t.Fatalf("expected 'eval' subcommand to be present")
	}

	statsCmd, _, err := cmd.Find([]string{"stats"})
	if err != nil || statsCmd == nil {
		t.Fatalf("expected 'stats' subcommand to be present")
	}
}

func TestRouterCmd_Eval_JSON(t *testing.T) {
	t.Parallel()

	cmd := NewRouterCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"eval", "grep -rn 'func' pkg/", "--token-budget", "1200", "-f", "json"})

	err := cmd.ExecuteContext(context.Background())
	if err != nil {
		t.Fatalf("expected eval to succeed, got %v", err)
	}

	var decision routerpkg.RouteDecision
	if err := json.Unmarshal(buf.Bytes(), &decision); err != nil {
		t.Fatalf("failed to parse json output: %v, raw: %s", err, buf.String())
	}

	if !decision.Intercepted {
		t.Errorf("expected Intercepted=true, got %v", decision.Intercepted)
	}
	if decision.TargetTool != "zqk grep" {
		t.Errorf("expected TargetTool='zqk grep', got %q", decision.TargetTool)
	}
}

func TestRouterCmd_Eval_Text(t *testing.T) {
	t.Parallel()

	cmd := NewRouterCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"eval", "cat README.md", "-f", "text"})

	err := cmd.ExecuteContext(context.Background())
	if err != nil {
		t.Fatalf("expected eval to succeed, got %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "Action:") || !strings.Contains(out, "Target:") {
		t.Errorf("expected text output with Action and Target, got %q", out)
	}
}

func TestRouterCmd_Stats(t *testing.T) {
	t.Parallel()

	// JSON format
	cmd := NewRouterCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"stats", "-f", "json"})

	err := cmd.ExecuteContext(context.Background())
	if err != nil {
		t.Fatalf("expected stats to succeed, got %v", err)
	}

	var stats routerpkg.RouterStats
	if err := json.Unmarshal(buf.Bytes(), &stats); err != nil {
		t.Fatalf("failed to parse stats json: %v", err)
	}

	// Text format
	buf.Reset()
	cmd.SetArgs([]string{"stats", "-f", "text"})
	err = cmd.ExecuteContext(context.Background())
	if err != nil {
		t.Fatalf("expected stats text to succeed, got %v", err)
	}
	if !strings.Contains(buf.String(), "Model Requests:") {
		t.Errorf("expected text output containing 'Model Requests:', got %q", buf.String())
	}
}

func TestRenderStatsTable_PinsLayout(t *testing.T) {
	t.Parallel()
	stats := routerpkg.RouterStats{
		ModelRequestsTotal:   4,
		ToolCallsTotal:       9,
		ToolCallsIntercepted: 3,
		ToolCallsPassthrough: 6,
		RouteRequestsTotal:   2,
		FallenThroughCommands: []routerpkg.FallenThroughCommandStat{
			{CommandWord: "git", Count: 5, SuggestedCommand: "zqk grep"},
			{CommandWord: "find", Count: 12, SuggestedCommand: "zqk grep --path"},
		},
		SequenceSuggestions: []routerpkg.SequenceSuggestion{
			{ObservedSequence: []string{"git status", "git diff"}, Occurrences: 3, SuggestedCommand: "zqk system status", Pattern: "status-diff"},
		},
	}
	want := "Model Requests:  4\n" +
		"Tool Calls:      9\n" +
		"Intercepted:     3\n" +
		"Passthrough:     6\n" +
		"Fallback Events: 0\n" +
		"Route Requests:  2\n" +
		"\nFallen-Through Commands:\n" +
		"COMMAND  COUNT  SUGGESTED ZQK COMMAND\n" +
		"git      5      zqk grep\n" +
		"find     12     zqk grep --path\n" +
		"\nDetected Command Sequences:\n" +
		"SEQUENCE                COUNT  SUGGESTED ZQK COMMAND  PATTERN\n" +
		"git status -> git diff  3      zqk system status      status-diff\n"
	var out bytes.Buffer
	renderStatsTable(&out, stats)
	if out.String() != want {
		t.Errorf("renderStatsTable:\n got: %q\nwant: %q", out.String(), want)
	}
	var summary bytes.Buffer
	renderStatsTable(&summary, routerpkg.RouterStats{ToolCallsTotal: 1})
	if strings.Contains(summary.String(), "COMMAND") {
		t.Errorf("empty command stats must omit tables, got %q", summary.String())
	}
}
