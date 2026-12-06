package overseer

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestHealthMonitor_DefaultsAndLifecycle(t *testing.T) {
	hm := NewHealthMonitor(0, 0)
	if hm.maxErrors != 3 {
		t.Fatalf("expected default maxErrors=3, got %d", hm.maxErrors)
	}
	if hm.timeout != 5*time.Second {
		t.Fatalf("expected default timeout=5s, got %v", hm.timeout)
	}

	ctx := context.Background()

	// Unregistered daemon with no heartbeat or probe is healthy.
	state, err := hm.CheckHealth(ctx, "ambient")
	if err != nil || state != HealthStateHealthy {
		t.Fatalf("expected healthy for unregistered daemon, got state=%q err=%v", state, err)
	}
	if got := hm.FailureCount("ambient"); got != 0 {
		t.Fatalf("expected FailureCount=0, got %d", got)
	}

	// Failing probe transitions degraded -> degraded -> unhealthy at maxErrors.
	probeErr := errors.New("ipc socket refused")
	probeShouldFail := true
	hm.RegisterProbe("scheduler", func(ctx context.Context) error {
		if probeShouldFail {
			return probeErr
		}
		return nil
	})

	state, err = hm.CheckHealth(ctx, "scheduler")
	if state != HealthStateDegraded || err == nil {
		t.Fatalf("expected degraded on 1st failure, got state=%q err=%v", state, err)
	}
	if got := hm.FailureCount("scheduler"); got != 1 {
		t.Fatalf("expected FailureCount=1, got %d", got)
	}

	state, err = hm.CheckHealth(ctx, "scheduler")
	if state != HealthStateDegraded || err == nil {
		t.Fatalf("expected degraded on 2nd failure, got state=%q err=%v", state, err)
	}

	state, err = hm.CheckHealth(ctx, "scheduler")
	if state != HealthStateUnhealthy || !errors.Is(err, ErrDaemonUnhealthy) {
		t.Fatalf("expected unhealthy wrapping ErrDaemonUnhealthy on 3rd failure, got state=%q err=%v", state, err)
	}
	if got := hm.FailureCount("scheduler"); got != 3 {
		t.Fatalf("expected FailureCount=3, got %d", got)
	}

	// Successful probe resets failure count and restores healthy state.
	probeShouldFail = false
	state, err = hm.CheckHealth(ctx, "scheduler")
	if err != nil || state != HealthStateHealthy {
		t.Fatalf("expected healthy after probe recovery, got state=%q err=%v", state, err)
	}
	if got := hm.FailureCount("scheduler"); got != 0 {
		t.Fatalf("expected FailureCount=0 after recovery, got %d", got)
	}
}

func TestHealthMonitor_HeartbeatFreshnessAndTimeout(t *testing.T) {
	hm := NewHealthMonitor(2, 50*time.Millisecond)
	ctx := context.Background()

	hm.RecordHeartbeat("steward")
	state, err := hm.CheckHealth(ctx, "steward")
	if err != nil || state != HealthStateHealthy {
		t.Fatalf("expected healthy with fresh heartbeat, got state=%q err=%v", state, err)
	}

	// Backdate heartbeat past timeout without sleeping for deterministic execution.
	hm.mu.Lock()
	hm.heartbeats["steward"] = time.Now().Add(-200 * time.Millisecond)
	hm.mu.Unlock()

	state, err = hm.CheckHealth(ctx, "steward")
	if state != HealthStateUnhealthy || !errors.Is(err, ErrDaemonHeartbeatTimeout) {
		t.Fatalf("expected unhealthy wrapping ErrDaemonHeartbeatTimeout, got state=%q err=%v", state, err)
	}
	if got := hm.FailureCount("steward"); got != 1 {
		t.Fatalf("expected FailureCount=1 after heartbeat timeout, got %d", got)
	}

	// Recording a fresh heartbeat clears consecutive failures.
	hm.RecordHeartbeat("steward")
	if got := hm.FailureCount("steward"); got != 0 {
		t.Fatalf("expected FailureCount=0 after fresh heartbeat, got %d", got)
	}
}

