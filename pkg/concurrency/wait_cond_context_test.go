package concurrency

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestWaitCondContext_AlreadyReady(t *testing.T) {
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	err := WaitCondContext(context.Background(), cond, &mu, func() bool { return true })
	if err != nil {
		t.Fatalf("WaitCondContext: %v", err)
	}
}

func TestWaitCondContext_CompletesWhenPredicateTrueAfterBroadcast(t *testing.T) {
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	var n int
	ctx := context.Background()

	firstCheck := make(chan struct{})
	var once sync.Once
	goroutinelabels.NewGoroutine("concurrency_test", "predicate trigger").StartSimple(func() {
		<-firstCheck
		mu.Lock()
		n = 1
		cond.Broadcast()
		mu.Unlock()
	})

	err := WaitCondContext(ctx, cond, &mu, func() bool {
		once.Do(func() { close(firstCheck) })
		return n >= 1
	})
	if err != nil {
		t.Fatalf("WaitCondContext: %v", err)
	}
}

func TestWaitCondContext_CancelUnblocks(t *testing.T) {
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	ctx, cancel := context.WithCancel(context.Background())
	firstCheck := make(chan struct{})
	var once sync.Once
	goroutinelabels.NewGoroutine("concurrency_test", "cancel unblock").StartSimple(func() {
		<-firstCheck
		// Acquiring and releasing mu guarantees WaitCondContext has entered cond.Wait().
		mu.Lock()
		mu.Unlock() //nolint:staticcheck // synchronization fence ensuring cond.Wait released mu
		cancel()
	})
	err := WaitCondContext(ctx, cond, &mu, func() bool {
		once.Do(func() { close(firstCheck) })
		return false
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v want %v", err, context.Canceled)
	}
}
