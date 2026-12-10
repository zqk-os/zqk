package storage

import (
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type noopCacheProvider struct{}

func (noopCacheProvider) GetFilePathsForKind(string) []string        { return nil }
func (noopCacheProvider) LocateObject(string) (string, string, bool) { return "", "", false }

func TestGlobalCacheProviderConcurrentRaceSafety(t *testing.T) {
	prev := GetGlobalCacheProvider()
	t.Cleanup(func() { SetGlobalCacheProvider(prev) })

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("storage", "test-cacheprovider-writer").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if j%2 == 0 {
					SetGlobalCacheProvider(nil)
				} else {
					SetGlobalCacheProvider(noopCacheProvider{})
				}
			}
		})
		goroutinelabels.NewGoroutine("storage", "test-cacheprovider-reader").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				_ = GetGlobalCacheProvider()
			}
		})
	}
	wg.Wait()
}
