package process

import (
	"os"
	"testing"
	"time"
)

func TestDisconnectTimeoutMonitor_NestedRefCount(t *testing.T) {
	if IsTimeoutMonitorDisconnected() {
		t.Fatal("expected connected initially")
	}

	outerCalled := 0
	innerCalled := 0
	outerReconnect := DisconnectTimeoutMonitor(func() { outerCalled++ })
	innerReconnect := DisconnectTimeoutMonitor(func() { innerCalled++ })

	if !IsTimeoutMonitorDisconnected() {
		t.Fatal("expected disconnected while nested sessions are active")
	}

	// Inner reconnect must not re-enable timeout monitor while outer session is active.
	innerReconnect()
	if !IsTimeoutMonitorDisconnected() {
		t.Fatal("expected still disconnected after inner reconnect while outer session is active")
	}
	if outerCalled != 0 || innerCalled != 0 {
		t.Fatalf("expected callbacks deferred until outermost reconnect, got outer=%d inner=%d", outerCalled, innerCalled)
	}

	// Idempotent inner reconnect must not underflow refcount.
	innerReconnect()
	if !IsTimeoutMonitorDisconnected() {
		t.Fatal("expected still disconnected after duplicate inner reconnect")
	}

	outerReconnect()
	if IsTimeoutMonitorDisconnected() {
		t.Fatal("expected reconnected after outer reconnect")
	}
	if outerCalled != 1 || innerCalled != 1 {
		t.Fatalf("expected callbacks invoked once each, got outer=%d inner=%d", outerCalled, innerCalled)
	}
}

func TestIsAncestorPID_WarmCacheMissFallback(t *testing.T) {
	self := os.Getpid()
	parent := os.Getppid()
	if parent <= 1 {
		t.Skip("ppid <= 1 in this environment")
	}

	// Seed a warm procTableCache that omits self (simulating a freshly spawned child PID).
	procTableMu.Lock()
	origCache := procTableCache
	origTime := procTableTime
	procTableCache = map[int]int{parent: 1}
	procTableTime = time.Now()
	procTableMu.Unlock()
	t.Cleanup(func() {
		procTableMu.Lock()
		procTableCache = origCache
		procTableTime = origTime
		procTableMu.Unlock()
	})

	if !IsAncestorPID(parent, self) {
		t.Fatalf("expected IsAncestorPID(%d, %d) to fall back to live lookup on warm cache miss", parent, self)
	}
}
