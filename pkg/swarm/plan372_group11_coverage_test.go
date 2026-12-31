package swarm_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/zqk-os/zqk/pkg/swarm"
)

type failingEnqueueQueue struct {
	err error
}

func (q *failingEnqueueQueue) Enqueue(_ context.Context, _ swarm.Task) error {
	return q.err
}

func (q *failingEnqueueQueue) Dequeue(_ context.Context) (swarm.Task, error) {
	return swarm.Task{}, nil
}

func (q *failingEnqueueQueue) Size() int { return 0 }

func drainClosed(t *testing.T, ch <-chan swarm.TaskResult) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("timeout waiting for finalResults channel to close")
		}
	}
}

func TestFeedbackProcessor_EnqueueErrorForwardsResult(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	processor := swarm.NewFeedbackProcessor(&failingEnqueueQueue{err: errors.New("queue unavailable")})
	results := make(chan swarm.TaskResult)
	finalResults := processor.Process(ctx, results)

	results <- swarm.TaskResult{
		Task:  swarm.Task{ID: "enq-fail", UserPrompt: "run", MaxRetries: 2},
		Error: errors.New("transient"),
	}

	select {
	case res := <-finalResults:
		if res.Task.ID != "enq-fail" || res.Task.CurrentRetries != 1 {
			t.Fatalf("unexpected task state: %+v", res.Task)
		}
		if res.Error == nil || res.Error.Error() != "transient" {
			t.Fatalf("expected transient error, got %v", res.Error)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for forwarded result")
	}

	close(results)
	drainClosed(t, finalResults)
}

func TestFeedbackProcessor_CancellationAndDeadlinePaths(t *testing.T) {
	defer goleak.VerifyNone(t)

	cases := []struct {
		name     string
		queue    swarm.TaskQueue
		deadline bool
		send     *swarm.TaskResult
	}{
		{
			name:  "canceled waiting on results",
			queue: swarm.NewInMemoryTaskQueue(),
		},
		{
			name:     "deadline exceeded waiting on results",
			queue:    swarm.NewInMemoryTaskQueue(),
			deadline: true,
		},
		{
			name:  "canceled sending context canceled error",
			queue: swarm.NewInMemoryTaskQueue(),
			send:  &swarm.TaskResult{Task: swarm.Task{ID: "c1", MaxRetries: 1}, Error: context.Canceled},
		},
		{
			name:  "canceled sending enqueue failure",
			queue: &failingEnqueueQueue{err: errors.New("queue unavailable")},
			send:  &swarm.TaskResult{Task: swarm.Task{ID: "c2", MaxRetries: 1}, Error: errors.New("boom")},
		},
		{
			name:  "canceled sending success result",
			queue: swarm.NewInMemoryTaskQueue(),
			send:  &swarm.TaskResult{Task: swarm.Task{ID: "c3"}, Result: "ok"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			if tc.deadline {
				ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			}
			defer cancel()

			results := make(chan swarm.TaskResult)
			finalResults := swarm.NewFeedbackProcessor(tc.queue).Process(ctx, results)
			if tc.send != nil {
				results <- *tc.send
			}
			cancel()
			drainClosed(t, finalResults)
		})
	}
}