func TestWakePayload_Validate(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name    string
		payload WakePayload
		wantErr bool
	}{
		{
			name:    "empty id",
			payload: WakePayload{Source: "scheduler", EventKind: "tick", Timestamp: now},
			wantErr: true,
		},
		{
			name:    "empty source",
			payload: WakePayload{ID: "w1", EventKind: "tick", Timestamp: now},
			wantErr: true,
		},
		{
			name:    "empty event kind",
			payload: WakePayload{ID: "w1", Source: "scheduler", Timestamp: now},
			wantErr: true,
		},
		{
			name:    "zero timestamp",
			payload: WakePayload{ID: "w1", Source: "scheduler", EventKind: "tick"},
			wantErr: true,
		},
		{
			name:    "stale timestamp",
			payload: WakePayload{ID: "w1", Source: "scheduler", EventKind: "tick", Timestamp: now.Add(-2 * time.Hour)},
			wantErr: true,
		},
		{
			name:    "valid payload",
			payload: WakePayload{ID: "w1", Source: "scheduler", EventKind: "tick", Timestamp: now},
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.payload.Validate()
			if tc.wantErr {
				if !errors.Is(err, ErrMalformedWakePayload) {
					t.Fatalf("expected ErrMalformedWakePayload, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}

func TestWakeCircuitBreaker_LifecycleAndCooldown(t *testing.T) {
	defaultCB := NewWakeCircuitBreaker(0, 0)
	if defaultCB.maxFailures != 5 || defaultCB.cooldown != 10*time.Second {
		t.Fatalf("unexpected defaults: maxFailures=%d cooldown=%v", defaultCB.maxFailures, defaultCB.cooldown)
	}

	cb := NewWakeCircuitBreaker(2, time.Minute)
	p := WakePayload{ID: "w1", Source: "test", EventKind: "ping", Timestamp: time.Now()}

	if cb.IsTripped() {
		t.Fatal("expected new breaker not tripped")
	}

	if tripped := cb.RecordFailure(p); tripped {
		t.Fatal("expected first failure not to trip breaker")
	}
	cb.RecordSuccess()
	if cb.failureCount != 0 {
		t.Fatalf("expected RecordSuccess to reset failureCount to 0, got %d", cb.failureCount)
	}

	_ = cb.RecordFailure(p)
	if tripped := cb.RecordFailure(p); !tripped {
		t.Fatal("expected second consecutive failure to trip breaker")
	}
	if !cb.IsTripped() {
		t.Fatal("expected breaker to report tripped during cooldown")
	}

	// RecordSuccess while tripped should not clear failureCount prematurely.
	cb.RecordSuccess()
	if !cb.IsTripped() {
		t.Fatal("expected breaker to remain tripped during cooldown")
	}

	// QuarantineSnapshot returns an isolated copy.
	snap := cb.QuarantineSnapshot()
	if len(snap) != 3 {
		t.Fatalf("expected 3 quarantined payloads, got %d", len(snap))
	}
	snap[0].ID = "mutated"
	if cb.QuarantineSnapshot()[0].ID != "w1" {
		t.Fatal("expected QuarantineSnapshot to return defensive copy")
	}

	// Expire cooldown deterministically without sleeping.
	cb.mu.Lock()
	cb.trippedUntil = time.Now().Add(-time.Second)
	cb.mu.Unlock()

	if cb.IsTripped() {
		t.Fatal("expected breaker to auto-reset after cooldown expires")
	}
}

func TestWakeDispatcher_DispatchCircuitAndQuarantine(t *testing.T) {
	// Nil breaker uses default breaker.
	defaultDisp := NewWakeDispatcher(nil)
	if defaultDisp.breaker == nil {
		t.Fatal("expected default breaker when nil passed")
	}

	cb := NewWakeCircuitBreaker(2, time.Minute)
	disp := NewWakeDispatcher(cb)
	ctx := context.Background()

	var handled []string
	var failHandler bool
	disp.Subscribe("cap.wake", func(ctx context.Context, payload WakePayload) error {
		if failHandler {
			return errors.New("downstream busy")
		}
		handled = append(handled, payload.ID)
		return nil
	})

	// 1. Valid dispatch succeeds.
	valid := WakePayload{ID: "w-ok", Source: "scheduler", EventKind: "cap.wake", Timestamp: time.Now()}
	if err := disp.Dispatch(ctx, valid); err != nil {
		t.Fatalf("expected valid dispatch to succeed, got %v", err)
	}
	if len(handled) != 1 || handled[0] != "w-ok" {
		t.Fatalf("expected handler to receive w-ok, got %v", handled)
	}

	// 2. Malformed payload returns ErrMalformedWakePayload and quarantines (failure 1/2).
	malformed := WakePayload{ID: "", Source: "scheduler", EventKind: "cap.wake", Timestamp: time.Now()}
	if err := disp.Dispatch(ctx, malformed); !errors.Is(err, ErrMalformedWakePayload) {
		t.Fatalf("expected ErrMalformedWakePayload, got %v", err)
	}

	// 3. Handler failure wraps error and trips breaker (failure 2/2).
	failHandler = true
	if err := disp.Dispatch(ctx, valid); err == nil {
		t.Fatal("expected handler failure error")
	}

	// 4. Subsequent valid dispatch while tripped returns ErrCircuitBreakerTripped.
	failHandler = false
	if err := disp.Dispatch(ctx, valid); !errors.Is(err, ErrCircuitBreakerTripped) {
		t.Fatalf("expected ErrCircuitBreakerTripped, got %v", err)
	}

	if got := len(disp.QuarantinedWakes()); got != 3 {
		t.Fatalf("expected 3 quarantined wakes, got %d", got)
	}
}
