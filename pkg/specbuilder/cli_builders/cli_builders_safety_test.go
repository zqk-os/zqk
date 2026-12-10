package cli_builders

import (
	"context"
	"testing"
	"time"
)

func TestCLIBuilderAndPipeline_NilAndInputGuards(t *testing.T) {
	t.Parallel()

	var nilBuilder *CLIBuilder
	if nilBuilder.WithArg("a") != nil || nilBuilder.WithArgs("a") != nil || nilBuilder.WithEnv([]string{"A=1"}) != nil || nilBuilder.WithDir(".") != nil {
		t.Fatal("expected nil fluent methods on nil *CLIBuilder")
	}
	if _, err := nilBuilder.Execute(context.Background()); err == nil {
		t.Fatal("expected error on nil *CLIBuilder.Execute")
	}

	if err := BaseRunner(context.Background(), nil); err == nil {
		t.Fatal("expected error on nil execCtx in BaseRunner")
	}
	if err := BaseRunner(context.Background(), &Execution{Spec: CLISpec{Command: "   "}}); err == nil {
		t.Fatal("expected error on blank command in BaseRunner")
	}

	// Nil ctx + nil interceptor in BuildPipeline should execute safely.
	pipeline := BuildPipeline(nil, ContextEnforcer(), TelemetryInterceptor(), OsmosisInterceptor())
	b := NewCLIBuilder(CLISpec{Command: "echo", Timeout: 2 * time.Second}, pipeline).WithArg("ok")
	env := []string{"FOO=bar"}
	b.WithEnv(env)
	env[0] = "FOO=mutated"
	if b.env[0] != "FOO=bar" {
		t.Fatalf("expected WithEnv to clone caller slice, got %q", b.env[0])
	}

	//nolint:staticcheck // intentionally testing nil context guard
	out, err := b.Execute(nil)
	if err != nil {
		t.Fatalf("Execute with nil ctx failed: %v", err)
	}
	if string(out) != "ok\n" {
		t.Fatalf("expected 'ok\\n', got %q", string(out))
	}

	// Nil KnowledgeAggregator.Stop must not panic.
	var nilAgg *KnowledgeAggregator
	nilAgg.Stop()
	(&KnowledgeAggregator{}).Stop()
}
