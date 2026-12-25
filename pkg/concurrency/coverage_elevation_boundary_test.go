package concurrency

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type boundaryLogEntry struct {
	level  string
	msg    string
	fields []LockField
}

type boundaryRecordingLogger struct {
	mu      sync.Mutex
	entries []boundaryLogEntry
}

func (l *boundaryRecordingLogger) Debug(msg string, fields ...LockField) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, boundaryLogEntry{level: "debug", msg: msg, fields: fields})
}

func (l *boundaryRecordingLogger) Warn(msg string, fields ...LockField) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, boundaryLogEntry{level: "warn", msg: msg, fields: fields})
}

func (l *boundaryRecordingLogger) countMatching(level string, match func(string) bool) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, e := range l.entries {
		if e.level == level && match(e.msg) {
			n++
		}
	}
	return n
}

type boundaryNonTryLocker struct {
	mu sync.Mutex
}

func (b *boundaryNonTryLocker) Lock()   { b.mu.Lock() }
func (b *boundaryNonTryLocker) Unlock() { b.mu.Unlock() }

func newBoundaryStepClock(steps ...time.Duration) func() time.Time {
	base := time.Unix(1700000000, 0)
	idx := 0
	return func() time.Time {
		if idx >= len(steps) {
			return base.Add(steps[len(steps)-1])
		}
		t := base.Add(steps[idx])
		idx++
		return t
	}
}

func TestLockedCallHelpers_StaticDynamicAndPanicRelease(t *testing.T) {
	var mu sync.Mutex
	var rw sync.RWMutex
	state := 10

	DoLocked(&mu, func() { state += 5 })
	DoRLocked(&rw, func() {
		if state != 15 {
			t.Fatalf("expected state 15, got %d", state)
		}
	})

	if got := WithLocked(&mu, func() int { state *= 2; return state }); got != 30 {
		t.Fatalf("WithLocked = %d, want 30", got)
	}
	if got := WithRLocked(&rw, func() int { return state + 1 }); got != 31 {
		t.Fatalf("WithRLocked = %d, want 31", got)
	}

	k, v := WithLocked2(&mu, func() (string, int) { return "k", state })
	if k != "k" || v != 30 {
		t.Fatalf("WithLocked2 = (%q, %d), want (k, 30)", k, v)
	}
	rk, rv := WithRLocked2(&rw, func() (string, int) { return "rk", state + 2 })
	if rk != "rk" || rv != 32 {
		t.Fatalf("WithRLocked2 = (%q, %d), want (rk, 32)", rk, rv)
	}

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected DoLocked to panic")
			}
		}()
		DoLocked(&mu, func() { panic("boom") })
	}()
	if !mu.TryLock() {
		t.Fatal("DoLocked leaked mutex after panic")
	}
	mu.Unlock()
}

func TestWaitHelpers_NilActiveAndCanceledBoundaries(t *testing.T) {
	var nilCtx context.Context
	bg := ContextOrBackground(nilCtx)
	if bg == nil || bg.Err() != nil {
		t.Fatalf("ContextOrBackground(nil) = %v", bg)
	}

	activeCtx, cancelActive := context.WithCancel(context.Background())
	defer cancelActive()
	if got := ContextOrBackground(activeCtx); got != activeCtx {
		t.Fatal("ContextOrBackground did not preserve non-nil context")
	}

	val, err := WithActiveContext(nilCtx, func(c context.Context) (string, error) {
		if c == nil {
			return "", errors.New("expected non-nil context")
		}
		return "ok", nil
	})
	if err != nil || val != "ok" {
		t.Fatalf("WithActiveContext(nil) = (%q, %v), want (ok, nil)", val, err)
	}

	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()

	called := false
	zeroVal, cancelErr := WithActiveContext(canceledCtx, func(context.Context) (int, error) {
		called = true
		return 42, nil
	})
	if called || !errors.Is(cancelErr, context.Canceled) || zeroVal != 0 {
		t.Fatalf("WithActiveContext(canceled) = (%d, %v, called=%v)", zeroVal, cancelErr, called)
	}

	if err := SleepContext(canceledCtx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("SleepContext(canceled) = %v, want context.Canceled", err)
	}
	if err := SleepContext(context.Background(), time.Microsecond); err != nil {
		t.Fatalf("SleepContext(1us) = %v, want nil", err)
	}
}

func TestRunInLockClockAndNilClockFallbacks(t *testing.T) {
	var mu sync.Mutex
	var rw sync.RWMutex
	logger := &boundaryRecordingLogger{}

	if err := runInLockWithLoggerClock(&mu, "nil_clock_w", logger, nil, func() error { return nil }); err != nil {
		t.Fatalf("runInLockWithLoggerClock(nil): %v", err)
	}
	if err := runInRLockWithLoggerClock(&rw, "nil_clock_r", logger, nil, func() error { return nil }); err != nil {
		t.Fatalf("runInRLockWithLoggerClock(nil): %v", err)
	}

	if err := runInLockWithLoggerClock(&mu, "slow_w", logger, newBoundaryStepClock(0, 200*time.Millisecond), func() error { return nil }); err != nil {
		t.Fatalf("runInLockWithLoggerClock(slow): %v", err)
	}
	if err := runInRLockWithLoggerClock(&rw, "slow_r", logger, newBoundaryStepClock(0, 200*time.Millisecond), func() error { return nil }); err != nil {
		t.Fatalf("runInRLockWithLoggerClock(slow): %v", err)
	}

	if got := logger.countMatching("debug", func(m string) bool { return m == "Lock held for extended period" }); got != 1 {
		t.Fatalf("expected 1 write hold debug log, got %d", got)
	}
	if got := logger.countMatching("debug", func(m string) bool { return m == "RLock held for extended period" }); got != 1 {
		t.Fatalf("expected 1 read hold debug log, got %d", got)
	}
}

func TestTimeoutMutexClock_NilClockNonTryLockerAndPanicRecovery(t *testing.T) {
	var rw sync.RWMutex
	var mu sync.Mutex
	logger := &boundaryRecordingLogger{}
	ctx := context.Background()

	if err := withRLockTimeoutClock(&rw, ctx, nil, logger, "nil_clk_r", nil, func() error { return nil }); err != nil {
		t.Fatalf("withRLockTimeoutClock(nil clock): %v", err)
	}
	if err := withLockTimeoutClock(&mu, ctx, nil, logger, "nil_clk_w", nil, func() error { return nil }); err != nil {
		t.Fatalf("withLockTimeoutClock(nil clock): %v", err)
	}

	nonTry := &boundaryNonTryLocker{}
	if err := WithLockTimeout(nonTry, ctx, nil, logger, "non_try", func() error { return nil }); err == nil || !strings.Contains(err.Error(), "TryLock") {
		t.Fatalf("expected TryLock error, got %v", err)
	}
	if logger.countMatching("warn", func(m string) bool { return strings.Contains(m, "waiting for lock") }) == 0 {
		t.Fatal("expected warn log on lock acquisition failure")
	}

	if err := WithRLockTimeout(&rw, ctx, nil, logger, "rlock_panic", func() error { panic("rlock boom") }); err == nil || !strings.Contains(err.Error(), "rlock boom") {
		t.Fatalf("expected recovered rlock panic error, got %v", err)
	}
	if !rw.TryLock() {
		t.Fatal("WithRLockTimeout leaked rlock after panic")
	}
	rw.Unlock()

	SetGlobalConcurrencyConfig(nil)
}
