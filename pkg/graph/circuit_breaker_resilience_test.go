package graph

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type resilienceStubSession struct {
	writeFn func(ctx context.Context, attempt int) error
	readFn  func(ctx context.Context) error
	writes  int
}

func (s *resilienceStubSession) ExecuteWrite(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error {
	s.writes++
	if s.writeFn != nil {
		return s.writeFn(ctx, s.writes)
	}
	_, err := work(nil)
	return err
}

func (s *resilienceStubSession) ExecuteRead(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error {
	if s.readFn != nil {
		return s.readFn(ctx)
	}
	return nil
}

func TestHasCommittedMutation_NilAndNonBoolResultSafe(t *testing.T) {
	// ExecuteRead returns nil without setting result -> returns false, nil.
	g := &GraphImpl{Session: &resilienceStubSession{}}
	exists, err := g.HasCommittedMutation(context.Background(), "ik-nil")
	if err != nil || exists {
		t.Fatalf("expected (false, nil), got (%v, %v)", exists, err)
	}
}

func TestCommitWithResilience_RetryCancelAndCircuitOpen(t *testing.T) {
	t.Run("transient error retries then succeeds", func(t *testing.T) {
		sess := &resilienceStubSession{
			writeFn: func(_ context.Context, attempt int) error {
				if attempt == 1 {
					return errors.New("transient db hiccup")
				}
				return nil
			},
		}
		g := &GraphImpl{Session: sess}
		if err := g.CommitWithResilience(context.Background(), "ik-retry", nil, "task-1"); err != nil {
			t.Fatalf("expected retry success, got %v", err)
		}
		if sess.writes != 2 {
			t.Fatalf("expected 2 write attempts, got %d", sess.writes)
		}
	})

	t.Run("pre-canceled context fails immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		sess := &resilienceStubSession{}
		g := &GraphImpl{Session: sess}
		err := g.CommitWithResilience(ctx, "ik-pre-cancel", nil, "task-2")
		if err == nil || !strings.Contains(err.Error(), "commit canceled") {
			t.Fatalf("expected canceled error, got %v", err)
		}
		if sess.writes != 0 {
			t.Fatalf("expected 0 writes on pre-canceled ctx, got %d", sess.writes)
		}
	})

	t.Run("context canceled during backoff stops promptly", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		sess := &resilienceStubSession{
			writeFn: func(_ context.Context, _ int) error {
				return errors.New("persistent db failure")
			},
		}
		g := &GraphImpl{Session: sess}
		err := g.CommitWithResilience(ctx, "ik-backoff-cancel", nil, "task-3")
		if err == nil || !strings.Contains(err.Error(), "commit canceled during backoff") {
			t.Fatalf("expected backoff cancel error, got %v", err)
		}
	})

	t.Run("persistent failures trip circuit or exhaust retries", func(t *testing.T) {
		sess := &resilienceStubSession{
			writeFn: func(_ context.Context, _ int) error {
				return errors.New("db down")
			},
		}
		g := &GraphImpl{Session: sess}
		err := g.CommitWithResilience(context.Background(), "ik-exhaust", nil, "task-4")
		if err == nil || (!strings.Contains(err.Error(), "circuit") && !strings.Contains(err.Error(), "exhausted")) {
			t.Fatalf("expected circuit or exhausted error, got %v", err)
		}
	})
}
