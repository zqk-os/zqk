package convergence

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRemediationOrchestrator_DefaultEvaluatorAccessorsAndReceipts(t *testing.T) {
	t.Parallel()

	ro := NewRemediationOrchestrator(nil)
	if ro == nil {
		t.Fatal("expected non-nil orchestrator when evaluator is nil")
	}
	eval := ro.Evaluator()
	if eval == nil {
		t.Fatal("expected default PolicyEvaluator to be initialized")
	}

	rule := &PolicyRule{
		ID:            "RULE-BACKOFF-CLAMP",
		Name:          "High Backoff Clamp Rule",
		TargetFilter:  "timeout",
		Impact:        ImpactCritical,
		Action:        ActionRetry,
		Weight:        95,
		MaxRetries:    5,
		BackoffBaseMs: 60000,
		Enabled:       true,
	}
	if err := eval.RegisterRule(rule); err != nil {
		t.Fatalf("RegisterRule failed: %v", err)
	}

	if got := ro.GetAttemptCount("sess-clamp", "job-clamp"); got != 0 {
		t.Fatalf("expected 0 initial attempts, got %d", got)
	}
	if got := ro.Receipts(); len(got) != 0 {
		t.Fatalf("expected 0 initial receipts, got %d", len(got))
	}

	var nilCtx context.Context
	payload := &TelemetryPayload{
		SessionID: "sess-clamp",
		JobID:     "job-clamp",
		StepName:  "compile",
		ExitCode:  1,
		ErrorMsg:  "operation timeout exceeded",
	}

	// Attempt 1 with nil context falls back to context.Background(): 60000 * 2^0 = 60s.
	r1, err := ro.DispatchRemediation(nilCtx, payload)
	if err != nil {
		t.Fatalf("attempt 1 with nil context failed: %v", err)
	}
	if r1.Attempt != 1 || r1.BackoffDelay != 60*time.Second || !r1.Executed {
		t.Fatalf("unexpected attempt 1 receipt: %+v", r1)
	}

	// Attempt 2: 60000 * 2^1 = 120s (at exact clamp limit).
	r2, err := ro.DispatchRemediation(context.Background(), payload)
	if err != nil {
		t.Fatalf("attempt 2 failed: %v", err)
	}
	if r2.Attempt != 2 || r2.BackoffDelay != 120*time.Second {
		t.Fatalf("expected attempt 2 backoff 120s, got %+v", r2)
	}

	// Attempt 3: 60000 * 2^2 = 240s -> clamped to 120s.
	r3, err := ro.DispatchRemediation(context.Background(), payload)
	if err != nil {
		t.Fatalf("attempt 3 failed: %v", err)
	}
	if r3.Attempt != 3 || r3.BackoffDelay != 120*time.Second {
		t.Fatalf("expected attempt 3 backoff clamped to 120s, got %+v", r3)
	}

	if got := ro.GetAttemptCount("sess-clamp", "job-clamp"); got != 3 {
		t.Fatalf("expected attempt count 3, got %d", got)
	}

	receipts := ro.Receipts()
	if len(receipts) != 3 {
		t.Fatalf("expected 3 receipts, got %d", len(receipts))
	}
	// Mutating the returned slice copy must not affect internal orchestrator state.
	receipts[0] = nil
	freshReceipts := ro.Receipts()
	if len(freshReceipts) != 3 || freshReceipts[0] == nil || freshReceipts[0].Attempt != 1 {
		t.Fatalf("Receipts() did not return a defensive copy: %+v", freshReceipts)
	}
}

func TestRemediationOrchestrator_CanceledContextBoundary(t *testing.T) {
	t.Parallel()

	ro := NewRemediationOrchestrator(nil)
	if err := ro.Evaluator().RegisterRule(&PolicyRule{
		ID:            "RULE-CTX-CHECK",
		Name:          "Context Check Rule",
		TargetFilter:  "*",
		Impact:        ImpactMedium,
		Action:        ActionRetry,
		Weight:        50,
		MaxRetries:    2,
		BackoffBaseMs: 100,
		Enabled:       true,
	}); err != nil {
		t.Fatalf("RegisterRule failed: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	payload := &TelemetryPayload{
		SessionID: "sess-cancel",
		JobID:     "job-cancel",
		StepName:  "test",
		ExitCode:  1,
		ErrorMsg:  "interrupted",
	}
	receipt, err := ro.DispatchRemediation(canceledCtx, payload)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got receipt=%+v err=%v", receipt, err)
	}
	if receipt != nil {
		t.Fatalf("expected nil receipt on canceled context, got %+v", receipt)
	}
	if got := ro.GetAttemptCount("sess-cancel", "job-cancel"); got != 0 {
		t.Fatalf("canceled dispatch must not increment attempt count, got %d", got)
	}

	deadlineCtx, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()
	if _, err := ro.DispatchRemediation(deadlineCtx, payload); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}
