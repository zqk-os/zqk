package system

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type plan361G03Coord struct {
	emitErr     error
	panicOnEmit bool
	emits       atomic.Int32
	notified    chan struct{}
}

func (c *plan361G03Coord) Emit(_ context.Context, _ *coordination.EventContext) error {
	c.emits.Add(1)
	if c.notified != nil {
		c.notified <- struct{}{}
	}
	if c.panicOnEmit {
		panic("plan361-g03 emit panic")
	}
	return c.emitErr
}

func plan361G03WaitEmits(t *testing.T, fake *plan361G03Coord, want int32) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for fake.emits.Load() < want {
		select {
		case <-fake.notified:
		case <-timer.C:
			t.Fatalf("coordinator emits = %d, want >= %d", fake.emits.Load(), want)
		}
	}
}

func (c *plan361G03Coord) Subscribe(_ coordination.OperationalEventSubscriber) string {
	return "plan361-g03"
}

func (c *plan361G03Coord) Unsubscribe(_ string) {}

func plan361G03SwapCoordinator(t *testing.T, coord coordination.EventCoordinator) {
	t.Helper()
	prev := coordination.GetCoordinator()
	coordination.SetGlobalCoordinator(coord)
	t.Cleanup(func() {
		if err := coordination.DrainGlobalCoordinator(5 * time.Second); err != nil {
			t.Errorf("drain swapped coordinator: %v", err)
		}
		coordination.SetGlobalCoordinator(prev)
	})
}

func TestPlan361G03CacheCoord_ProgressEmitBranches(t *testing.T) {
	plan361G03Isolate(t)
	ctx := context.Background()
	emitObjectIDCacheProgressViaCoordinator(ctx, emptyValue, eventStatusLoading, "ignored empty operation")

	fake := &plan361G03Coord{notified: make(chan struct{}, 2)}
	plan361G03SwapCoordinator(t, fake)
	emitObjectIDCacheProgressViaCoordinator(ctx, "op-progress", eventStatusLoading, "loading cache")
	emitObjectIDCacheProgressViaCoordinator(ctx, "op-progress", "ready", "cache ready")
	plan361G03WaitEmits(t, fake, 2)
	plan361G03JoinRoot(t, t.TempDir())
	if fake.emits.Load() < 2 {
		t.Fatalf("expected fake coordinator emits, got %d", fake.emits.Load())
	}

	errFake := &plan361G03Coord{emitErr: errors.New("emit failed"), notified: make(chan struct{}, 1)}
	plan361G03SwapCoordinator(t, errFake)
	emitObjectIDCacheProgressViaCoordinator(ctx, "op-err", "error", "cache error")
	plan361G03WaitEmits(t, errFake, 1)
	plan361G03JoinRoot(t, t.TempDir())
	if errFake.emits.Load() != 1 {
		t.Fatalf("error coordinator emits = %d, want 1", errFake.emits.Load())
	}

	panicFake := &plan361G03Coord{panicOnEmit: true, notified: make(chan struct{}, 1)}
	plan361G03SwapCoordinator(t, panicFake)
	emitObjectIDCacheProgressViaCoordinator(ctx, "op-panic", "timeout", "cache timeout")
	plan361G03WaitEmits(t, panicFake, 1)
	plan361G03JoinRoot(t, t.TempDir())
	if panicFake.emits.Load() != 1 {
		t.Fatalf("panic coordinator emits = %d, want 1", panicFake.emits.Load())
	}
}

func TestPlan361G03CacheCoord_ProgressEmitWithoutBudgetAndRealCoordinator(t *testing.T) {
	prevBud := goroutinelabels.DefaultBudget()
	goroutinelabels.SetDefaultBudget(nil)
	t.Cleanup(func() { goroutinelabels.SetDefaultBudget(prevBud) })

	root := plan361G03Wave2Root(t)
	ctx := context.Background()
	emitObjectIDCacheProgressViaCoordinator(ctx, "op-real", eventStatusLoading, "real coordinator loading")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	emitObjectIDCacheProgressViaCoordinator(canceled, "op-canceled", "ready", "canceled progress")
	plan361G03JoinRoot(t, root)
}

func TestPlan361G03CacheCoord_AuditAndSidecarEvents(t *testing.T) {
	root := plan361G03Wave2Root(t)
	ctx := context.Background()

	emitCacheBuildEventViaCoordinator(ctx, root, nil, "build", 0, false, time.Millisecond, "system")
	emitCacheBuildEventViaCoordinator(ctx, root, nil, "rebuild", 4, true, 2*time.Millisecond, "system")
	emitCacheSaveEventViaCoordinator(ctx, root, nil, 4, time.Millisecond, "system")
	emitCacheAvailabilityEventViaCoordinator(ctx, root, nil, true, 4, "validation_start", "system")
	emitCacheAvailabilityEventViaCoordinator(ctx, root, nil, false, 0, "reference_check", "system")
	emitCacheSidecarsIdleViaCoordinator(ctx, root)
	plan361G03JoinRoot(t, root)

	emitCacheAuditEvent(ctx, "", "system", "save", "skip empty root", sourceCacheSave, severityLow, eventStatusComplete, eventTypeCacheOperation, false, 0, nil, nil)
}
