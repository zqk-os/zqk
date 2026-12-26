package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestContainsAnyCommand_DaemonMatches(t *testing.T) {
	t.Parallel()

	mcpPositive := []string{
		"mcp serve",
		"zqk mcp serve",
		"zqk mcp serve --stdio",
		"zqk-dev mcp serve",
		"/usr/local/bin/zqk mcp serve",
		"zqk --format json mcp serve",
		"zqk -f json --context ai-agent mcp serve",
		"zqk --timeout 0 mcp daemon --tcp 127.0.0.1:8443",
		"zqk --timeout=0 mcp proxy",
		"zqk --profile human --project demo mcp supervise --loop",
		"zqk-mcp-ide-adapter mcp ide-adapter --tcp 127.0.0.1:8443",
		"zqk --quiet --verbose mcp cursor-adapter --tcp 127.0.0.1:8443",
		"zqk.exe mcp serve",
	}
	for _, cmd := range mcpPositive {
		if !isMCPLongLivedCommand(cmd) {
			t.Errorf("isMCPLongLivedCommand(%q) = false, want true", cmd)
		}
		if !isDaemonCommand(cmd) {
			t.Errorf("isDaemonCommand(%q) = false, want true", cmd)
		}
	}

	daemonPositive := []string{
		"ui",
		"ui --port 8080",
		"zqk ui",
		"zqk ui --port 8080",
		"zqk-dev ui",
		"zqk-admin ui",
		"/usr/local/bin/zqk ui",
		"./bin/zqk ui",
		"zqk --format json ui",
		"zqk -f json ui",
		"zqk --context ai-agent ui",
		"zqk --timeout 0 ui",
		"zqk --timeout=0 ui",
		"zqk --profile human --project demo ui",
		"zqk --quiet --verbose ui",
		"zqk daemon run",
		"zqk scheduler start",
		"zqk kernel steward daemon",
		"zqk ambient daemon",
		"zqk agent seat-worker",
		"zqk system truth-sentinel",
		"zqk object daemon",
		"zqk feed watch",
		"zqk agent feed watch",
		"zqk feed serve --listen 127.0.0.1:8787",
		"zqk agent feed serve --timeout=24h",
		"zqk agent orchestrate",
		"zqk state stream",
	}
	for _, cmd := range daemonPositive {
		if !isDaemonCommand(cmd) {
			t.Errorf("isDaemonCommand(%q) = false, want true", cmd)
		}
	}
}

func TestContainsAnyCommand_RejectsSubstringAndPositionalDecoys(t *testing.T) {
	t.Parallel()

	decoys := []string{
		// Substring decoys containing "ui" (GH #3464)
		"zqk object requirements <arg> --to active",
		"zqk object requirements BLI-123 --to active",
		"object requirements <arg> --to active",
		"zqk --context ai-agent object requirements <arg> --to active",
		"zqk doc build",
		"zqk system guide",
		"zqk test suite",
		"zqk quick",
		"zqk object require",
		"zqk ui-theme",
		// Positional-argument decoys
		"zqk grep ui",
		"grep ui",
		"zqk explain ui",
		"explain ui",
		"zqk --format json grep ui",
		"zqk -f json explain mcp serve",
		"zqk explain mcp serve",
		"zqk explain object daemon",
		"zqk explain feed serve",
		"zqk explain agent orchestrate",
		"zqk system ui",
		"zqk object requirements ui --to active",
		// Multi-token suffix/substring decoys
		"zqk mcp server",
		"zqk mcp proxy-check",
		"zqk daemon runner",
		"zqk scheduler startup",
		"zqk kernel steward daemon-status",
		"zqk ambient daemon-status",
		"zqk agent seat-worker-status",
		"zqk system truth-sentinel-check",
		"zqk object daemon-status",
		"zqk feed server",
		"zqk feed watcher",
		"zqk agent orchestrator",
		"zqk state streaming",
		// Boundary / empty / separator cases
		"",
		"   ",
		"zqk",
		"zqk -- ui",
		"zqk -- mcp serve",
		"zqk --format",
		"zqk --format --verbose",
	}
	for _, cmd := range decoys {
		if isMCPLongLivedCommand(cmd) {
			t.Errorf("isMCPLongLivedCommand(%q) = true, want false", cmd)
		}
		if isDaemonCommand(cmd) {
			t.Errorf("isDaemonCommand(%q) = true, want false", cmd)
		}
	}
}

