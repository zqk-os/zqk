package errorsuggest

import (
	"errors"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestDefaultServiceConcurrentRaceSafety(t *testing.T) {
	t.Cleanup(func() { SetDefault(nil) })

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		goroutinelabels.NewGoroutine("errorsuggest", "test-default-writer").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if j%2 == 0 {
					SetDefault(nil)
				} else {
					SetDefault(&defaultService{})
				}
			}
		})
		goroutinelabels.NewGoroutine("errorsuggest", "test-default-reader").StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if svc := Default(); svc == nil {
					t.Errorf("Default() returned nil")
				}
				_ = Suggest(errors.New("flag provided but not defined: -foo"), Options{})
			}
		})
	}
	wg.Wait()
}
