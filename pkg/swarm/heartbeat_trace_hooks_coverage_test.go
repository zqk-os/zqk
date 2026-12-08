package swarm

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestSwarm_ParseStringSliceAndHooksOnSuccess(t *testing.T) {
	t.Parallel()

	if got := parseStringSlice(nil); got != nil {
		t.Fatalf("expected nil for nil input, got %v", got)
	}
	if got := parseStringSlice("   "); got != nil {
		t.Fatalf("expected nil for blank string, got %v", got)
	}
	if got := parseStringSlice("  GOAL-1 "); len(got) != 1 || got[0] != "GOAL-1" {
		t.Fatalf("expected [GOAL-1], got %v", got)
	}
	if got := parseStringSlice([]string{"A", "B"}); len(got) != 2 || got[1] != "B" {
		t.Fatalf("expected [A B], got %v", got)
	}
	if got := parseStringSlice([]any{" X ", "", 42, "Y"}); len(got) != 2 || got[0] != "X" || got[1] != "Y" {
		t.Fatalf("expected [X Y], got %v", got)
	}
	if got := parseStringSlice(12345); got != nil {
		t.Fatalf("expected nil for unsupported type, got %v", got)
	}

	// Cover no-op OnSuccess hooks and Engine.LastRunUsage.
	call := llm.ToolCall{ID: "c1", Name: "zqk_query"}
	NewToolDenialGuard().OnSuccess(context.Background(), call, "ok")
	NewHallucinationCircuitBreaker().OnSuccess(context.Background(), call, "ok")

	var eng Engine
	usage := eng.LastRunUsage()
	if usage.TotalTokens != 0 {
		t.Fatalf("expected zero usage on fresh engine, got %+v", usage)
	}
}

func TestSwarm_RunHeartbeatLoopOnceAndCancel(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	var pulses atomic.Int32

	// One-shot mode executes one pulse and returns nil.
	err := RunHeartbeatLoop(context.Background(), HeartbeatOptions{
		ProjectRoot: root,
		Once:        true,
	}, func(rep *HeartbeatReport) {
		if rep != nil {
			pulses.Add(1)
		}
	})
	if err != nil {
		t.Fatalf("RunHeartbeatLoop Once failed: %v", err)
	}
	if pulses.Load() != 1 {
		t.Fatalf("expected 1 pulse in Once mode, got %d", pulses.Load())
	}

	// Continuous mode with short cadence runs at least one tick and exits on context cancel.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var loopPulses atomic.Int32
	err = RunHeartbeatLoop(ctx, HeartbeatOptions{
		ProjectRoot: root,
		Cadence:     10 * time.Millisecond,
	}, func(rep *HeartbeatReport) {
		if loopPulses.Add(1) >= 2 {
			cancel()
		}
	})
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if loopPulses.Load() < 2 {
		t.Fatalf("expected >=2 pulses before cancel, got %d", loopPulses.Load())
	}
}

func TestSwarm_LLMTraceEnvDirAndFormatBranches(t *testing.T) {
	traceDir := filepath.Join(t.TempDir(), "traces")
	t.Setenv(zqkenv.LLMTrace().Key, "1")
	t.Setenv(zqkenv.LLMTraceDir().Key, traceDir)

	if !llmTraceEnabled() {
		t.Fatal("expected llmTraceEnabled=true when ZQK_LLM_TRACE=1")
	}
	if got := llmTraceDir(); got != traceDir {
		t.Fatalf("expected traceDir %q, got %q", traceDir, got)
	}

	rec := llmTraceRecord{
		EngineID:          "eng/with spaces:1",
		Step:              2,
		ToolChoice:        "auto",
		ToolNames:         []string{"zqk_query"},
		DroppedToolNames:  []string{"zqk_drop"},
		Prompt:            []llm.Message{{Role: "user", Name: "op", ToolCallID: "tc1", Content: "hi", ToolCalls: []llm.ToolCall{{ID: "t1", Name: "zqk_query"}}}},
		RawContent:        "",
		NativeToolCalls:   []llm.ToolCall{{ID: "t2", Name: "zqk_query"}},
		RecoveredMarkdown: true,
		ExecutedToolCalls: []llm.ToolCall{{ID: "t3", Name: "zqk_query"}},
	}
	writeLLMTrace(rec)

	expectedFile := filepath.Join(traceDir, "llm-trace-eng_with_spaces_1.log")
	data, err := fileutil.ReadFile(expectedFile)
	if err != nil {
		t.Fatalf("expected trace log at %s: %v", expectedFile, err)
	}
	text := string(data)
	for _, want := range []string{"pin_filter_dropped: zqk_drop", "(empty content)", "[native tool_calls]", "[recovered tool_calls]"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected trace output to contain %q, got:\n%s", want, text)
		}
	}

	if got := sanitizeTraceID("   "); got != "unknown" {
		t.Fatalf("expected 'unknown' for blank trace ID, got %q", got)
	}

	// Unwritable trace dir (blocked by regular file) degrades gracefully without panic.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv(zqkenv.LLMTraceDir().Key, blocker)
	writeLLMTrace(rec)
}
