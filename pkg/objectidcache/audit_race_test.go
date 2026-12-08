package objectidcache

import (
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
)

func TestCacheObservers_ConcurrentSetAndReadRaceFree(t *testing.T) {
	prevSave, prevBuild, prevHit, prevMiss := getCacheLifecycleObservers()
	t.Cleanup(func() {
		SetCacheLifecycleObservers(prevSave, prevBuild, prevHit, prevMiss)
		SetCacheAuditFunc(nil)
	})

	var wg sync.WaitGroup
	const workers = 4
	const iters = 200

	for i := 0; i < workers; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_cache_observer_writer", "exercise concurrent observer registration").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				SetCacheAuditFunc(func(string, string, string, string, string, string, string) {})
				SetCacheLifecycleObservers(
					func(string, int, time.Duration) {},
					func(string, string, int, bool, time.Duration) {},
					func(string, logging.Logger) {},
					func(string, int, logging.Logger) {},
				)
				SetCacheLifecycleObservers(nil, nil, nil, nil)
				SetCacheAuditFunc(nil)
			}
		})

		wg.Add(1)
		goroutinelabels.NewGoroutine("test_cache_observer_reader", "exercise concurrent observer invocation").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				emitCacheAudit("e", "id", "kind", "path", "op", "info", "system")
				if fn := getCacheSaveObserver(); fn != nil {
					fn("root", 1, time.Millisecond)
				}
				if fn := getCacheBuildObserver(); fn != nil {
					fn("root", "build", 1, false, time.Millisecond)
				}
				if fn := getCacheHitObserver(); fn != nil {
					fn("OBJ-1", nil)
				}
				if fn := getCacheMissObserver(); fn != nil {
					fn("OBJ-2", 0, nil)
				}
			}
		})
	}

	wg.Wait()
}
