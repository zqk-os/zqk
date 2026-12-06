package runtime

import (
	"context"
	"testing"
	"time"
)

func TestRuntimeHelpers_NilFnAndNilBaseServiceGuards(t *testing.T) {
	mgr := NewGoroutineManager(context.Background(), nil)
	defer func() { _ = mgr.Shutdown() }()

	if _, _, err := StartPeriodicTask(mgr, "nil_fn", 10*time.Millisecond, nil); err == nil {
		t.Fatal("expected error for nil periodic task fn")
	}
	if _, _, err := StartPeriodicTask(mgr, "bad_interval", 0, func(ctx context.Context) error { return nil }); err == nil {
		t.Fatal("expected error for non-positive periodic task interval")
	}

	id, ctx, errCh := ExecuteAsync(nil, "nil_async", nil)
	if id != "" || ctx != nil {
		t.Fatalf("expected empty id and nil ctx for nil ExecuteAsync fn, got id=%q ctx=%v", id, ctx)
	}
	if err := <-errCh; err == nil {
		t.Fatal("expected error on errChan for nil ExecuteAsync fn")
	}

	var nilSvc *BaseService
	if nilSvc.GetGoroutineManager() != nil {
		t.Fatal("expected nil manager from nil BaseService")
	}
	if err := nilSvc.Stop(); err != nil {
		t.Fatalf("expected nil error stopping nil BaseService, got %v", err)
	}
}
