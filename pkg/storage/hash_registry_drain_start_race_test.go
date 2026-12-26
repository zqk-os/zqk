package storage

import (
	"context"
	"sync"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// TestHashRegistry_DrainConcurrentWorkerStart waits on the worker WaitGroup
// while another goroutine starts the save worker. The worker's WaitGroup.Add
// must be ordered against Drain's Wait, otherwise the race detector reports
// a race on the WaitGroup.
func TestHashRegistry_DrainConcurrentWorkerStart(t *testing.T) {
	const iterations = 300

	for i := 0; i < iterations; i++ {
		registry := NewHashRegistry(pkgctx.NewSystemContext(), "drain_start_race", t.TempDir())

		var starters sync.WaitGroup
		goroutinelabels.NewGoroutine("hash_registry_start_driver", "start save worker during drain").
			WithWaitGroup(&starters).
			StartSimple(func() {
				registry.wakeWorkerIfNeeded()
			})
		goroutinelabels.NewGoroutine("hash_registry_drain_driver", "drain hash registry during worker start").
			WithWaitGroup(&starters).
			StartSimple(func() {
				if err := registry.Drain(context.Background()); err != nil {
					t.Errorf("drain failed: %v", err)
				}
			})
		starters.Wait()

		if err := registry.Drain(context.Background()); err != nil {
			t.Fatalf("final drain failed: %v", err)
		}
	}
}
