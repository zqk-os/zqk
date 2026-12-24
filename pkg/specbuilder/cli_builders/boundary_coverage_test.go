package cli_builders

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCLIBuilder_DirNilPipelineAndExecutionFailure(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	wantDir, err := filepath.EvalSymlinks(workDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", workDir, err)
	}

	builder := NewCLIBuilder(CLISpec{
		Name:    "pwd_in_dir",
		Command: "pwd",
		Timeout: 5 * time.Second,
	}, BuildPipeline(ContextEnforcer())).WithDir(workDir)

	out, err := builder.Execute(context.Background())
	if err != nil {
		t.Fatalf("Execute(pwd) failed: %v", err)
	}
	gotDir, err := filepath.EvalSymlinks(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("EvalSymlinks(output %q): %v", string(out), err)
	}
	if gotDir != wantDir {
		t.Fatalf("working dir = %q, want %q", gotDir, wantDir)
	}

	// Zero-pipeline CLIBuilder falls back to BaseRunner safely.
	direct := &CLIBuilder{
		spec: CLISpec{Name: "fallback", Command: "echo"},
		args: []string{"direct-base"},
	}
	directOut, err := direct.Execute(context.Background())
	if err != nil {
		t.Fatalf("direct Execute failed: %v", err)
	}
	if strings.TrimSpace(string(directOut)) != "direct-base" {
		t.Fatalf("direct output = %q, want direct-base", string(directOut))
	}

	// Non-zero exit wraps error and surfaces stderr.
	failBuilder := NewCLIBuilder(CLISpec{
		Name:    "fail_stderr",
		Command: "sh",
		Timeout: 5 * time.Second,
	}, BuildPipeline(ContextEnforcer(), TelemetryInterceptor())).
		WithArgs("-c", "echo failure-marker >&2; exit 7")

	_, err = failBuilder.Execute(context.Background())
	if err == nil {
		t.Fatal("expected error from non-zero shell exit")
	}
	if !strings.Contains(err.Error(), "failure-marker") {
		t.Fatalf("expected stderr marker in error, got %v", err)
	}
}

func TestPipelineInterceptors_GuardsErrorsAndTimeout(t *testing.T) {
	t.Parallel()

	noopRunner := func(_ context.Context, _ *Execution) error { return nil }
	execSample := &Execution{Spec: CLISpec{Command: "echo"}, Args: []string{"hi"}}

	t.Run("nil context in BaseRunner", func(t *testing.T) {
		t.Parallel()
		execCtx := &Execution{Spec: CLISpec{Command: "echo"}, Args: []string{"nil-ctx"}}
		//nolint:staticcheck // intentionally exercising nil context guard
		if err := BaseRunner(nil, execCtx); err != nil {
			t.Fatalf("BaseRunner(nil, ...) failed: %v", err)
		}
		if strings.TrimSpace(execCtx.Stdout.String()) != "nil-ctx" {
			t.Fatalf("stdout = %q, want nil-ctx", execCtx.Stdout.String())
		}
	})

	t.Run("ContextEnforcer guards and timeout boundary", func(t *testing.T) {
		t.Parallel()
		enforcer := ContextEnforcer()
		if err := enforcer(noopRunner)(context.Background(), nil); err == nil {
			t.Fatal("expected error for nil execCtx")
		}
		if err := enforcer(nil)(context.Background(), execSample); err == nil {
			t.Fatal("expected error for nil next runner")
		}
		var sawDeadline bool
		checkRunner := func(ctx context.Context, _ *Execution) error {
			_, sawDeadline = ctx.Deadline()
			return nil
		}
		//nolint:staticcheck // intentionally exercising nil context guard
		if err := enforcer(checkRunner)(nil, &Execution{Spec: CLISpec{Command: "echo", Timeout: time.Second}}); err != nil {
			t.Fatalf("ContextEnforcer(nil ctx) failed: %v", err)
		}
		if !sawDeadline {
			t.Fatal("expected ContextEnforcer to attach deadline")
		}

		// Negative adversarial boundary: command exceeding timeout fails closed.
		slowExec := &Execution{
			Spec: CLISpec{Command: "sh", Timeout: 40 * time.Millisecond},
			Args: []string{"-c", "sleep 2"},
		}
		if err := BuildPipeline(ContextEnforcer())(context.Background(), slowExec); err == nil {
			t.Fatal("expected timeout error from slow command")
		}
	})

	t.Run("TelemetryInterceptor guards and failure modes", func(t *testing.T) {
		t.Parallel()
		telemetry := TelemetryInterceptor()
		if err := telemetry(noopRunner)(context.Background(), nil); err == nil {
			t.Fatal("expected error for nil execCtx")
		}
		if err := telemetry(nil)(context.Background(), execSample); err == nil {
			t.Fatal("expected error for nil next runner")
		}
		//nolint:staticcheck // intentionally exercising nil context guard
		if err := telemetry(noopRunner)(nil, execSample); err != nil {
			t.Fatalf("TelemetryInterceptor(nil ctx) failed: %v", err)
		}

		syntheticErr := errors.New("synthetic system error")
		errRunner := func(_ context.Context, _ *Execution) error { return syntheticErr }
		if err := telemetry(errRunner)(context.Background(), execSample); !errors.Is(err, syntheticErr) {
			t.Fatalf("got err = %v, want %v", err, syntheticErr)
		}
	})
}

