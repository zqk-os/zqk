package graph

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type ctxTestRecord struct {
	data map[string]interface{}
}

func (r ctxTestRecord) AsMap() map[string]interface{} { return r.data }

type ctxTestResult struct {
	data map[string]interface{}
}

func (r ctxTestResult) Single() (Record, error) { return ctxTestRecord{data: r.data}, nil }

type ctxTestTx struct {
	data map[string]interface{}
}

func (tx ctxTestTx) Run(ctx context.Context, cypher string, params map[string]interface{}) (Result, error) {
	return ctxTestResult{data: tx.data}, nil
}

type ctxTestReadSession struct {
	data map[string]interface{}
}

func (s *ctxTestReadSession) ExecuteRead(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error {
	_, err := work(ctxTestTx{data: s.data})
	return err
}

func (s *ctxTestReadSession) ExecuteWrite(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error {
	return nil
}

type cancelDuringBackoffSession struct {
	cancel context.CancelFunc
	calls  int
}

func (s *cancelDuringBackoffSession) ExecuteRead(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error {
	return nil
}

func (s *cancelDuringBackoffSession) ExecuteWrite(ctx context.Context, work func(tx TransactionContext) (interface{}, error)) error {
	s.calls++
	if s.cancel != nil {
		time.AfterFunc(15*time.Millisecond, s.cancel)
	}
	return errors.New("deadlock detected")
}

func TestHasCommittedMutation_NonBoolOrMissingExistsDoesNotPanic(t *testing.T) {
	g := &GraphImpl{
		Session: &ctxTestReadSession{data: map[string]interface{}{"exists": "not-a-bool"}},
	}
	exists, err := g.HasCommittedMutation(context.Background(), "ik-non-bool")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exists {
		t.Fatal("expected exists=false for non-bool exists value")
	}

	gMissing := &GraphImpl{
		Session: &ctxTestReadSession{data: map[string]interface{}{}},
	}
	exists, err = gMissing.HasCommittedMutation(context.Background(), "ik-missing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exists {
		t.Fatal("expected exists=false when exists key is missing")
	}
}

func TestCommitWithResilience_RespectsPreCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	sess := &cancelDuringBackoffSession{}
	g := &GraphImpl{Session: sess}

	err := g.CommitWithResilience(ctx, "ik-precanceled", nil, "task-1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if sess.calls != 0 {
		t.Fatalf("expected 0 write attempts on pre-canceled context, got %d", sess.calls)
	}
}

func TestCommitWithResilience_CancelsDuringRetryBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sess := &cancelDuringBackoffSession{cancel: cancel}
	g := &GraphImpl{Session: sess}

	start := time.Now()
	err := g.CommitWithResilience(ctx, "ik-backoff-cancel", nil, "task-2")
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !strings.Contains(err.Error(), "retry backoff") {
		t.Fatalf("expected retry backoff error message, got %v", err)
	}
	if elapsed >= 90*time.Millisecond {
		t.Fatalf("expected prompt cancellation during backoff (<90ms), took %v", elapsed)
	}
	if sess.calls != 1 {
		t.Fatalf("expected 1 write attempt before backoff cancel, got %d", sess.calls)
	}
}
