package context

import (
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestStorageContextProviderConcurrentRaceSafety(t *testing.T) {
	t.Cleanup(func() {
		RegisterStorageContextProvider(NewStorageContext)
	})

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("context", "test-storage-provider-writer").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if j%2 == 0 {
					RegisterStorageContextProvider(nil)
				} else {
					RegisterStorageContextProvider(NewStorageContext)
				}
			}
		})
		goroutinelabels.NewGoroutine("context", "test-storage-provider-reader").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if got := GetStorageContext(); got == nil {
					t.Errorf("GetStorageContext returned nil")
				}
			}
		})
	}
	wg.Wait()
}
