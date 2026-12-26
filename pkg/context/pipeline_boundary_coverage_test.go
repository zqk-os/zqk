package context

import (
	stdctx "context"
	"errors"
	"strings"
	"testing"
)

func TestPipeline_SyncOnlyUnnamedAndCancelledBoundaries(t *testing.T) {
	t.Cleanup(ClearAllListeners)

	// 1. No listeners registered transitions directly to completed.
	ClearAllListeners()
	noListenerCtx := NewValidationContext(t.TempDir())
	res := runContextPipeline(stdctx.Background(), noListenerCtx)
	if res.State != StateCompleted || res.FinalError != nil {
		t.Fatalf("expected completed with no listeners, got state=%s err=%v", res.State, res.FinalError)
	}

	// 2. Sync-only (zero async listeners) + unnamed sync listener skipped cleanly.
	ClearAllListeners()
	RegisterListener(StatePending, func(stdctx.Context, any) (any, error) {
		return "ignored-unnamed", nil
	}, ListenerConfig{Name: "", Priority: 0})
	RegisterListener(StatePending, func(stdctx.Context, any) (any, error) {
		return "named-sync", nil
	}, ListenerConfig{Name: "named-sync", Priority: 1})

	syncOnlyCtx := NewValidationContext(t.TempDir())
	res = runContextPipeline(stdctx.Background(), syncOnlyCtx)
	if res.State != StateCompleted || res.FinalResult != "named-sync" {
		t.Fatalf("expected sync-only completion with named-sync result, got %+v", res)
	}
	if _, hasEmpty := res.Results[""]; hasEmpty {
		t.Fatal("unnamed sync listener result must not be recorded")
	}

	// 3. Cancelled context inside runSyncListeners transitions to StateCancelled.
	canceled, cancel := stdctx.WithCancel(stdctx.Background())
	cancel()
	canceledObj := NewValidationContext(t.TempDir())
	res = runContextPipeline(canceled, canceledObj)
	if res.State != StateCancelled || !errors.Is(res.FinalError, stdctx.Canceled) {
		t.Fatalf("expected StateCancelled with context.Canceled, got state=%s err=%v", res.State, res.FinalError)
	}
}

func TestPipeline_AsyncOptionalRequiredAndUnnamedBoundaries(t *testing.T) {
	t.Cleanup(ClearAllListeners)

	// 1. Unnamed async listener skipped + optional async failure recorded without failing pipeline.
	ClearAllListeners()
	RegisterListener(StatePending, func(stdctx.Context, any) (any, error) {
		return "ignored", nil
	}, ListenerConfig{Name: "", Async: true})
	RegisterListener(StatePending, func(stdctx.Context, any) (any, error) {
		return nil, errors.New("optional async boom")
	}, ListenerConfig{Name: "opt-async", Async: true, Required: false})
	RegisterListener(StatePending, func(stdctx.Context, any) (any, error) {
		return "ok-async", nil
	}, ListenerConfig{Name: "ok-async", Async: true, Required: false})

	optObj := NewValidationContext(t.TempDir())
	res := runContextPipeline(stdctx.Background(), optObj)
	if res.State != StateCompleted || res.FinalError != nil {
		t.Fatalf("expected completed on optional async failure, got state=%s err=%v", res.State, res.FinalError)
	}
	if res.Errors["opt-async"] == nil || res.Results["ok-async"] != "ok-async" {
		t.Fatalf("expected opt-async error and ok-async result, got errors=%v results=%v", res.Errors, res.Results)
	}

	// 2. Required async failure transitions to StateFailed and sets FinalError.
	ClearAllListeners()
	RegisterListener(StatePending, func(stdctx.Context, any) (any, error) {
		return nil, errors.New("required async boom")
	}, ListenerConfig{Name: "req-async", Async: true, Required: true})

	reqObj := NewValidationContext(t.TempDir())
	res = runContextPipeline(stdctx.Background(), reqObj)
	if res.State != StateFailed || res.FinalError == nil || !strings.Contains(res.FinalError.Error(), "required async listener req-async failed") {
		t.Fatalf("expected required async failure, got state=%s err=%v", res.State, res.FinalError)
	}
}

func TestPipeline_ExecuteListenerCancelledContext(t *testing.T) {
	canceled, cancel := stdctx.WithCancel(stdctx.Background())
	cancel()

	reg := registeredListener{
		listener: func(stdctx.Context, any) (any, error) {
			return "should-not-run", nil
		},
		config: ListenerConfig{Name: "cancelled-check"},
	}

	got, err := executeListener(canceled, reg, nil)
	if got != nil || !errors.Is(err, stdctx.Canceled) {
		t.Fatalf("expected (nil, context.Canceled), got (%v, %v)", got, err)
	}
}