func TestCommandMatching_BuiltinConfigAndHelpersTokenBoundaries(t *testing.T) {
	t.Parallel()

	// Built-in rules: exact prefix matches pass; substring/positional decoys fail.
	builtinPositive := map[string]string{
		"zqk object ref add <arg> <arg>":     "object ref",
		"zqk agent feed serve --timeout=24h": "agent feed serve",
		"zqk feed serve --listen 127.0.0.1":  "feed serve",
		"zqk --format json object promote x": "object promote",
	}
	for cmd, wantPattern := range builtinPositive {
		rule, ok := findBuiltinCommandTimeoutRule(cmd)
		if !ok || rule.fragment != wantPattern {
			t.Errorf("findBuiltinCommandTimeoutRule(%q) = (%q, %v), want (%q, true)", cmd, rule.fragment, ok, wantPattern)
		}
	}
	builtinNegative := []string{
		"zqk object refactor",
		"zqk object refresh",
		"zqk object reference",
		"zqk grep object promote",
		"zqk explain agent execute",
		"zqk feed server",
		"zqk object created",
	}
	for _, cmd := range builtinNegative {
		if rule, ok := findBuiltinCommandTimeoutRule(cmd); ok {
			t.Errorf("findBuiltinCommandTimeoutRule(%q) matched %q, want no match", cmd, rule.fragment)
		}
	}

	// Config rule pattern matching preserves trailing-hyphen and "<arg>" placeholders.
	cfg := &commandTimeoutsConfig{
		Rules: []commandTimeoutRule{
			{Pattern: "object ref", Timeout: "5m"},
			{Pattern: "new ", Timeout: "5m"},
			{Pattern: "system generate-", Timeout: "10m"},
			{Pattern: "<arg> write-result", Timeout: "10m"},
			{Pattern: "inspect", Timeout: "4h"},
		},
	}
	rulePositive := map[string]string{
		"zqk object ref add <arg>": "object ref",
		"zqk new goal":             "new ",
		"zqk system generate-spec": "system generate-",
		"zqk <arg> write-result":   "<arg> write-result",
		"zqk inspect":              "inspect",
	}
	for cmd, want := range rulePositive {
		rule := findMatchingRule(cmd, cfg)
		if rule == nil || rule.Pattern != want {
			t.Errorf("findMatchingRule(%q) = %+v, want pattern %q", cmd, rule, want)
		}
	}
	ruleNegative := []string{
		"zqk object refactor",
		"zqk object refresh",
		"zqk object renew",
		"zqk grep new",
		"zqk grep system generate-spec",
		"zqk explain inspect",
		"zqk other write-result",
	}
	for _, cmd := range ruleNegative {
		if rule := findMatchingRule(cmd, cfg); rule != nil {
			t.Errorf("findMatchingRule(%q) matched %q, want nil", cmd, rule.Pattern)
		}
	}

	// Retention-tolerance and scheduler-stop helpers reject positional/substring decoys.
	if isAggressiveRetentionTolerance("zqk grep retention-tolerance", []string{"--batch-size", "9000", "--max-batches", "50"}) {
		t.Error("isAggressiveRetentionTolerance matched grep decoy")
	}
	if !isAggressiveRetentionTolerance("retention-tolerance", []string{"--batch-size", "5000", "--max-batches", "20"}) {
		t.Error("isAggressiveRetentionTolerance rejected bare retention-tolerance command")
	}
	if schedulerStopWaitExemptFromChildCap("zqk grep scheduler stop", []string{"scheduler", "stop", "--wait"}) {
		t.Error("schedulerStopWaitExemptFromChildCap matched grep decoy")
	}
	if schedulerStopWaitExemptFromChildCap("zqk scheduler stop-all", []string{"scheduler", "stop-all", "--wait"}) {
		t.Error("schedulerStopWaitExemptFromChildCap matched stop-all suffix decoy")
	}
	if got := adjustOuterTimeoutForSchedulerStopWait("zqk explain scheduler stop", []string{"scheduler", "stop", "--wait"}, 30*time.Second); got != 30*time.Second {
		t.Errorf("adjustOuterTimeoutForSchedulerStopWait adjusted explain decoy to %v, want 30s", got)
	}
	if got := adjustOuterTimeoutForSchedulerStopWait("zqk-stable scheduler stop --wait --max-wait 180s", []string{"scheduler", "stop", "--wait", "--max-wait", "180s"}, 30*time.Second); got <= 30*time.Second {
		t.Errorf("adjustOuterTimeoutForSchedulerStopWait failed to adjust valid command, got %v", got)
	}
}

