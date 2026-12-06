package context

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestCacheContextNilAndConcurrencySafety(t *testing.T) {
	if got := GetCacheContext(nil); got != nil { //nolint:staticcheck // testing nil context guard
		t.Fatalf("expected nil from GetCacheContext(nil), got %v", got)
	}

	ctx := WithCacheUpdate(nil, "OBJ-1", "goal", "/tmp/obj.yaml") //nolint:staticcheck // testing nil context guard
	got := GetCacheContext(ctx)
	if got == nil || got.NewID != "OBJ-1" || got.Operation != CacheOperationUpdate {
		t.Fatalf("expected update cache context from nil parent, got %+v", got)
	}

	var nilInv *CacheInvalidationContext
	if nilInv.WithContext(context.Background()) != nil {
		t.Fatalf("expected nil from (*CacheInvalidationContext)(nil).WithContext")
	}
	if nilInv.GetState() != StatePending || nilInv.GetContext() != nil {
		t.Fatalf("expected zero values from nil CacheInvalidationContext")
	}
	nilInv.SetState(StateCompleted)

	var nilFresh *CacheFreshnessContext
	if nilFresh.WithAffectedKinds([]string{"goal"}) != nil || nilFresh.WithContext(context.Background()) != nil {
		t.Fatalf("expected nil from (*CacheFreshnessContext)(nil) fluent setters")
	}
	if nilFresh.GetState() != StatePending || nilFresh.GetContext() != nil {
		t.Fatalf("expected zero values from nil CacheFreshnessContext")
	}
	nilFresh.SetState(StateCompleted)

	inv := NewCacheInvalidationContext([]string{"A"}, "/root", "test")
	fresh := NewCacheFreshnessContext("/root", "test", "update")
	inv.WithContext(nil) //nolint:staticcheck // testing nil fallback
	if inv.GetContext() == nil {
		t.Fatalf("expected non-nil default context after WithContext(nil)")
	}
	fresh.WithContext(nil) //nolint:staticcheck // testing nil fallback
	if fresh.GetContext() == nil {
		t.Fatalf("expected non-nil default context after WithContext(nil)")
	}

	var wg sync.WaitGroup
	for range 8 {
		goroutinelabels.NewGoroutine("test_cache_ctx_race", "concurrent WithContext/GetContext").
			WithWaitGroup(&wg).
			StartSimple(func() {
				for range 50 {
					inv.WithContext(context.Background())
					_ = inv.GetContext()
					fresh.WithContext(context.Background())
					_ = fresh.GetContext()
				}
			})
	}
	wg.Wait()
}

func TestQueryContextNegativeLimitAndNilSafety(t *testing.T) {
	var nilQ *QueryContext
	nilQ.Compute()
	if nilQ.GetEffectiveLimit() != 0 || nilQ.ShouldPaginate() || nilQ.ShouldGroup() || nilQ.ShouldSort() {
		t.Fatalf("expected zero/false from nil QueryContext")
	}
	if nilQ.GetSortOrder() != sortOrderDESC {
		t.Fatalf("expected DESC default from nil QueryContext, got %q", nilQ.GetSortOrder())
	}

	q := NewQueryContext(&StorageContext{DefaultPageSize: 25, MaxPageSize: 100}, -5, 0, "", "", false)
	if got := q.GetEffectiveLimit(); got != 100 {
		t.Fatalf("expected negative requested limit clamped and defaulted to MaxPageSize 100, got %d", got)
	}

	qNoMax := NewQueryContext(&StorageContext{DefaultPageSize: 25}, -10, 0, "", "", false)
	if got := qNoMax.GetEffectiveLimit(); got != 25 {
		t.Fatalf("expected negative requested limit clamped to DefaultPageSize 25, got %d", got)
	}
}

func TestValidationContextNilAndWithContextRaceSafety(t *testing.T) {
	var nilV *ValidationContext
	if nilV.WithWorkers(2) != nil || nilV.WithMaxCacheAge(time.Second) != nil ||
		nilV.WithTimeout(time.Second) != nil || nilV.WithEnabledTiers([]int{1}) != nil ||
		nilV.WithEnabledKinds([]string{"goal"}) != nil || nilV.WithCacheOnly(true) != nil ||
		nilV.WithRefreshCache(true) != nil || nilV.WithContext(context.Background()) != nil {
		t.Fatalf("expected nil from nil ValidationContext fluent setters")
	}
	if nilV.GetContext() != nil || nilV.IsTierEnabled(1) || nilV.IsKindEnabled("goal") || nilV.GetPriority("id", "goal") != 2 {
		t.Fatalf("unexpected non-default result on nil ValidationContext")
	}
	if nilV.GetState() != StatePending {
		t.Fatalf("expected StatePending on nil ValidationContext")
	}
	nilV.SetState(StateCompleted)
	if errs := nilV.Validate(); len(errs) == 0 {
		t.Fatalf("expected validation error for nil ValidationContext")
	}

	v := NewValidationContext("/project")
	v.WithContext(nil) //nolint:staticcheck // testing nil fallback
	if v.GetContext() == nil {
		t.Fatalf("expected non-nil default context after WithContext(nil)")
	}

	var wg sync.WaitGroup
	for range 8 {
		goroutinelabels.NewGoroutine("test_validation_ctx_race", "concurrent WithContext/GetContext").
			WithWaitGroup(&wg).
			StartSimple(func() {
				for range 50 {
					v.WithContext(context.Background())
					_ = v.GetContext()
				}
			})
	}
	wg.Wait()
}

func TestLoggingContextNilAndTypedNilMergeSafety(t *testing.T) {
	var nilL *LoggingContext
	if nilL.WithSuppressDebugToStdout(true) != nil || nilL.WithLevel(1) != nil {
		t.Fatalf("expected nil from nil LoggingContext fluent setters")
	}
	nilL.SetPrecedence(1)
	nilL.SetDepth(1)
	if nilL.GetPrecedence() != PrecedenceDefault || nilL.GetDepth() != DepthRoot || nilL.ShouldSuppressDebugToStdout() {
		t.Fatalf("unexpected defaults from nil LoggingContext")
	}
	if errs := nilL.Validate(); len(errs) == 0 {
		t.Fatalf("expected validation error for nil LoggingContext")
	}

	lc := NewHumanLoggingContext()
	// Typed-nil target must not panic
	var typedNil ChainableContext = (*LoggingContext)(nil)
	if merged := lc.Merge(typedNil); merged != lc {
		t.Fatalf("expected self when merging typed-nil LoggingContext, got %v", merged)
	}
	if merged := nilL.Merge(lc); merged != lc {
		t.Fatalf("expected target when merging from nil receiver, got %v", merged)
	}

	ctx := WithLoggingContext(nil, lc) //nolint:staticcheck // testing nil context guard
	if got := GetLoggingContext(ctx); got != lc {
		t.Fatalf("expected logging context from nil parent, got %v", got)
	}
}
