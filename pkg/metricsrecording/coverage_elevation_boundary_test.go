package metricsrecording

import (
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func setNonTestBinarySeam(t *testing.T) {
	t.Helper()
	orig := isInTest
	isInTest = func() bool { return false }
	t.Cleanup(func() { isInTest = orig })
}

func unsetAsyncAuditEnvForTest(t *testing.T) {
	t.Helper()
	key := AsyncAuditMetricsEventsEnv()
	origVal, hadOrig := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unset %s: %v", key, err)
	}
	t.Cleanup(func() {
		if hadOrig {
			if err := os.Setenv(key, origVal); err != nil {
				t.Errorf("restore %s: %v", key, err)
			}
			return
		}
		if err := os.Unsetenv(key); err != nil {
			t.Errorf("unset %s in cleanup: %v", key, err)
		}
	})
}

func TestCoverageElevation_AsyncAuditMetrics_NonTestBinaryPaths(t *testing.T) {
	setNonTestBinarySeam(t)
	unsetAsyncAuditEnvForTest(t)

	if !AsyncAuditMetricsEventsEnabled() {
		t.Fatal("expected async audit metrics enabled by default in non-test binary")
	}
	if AsyncAuditMetricsEventsRunInline() {
		t.Fatal("expected async audit metrics not to run inline in non-test binary")
	}

	// Explicitly setting 0/false must still disable even in non-test binary.
	t.Setenv(AsyncAuditMetricsEventsEnv(), "0")
	if AsyncAuditMetricsEventsEnabled() {
		t.Fatal("expected explicit 0 to disable async audit metrics in non-test binary")
	}
	t.Setenv(AsyncAuditMetricsEventsEnv(), "false")
	if AsyncAuditMetricsEventsEnabled() {
		t.Fatal("expected explicit false to disable async audit metrics in non-test binary")
	}

	// Re-enable via explicit env and verify nil starter runs tracked work directly.
	t.Setenv(AsyncAuditMetricsEventsEnv(), "1")
	var nilStarterCalls atomic.Int32
	DispatchAsyncAuditMetricsEvent(nil, func() {
		nilStarterCalls.Add(1)
	})
	WaitForAsyncAuditMetricsEvents()
	if got := nilStarterCalls.Load(); got != 1 {
		t.Fatalf("nil starter ran work %d times, want 1", got)
	}
}

func TestCoverageElevation_AsyncAuditMetrics_AsyncStarterAndWait(t *testing.T) {
	setNonTestBinarySeam(t)
	t.Setenv(AsyncAuditMetricsEventsEnv(), "1")

	startedCh := make(chan struct{})
	releaseCh := make(chan struct{})
	var workCount atomic.Int32
	var starterCalls atomic.Int32
	var starterWG sync.WaitGroup

	DispatchAsyncAuditMetricsEvent(func(tracked func()) {
		starterCalls.Add(1)
		goroutinelabels.NewGoroutine("test_async_audit_dispatch", "verify async tracked dispatch").
			WithWaitGroup(&starterWG).
			StartSimple(tracked)
	}, func() {
		close(startedCh)
		<-releaseCh
		workCount.Add(1)
	})

	<-startedCh
	waitDone := make(chan struct{})
	var waiterWG sync.WaitGroup
	goroutinelabels.NewGoroutine("test_async_audit_wait", "wait for async dispatch").
		WithWaitGroup(&waiterWG).
		StartSimple(func() {
			WaitForAsyncAuditMetricsEvents()
			close(waitDone)
		})

	close(releaseCh)
	<-waitDone
	waiterWG.Wait()
	starterWG.Wait()

	if got := starterCalls.Load(); got != 1 {
		t.Fatalf("starterCalls = %d, want 1", got)
	}
	if got := workCount.Load(); got != 1 {
		t.Fatalf("workCount = %d, want 1", got)
	}
}
