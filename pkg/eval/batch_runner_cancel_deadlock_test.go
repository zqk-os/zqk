package eval

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestBatchRunner_UnbufferedStreamDoesNotDeadlockOnCancel(t *testing.T) {
	cfg := BatchConfig{
		Scenarios: []Scenario{
			{ID: "sc-1", Name: "one", Model: "test", InputTokens: 10},
			{ID: "sc-2", Name: "two", Model: "test", InputTokens: 10},
			{ID: "sc-3", Name: "three", Model: "test", InputTokens: 10},
		},
		Concurrency: 2,
		MaxTokens:   1000,
	}
	runner, err := NewBatchRunner(cfg, func(ctx context.Context, sc Scenario) (int64, int64, error) {
		return 10, 5, nil
	})
	if err != nil {
		t.Fatalf("NewBatchRunner: %v", err)
	}

	// Unbuffered stream with NO consumer reading from it: previously this
	// deadlocked forever on stream <- StreamEvent{...} even after ctx cancel.
	unbuffered := make(chan StreamEvent)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("eval_batch_cancel_test", "run batch runner with unbuffered stream in cancel test").StartSimple(func() {
		_, runErr := runner.Run(ctx, unbuffered)
		done <- runErr
	})

	select {
	case runErr := <-done:
		if !errors.Is(runErr, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("BatchRunner.Run deadlocked on unbuffered stream after context cancellation")
	}
}
