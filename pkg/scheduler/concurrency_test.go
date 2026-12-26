package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestGoroutineConcurrencyFrameworkUsage(t *testing.T) {
	// Simple test to verify that the goroutine labels and budget are being used
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	// In the future, I would check goroutinelabels.GetBudget() or similar to verify consumption
	goroutinelabels.NewGoroutine("test", "test work").
		WithContext(ctx).
		StartSimple(func() {
			close(done)
		})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for labeled goroutine")
	}
}
