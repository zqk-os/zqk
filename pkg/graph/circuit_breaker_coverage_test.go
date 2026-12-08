package graph

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type stubGraphSession struct {
	writeFn func(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error
	readFn  func(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error
}

func (s *stubGraphSession) ExecuteWrite(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error {
	if s.writeFn != nil {
		return s.writeFn(ctx, work)
	}
	_, err := work(nil)
	return err
}

func (s *stubGraphSession) ExecuteRead(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error {
	if s.readFn != nil {
		return s.readFn(ctx, work)
	}
	return nil
}

func TestGraphImpl_HasCommittedMutationNilResult(t *testing.T) {
	t.Parallel()

	g := &GraphImpl{
		Session: &stubGraphSession{
			readFn: func(_ context.Context, _ func(tx TransactionContext) (interface{}, error)) error {
				return nil // leaves result == nil
			},
		},
	}
	exists, err := g.HasCommittedMutation(context.Background(), "ik-nil")
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if exists {
		t.Fatal("expected exists=false when result map is nil")
	}
}

func TestGraphImpl_CommitWithResilienceRetryAndCircuitOpen(t *testing.T) {
	t.Parallel()

	// 1. Transient failure on first attempt followed by success on second attempt.
	attempts := 0
	gRetry := &GraphImpl{
		Session: &stubGraphSession{
			writeFn: func(_ context.Context, work func(tx TransactionContext) (interface{}, error)) error {
				attempts++
				if attempts == 1 {
					return errors.New("transient db lock")
				}
				_, err := work(nil)
				return err
			},
		},
	}
	if err := gRetry.CommitWithResilience(context.Background(), "ik-retry", nil, "task-1"); err != nil {
		t.Fatalf("expected retry to succeed on attempt 2, got %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts)
	}

	// 2. Persistent failures either trip circuit breaker or exhaust retries.
	gFail := &GraphImpl{
		Session: &stubGraphSession{
			writeFn: func(_ context.Context, _ func(tx TransactionContext) (interface{}, error)) error {
				return errors.New("persistent db outage")
			},
		},
	}
	err := gFail.CommitWithResilience(context.Background(), "ik-fail", nil, "task-2")
	if err == nil {
		t.Fatal("expected error when all commit attempts fail")
	}
	if !strings.Contains(err.Error(), "commit rejected by circuit") && !strings.Contains(err.Error(), "commit exhausted") {
		t.Fatalf("unexpected error message: %v", err)
	}
}