func TestOsmosis_GuardsAggregatorAndChannelOverflow(t *testing.T) {
	noopRunner := func(_ context.Context, _ *Execution) error { return nil }
	execSample := &Execution{Spec: CLISpec{Command: "demo"}}

	osmosis := OsmosisInterceptor()
	if err := osmosis(noopRunner)(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil execCtx")
	}
	if err := osmosis(nil)(context.Background(), execSample); err == nil {
		t.Fatal("expected error for nil next runner")
	}

	// Verify local KnowledgeAggregator worker loop, flag extraction deduplication, and clean Stop.
	ctx, cancel := context.WithCancel(context.Background())
	localAgg := &KnowledgeAggregator{
		events: make(chan OsmosisEvent),
		ctx:    ctx,
		cancel: cancel,
	}
	localAgg.start()
	localAgg.events <- OsmosisEvent{
		Command: "demo",
		Output:  "Usage help:\n  -v\n  --format\n  --format\n  -v\n",
	}
	localAgg.events <- OsmosisEvent{
		Command: "quiet",
		Output:  "plain output without flags",
	}
	localAgg.Stop()

	flags := extractFlags("  -a\n  --alpha\n  --alpha\n  -b\n")
	if len(flags) != 3 || flags[0] != "-a" || flags[1] != "--alpha" || flags[2] != "-b" {
		t.Fatalf("unexpected extracted flags: %v", flags)
	}

	// Deterministic channel-full drop boundary: stop singleton so events are not drained,
	// fill buffer to capacity, then assert OsmosisInterceptor does not block and returns nil.
	agg := GetKnowledgeAggregator()
	agg.Stop()
	t.Cleanup(func() {
		for {
			select {
			case <-agg.events:
			default:
				return
			}
		}
	})

	for filled := false; !filled; {
		select {
		case agg.events <- OsmosisEvent{Command: "fill", Output: "x"}:
		default:
			filled = true
		}
	}

	overflowExec := &Execution{Spec: CLISpec{Command: "overflow-cmd"}}
	writeRunner := func(_ context.Context, e *Execution) error {
		_, writeErr := e.Stdout.WriteString("--flag help overflow")
		return writeErr
	}
	if err := osmosis(writeRunner)(context.Background(), overflowExec); err != nil {
		t.Fatalf("OsmosisInterceptor on full buffer failed: %v", err)
	}
}
