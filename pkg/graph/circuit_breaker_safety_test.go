package graph_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph"
)

type stubRecord struct {
	data map[string]interface{}
}

func (r stubRecord) AsMap() map[string]interface{} { return r.data }

type stubResult struct {
	rec graph.Record
	err error
}

func (r stubResult) Single() (graph.Record, error) { return r.rec, r.err }

type stubTx struct {
	res graph.Result
	err error
}

func (t stubTx) Run(_ context.Context, _ string, _ map[string]interface{}) (graph.Result, error) {
	return t.res, t.err
}

type stubSession struct {
	readTx    graph.TransactionContext
	readErr   error
	writeFunc func(ctx context.Context, attempt int) error
	writes    int
}

func (s *stubSession) ExecuteRead(ctx context.Context, work func(tx graph.TransactionContext) (interface{}, error)) error {
	if s.readErr != nil {
		return s.readErr
	}
	_, err := work(s.readTx)
	return err
}

func (s *stubSession) ExecuteWrite(ctx context.Context, work func(tx graph.TransactionContext) (interface{}, error)) error {
	s.writes++
	if s.writeFunc != nil {
		return s.writeFunc(ctx, s.writes)
	}
	_, err := work(nil)
	return err
}

func TestGraphImpl_NilSessionGuards(t *testing.T) {
	t.Parallel()

	var nilGraph *graph.GraphImpl
	if _, err := nilGraph.HasCommittedMutation(context.Background(), "ik-1"); err == nil {
		t.Fatal("expected error for nil GraphImpl.HasCommittedMutation")
	}
	if err := nilGraph.CommitWithResilience(context.Background(), "ik-1", nil, "task-1"); err == nil {
		t.Fatal("expected error for nil GraphImpl.CommitWithResilience")
	}

	empty := &graph.GraphImpl{}
	if _, err := empty.HasCommittedMutation(context.Background(), "ik-1"); err == nil {
		t.Fatal("expected error for nil Session in HasCommittedMutation")
	}
	if err := empty.CommitWithResilience(context.Background(), "ik-1", nil, "task-1"); err == nil {
		t.Fatal("expected error for nil Session in CommitWithResilience")
	}
}

func TestGraphImpl_HasCommittedMutation_TypeAssertionSafety(t *testing.T) {
	t.Parallel()

	// Valid bool true
	g := &graph.GraphImpl{
		Session: &stubSession{
			readTx: stubTx{res: stubResult{rec: stubRecord{data: map[string]interface{}{"exists": true}}}},
		},
	}
	exists, err := g.HasCommittedMutation(context.Background(), "ik-1")
	if err != nil || !exists {
		t.Fatalf("expected (true, nil), got (%v, %v)", exists, err)
	}

	// Non-bool value must return error instead of panicking.
	gBad := &graph.GraphImpl{
		Session: &stubSession{
			readTx: stubTx{res: stubResult{rec: stubRecord{data: map[string]interface{}{"exists": "not-a-bool"}}}},
		},
	}
	if _, err := gBad.HasCommittedMutation(context.Background(), "ik-1"); err == nil {
		t.Fatal("expected error for non-bool exists value")
	}

	// Missing key must return error instead of panicking.
	gMissing := &graph.GraphImpl{
		Session: &stubSession{
			readTx: stubTx{res: stubResult{rec: stubRecord{data: map[string]interface{}{}}}},
		},
	}
	if _, err := gMissing.HasCommittedMutation(context.Background(), "ik-1"); err == nil {
		t.Fatal("expected error for missing exists key")
	}
}

func TestGraphImpl_CommitWithResilience_RetryAndContextCancel(t *testing.T) {
	t.Parallel()

	// Succeeds on 2nd attempt after transient error.
	sess := &stubSession{
		writeFunc: func(_ context.Context, attempt int) error {
			if attempt == 1 {
				return errors.New("transient db error")
			}
			return nil
		},
	}
	g := &graph.GraphImpl{Session: sess}
	if err := g.CommitWithResilience(context.Background(), "ik-1", nil, "task-1"); err != nil {
		t.Fatalf("expected retry success, got: %v", err)
	}
	if sess.writes != 2 {
		t.Fatalf("expected 2 attempts, got %d", sess.writes)
	}

	// Context cancelled during retry backoff aborts immediately without sleeping full backoff.
	ctx, cancel := context.WithCancel(context.Background())
	cancelSess := &stubSession{
		writeFunc: func(_ context.Context, _ int) error {
			cancel()
			return errors.New("always fails")
		},
	}
	gCancel := &graph.GraphImpl{Session: cancelSess}
	start := time.Now()
	err := gCancel.CommitWithResilience(ctx, "ik-2", nil, "task-2")
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("expected immediate cancellation during backoff, took %v", elapsed)
	}
}
