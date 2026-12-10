package transceiver

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/scheduler/transceiver/types"
)

func TestRegexpCache_BoundedAndSkipsInvalidPatterns(t *testing.T) {
	// Invalid patterns must return error and must not enter the cache.
	if _, err := getCachedRegexp("[unclosed"); err == nil {
		t.Fatal("expected error for invalid regexp")
	}
	regexpCacheMu.RLock()
	_, cachedInvalid := regexpCache["[unclosed"]
	regexpCacheMu.RUnlock()
	if cachedInvalid {
		t.Fatal("invalid regexp pattern must not be cached")
	}

	// Exceeding maxCachedRegexps must bound cache size <= maxCachedRegexps.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		workerID := g
		wg.Add(1)
		goroutinelabels.NewGoroutine("transceiver", "regex-cache-bound-test").StartSimple(func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				pat := fmt.Sprintf("^worker-%d-item-%d$", workerID, i)
				re, err := getCachedRegexp(pat)
				if err != nil || re == nil {
					t.Errorf("unexpected compile failure for %q: %v", pat, err)
					return
				}
			}
		})
	}
	wg.Wait()

	regexpCacheMu.RLock()
	size := len(regexpCache)
	regexpCacheMu.RUnlock()
	if size > maxCachedRegexps {
		t.Fatalf("expected regexpCache size <= %d, got %d", maxCachedRegexps, size)
	}
}

func TestSchedulerBroker_NilGuards(t *testing.T) {
	ctx := context.Background()
	msg := types.Message{}

	var nilBroker *SchedulerBroker
	if err := nilBroker.RouteAsync(ctx, msg); err == nil {
		t.Fatal("expected error for nil SchedulerBroker.RouteAsync")
	}
	if err := nilBroker.RouteSync(ctx, msg); err == nil {
		t.Fatal("expected error for nil SchedulerBroker.RouteSync")
	}

	nilRouterBroker := NewSchedulerBroker(nil, nil)
	if err := nilRouterBroker.RouteAsync(ctx, msg); err == nil {
		t.Fatal("expected error for nil router in RouteAsync")
	}
	if err := nilRouterBroker.RouteSync(ctx, msg); err == nil {
		t.Fatal("expected error for nil router in RouteSync")
	}
}