func TestTimeoutHook_ObjectRequirementsRecordsDeltaAndUIDoesNot(t *testing.T) {
	t.Parallel()

	projectDir := t.TempDir()
	metricsDir := filepath.Join(projectDir, paths.ProjectDataDir, paths.MetricsDir)
	metricsPath := filepath.Join(metricsDir, paths.CommandMetricsFile)
	deltaPath := metricsPath + deltaLogSuffix

	store, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore: %v", err)
	}

	hook := NewTimeoutHook()
	hook.SetEnabled(true)
	hook.SetMaxTimeout(30 * time.Second)
	hook.SetMetricsStore(store)

	// 1. Real daemon `zqk ui` runs without deadline and skips delta recording when --timeout is unset.
	var uiHasDeadline bool
	if err := hook.WrapCommand(pkgctx.NewSystemContext(), "zqk", []string{"ui"}, func(execCtx context.Context) error {
		_, uiHasDeadline = execCtx.Deadline()
		return nil
	}); err != nil {
		t.Fatalf("WrapCommand(ui): %v", err)
	}
	hook.Wait()
	if uiHasDeadline {
		t.Fatal("expected zqk ui daemon to run without execCtx deadline")
	}
	if _, statErr := os.Stat(deltaPath); statErr == nil {
		t.Fatalf("expected no delta file after zqk ui daemon run, found %s", deltaPath)
	}

	// 2. `zqk object requirements BLI-1234 --to active` must NOT be treated as daemon:
	//    it receives timeout governance and persists a delta record in command_metrics.json.deltas.jsonl.
	var reqHasDeadline bool
	if err := hook.WrapCommand(pkgctx.NewSystemContext(), "zqk", []string{"object", "requirements", "BLI-1234", "--to", "active"}, func(execCtx context.Context) error {
		_, reqHasDeadline = execCtx.Deadline()
		return nil
	}); err != nil {
		t.Fatalf("WrapCommand(object requirements): %v", err)
	}
	hook.Wait()
	if !reqHasDeadline {
		t.Fatal("expected zqk object requirements to receive timeout governance deadline")
	}

	raw, err := fileutil.ReadFile(deltaPath)
	if err != nil {
		t.Fatalf("expected delta log %s to exist after object requirements: %v", deltaPath, err)
	}
	wantNorm := "zqk object requirements <arg> --to active"
	var foundDelta bool
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var delta commandMetricDelta
		if err := json.Unmarshal([]byte(line), &delta); err != nil {
			t.Fatalf("invalid delta JSONL line %q: %v", line, err)
		}
		if delta.NormalizedCmd == wantNorm {
			foundDelta = true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan delta log: %v", err)
	}
	if !foundDelta {
		t.Fatalf("delta log missing %q:\n%s", wantNorm, string(raw))
	}

	reloaded, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("reload NewFileMetricsStore: %v", err)
	}
	got, err := reloaded.GetCommandMetrics(wantNorm)
	if err != nil {
		t.Fatalf("GetCommandMetrics(%q): %v", wantNorm, err)
	}
	if got == nil || got.InvocationCount != 1 {
		t.Fatalf("GetCommandMetrics(%q) = %+v, want InvocationCount=1", wantNorm, got)
	}
}
