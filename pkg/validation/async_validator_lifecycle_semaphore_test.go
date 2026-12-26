package validation

import (
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestValidationSemaphoreCapacity_FailFastCap(t *testing.T) {
	t.Parallel()
	got := validationSemaphoreCapacity(32)
	if got > 16 {
		t.Fatalf("validationSemaphoreCapacity(32)=%d exceeds fail-fast cap 16", got)
	}
	if runtime.NumCPU()*2 >= 16 && got != 16 {
		t.Fatalf("validationSemaphoreCapacity(32)=%d want 16 on this host", got)
	}
	if got < 4 {
		t.Fatalf("validationSemaphoreCapacity(32)=%d below floor 4", got)
	}
	got = validationSemaphoreCapacity(4)
	if got != 4 {
		t.Fatalf("validationSemaphoreCapacity(4)=%d want 4", got)
	}
}

func newNestedValidationWaitChans() (done, timeout chan struct{}) {
	return make(chan struct{}), make(chan struct{})
}

func TestAwaitNestedValidation_TimeoutStillWaitsForDone(t *testing.T) {
	t.Parallel()
	done, timeout := newNestedValidationWaitChans()
	resCh := make(chan bool, 1)
	var completed atomic.Bool

	goroutinelabels.NewGoroutine("validation_test", "await nested validation timeout wait").StartSimple(func() {
		resCh <- awaitNestedValidation(done, timeout)
	})

	// Unbuffered send unblocks only once awaitNestedValidation selects <-timeout while done is still open.
	timeout <- struct{}{}

	select {
	case timedOut := <-resCh:
		t.Fatalf("returned early (timedOut=%v) before done closed", timedOut)
	default:
	}

	completed.Store(true)
	close(done)

	timedOut := <-resCh
	if !timedOut {
		t.Fatal("expected timedOut=true")
	}
	if !completed.Load() {
		t.Fatal("expected nested validation completion before awaitNestedValidation returned")
	}
}

func TestAwaitNestedValidation_CompletesBeforeTimeout(t *testing.T) {
	t.Parallel()
	done, timeout := newNestedValidationWaitChans()
	close(done)
	if awaitNestedValidation(done, timeout) {
		t.Fatal("expected timedOut=false when done is already closed")
	}
}
