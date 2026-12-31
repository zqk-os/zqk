package cli

import (
	"context"
	"testing"
	"time"
)

func TestTimeoutHook_EvalHarnessExemptFrom10sIdleAndPerArmTimeout_GH3785(t *testing.T) {
	hook := NewTimeoutHook()
	normalized := hook.normalizeCommand("zqk", []string{"eval", "harness", "--skill", "SK-1"})

	if got := hook.getIdleShutdownDuration(normalized, 10*time.Second); got != evalHarnessDefaultIdleShutdown {
		t.Fatalf("getIdleShutdownDuration(%q) = %v, want %v (must not fall back to 10s)", normalized, got, evalHarnessDefaultIdleShutdown)
	}
	if !hook.isChildMaxTimeoutExempt(normalized, false) {
		t.Fatalf("expected %q to be exempt from 2m childMaxTimeout without --timeout", normalized)
	}
	res := hook.resolveTimeoutForCommand(normalized, []string{"eval", "harness"})
	if res.duration < evalHarnessDefaultTimeout {
		t.Fatalf("resolveTimeoutForCommand(%q) = %v, want >= %v", normalized, res.duration, evalHarnessDefaultTimeout)
	}

	// Passing --timeout on `eval harness` is a per-arm limit, not a whole-pass outer limit.
	hookLong := NewTimeoutHook()
	hookLong.SetMaxTimeout(0)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := hookLong.WrapCommandWithContext(ctx, "zqk", []string{"eval", "harness", "--timeout", "20ms"}, nil, func(execCtx context.Context) error {
		if deadline, ok := execCtx.Deadline(); ok && time.Until(deadline) <= 100*time.Millisecond {
			return context.DeadlineExceeded
		}
		return execCtx.Err()
	})
	if err != nil {
		t.Fatalf("WrapCommandWithContext cancelled outer eval harness at per-arm --timeout 20ms: %v", err)
	}
}
