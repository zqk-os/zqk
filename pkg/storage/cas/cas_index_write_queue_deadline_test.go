package cas

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

type stubShutdownCoordinator struct {
	initiated bool
}

func (s *stubShutdownCoordinator) RegisterQueue(QueueShutdownHandler) {}
func (s *stubShutdownCoordinator) IsShutdownInitiated() bool          { return s.initiated }

func TestListingIndexWriteQueue_EnqueueUpdateContext_DistinguishesDeadlineFromShutdown(t *testing.T) {
	prevCoord := GlobalShutdownCoordinator
	defer func() { GlobalShutdownCoordinator = prevCoord }()

	t.Run("expired_deadline_on_live_storage_never_reports_shutdown", func(t *testing.T) {
		GlobalShutdownCoordinator = &stubShutdownCoordinator{initiated: false}
		q := NewListingIndexWriteQueue()

		expiredCtx, cancel := context.WithDeadline(pkgctx.NewSystemContext(), time.Now().Add(-time.Second))
		defer cancel()

		_, err := q.EnqueueUpdateContext(expiredCtx, "goal", "GOAL-001", "deadbeef", nil)
		if err == nil {
			t.Fatal("expected deadline error, got nil")
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected error wrapping context.DeadlineExceeded, got: %v", err)
		}
		if strings.Contains(err.Error(), "shutdown in progress") {
			t.Fatalf("must not report shutdown in progress for expired caller context, got: %v", err)
		}
	})

	t.Run("canceled_context_on_live_storage_never_reports_shutdown", func(t *testing.T) {
		GlobalShutdownCoordinator = &stubShutdownCoordinator{initiated: false}
		q := NewListingIndexWriteQueue()

		canceledCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
		cancel()

		_, err := q.EnqueueUpdateContext(canceledCtx, "goal", "GOAL-001", "deadbeef", nil)
		if err == nil {
			t.Fatal("expected cancel error, got nil")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected error wrapping context.Canceled, got: %v", err)
		}
		if strings.Contains(err.Error(), "shutdown in progress") {
			t.Fatalf("must not report shutdown in progress for canceled caller context, got: %v", err)
		}
	})

	t.Run("actual_shutdown_with_live_context_reports_shutdown", func(t *testing.T) {
		GlobalShutdownCoordinator = &stubShutdownCoordinator{initiated: true}
		q := NewListingIndexWriteQueue()
		q.SkipShutdownCoordinatorCheck.Store(false)

		_, err := q.EnqueueUpdateContext(pkgctx.NewSystemContext(), "goal", "GOAL-001", "deadbeef", nil)
		if err == nil {
			t.Fatal("expected shutdown error, got nil")
		}
		if !strings.Contains(err.Error(), ConstStreamShutdownInProgressCannotEnqueueIndexUpdate) {
			t.Fatalf("expected %q, got: %v", ConstStreamShutdownInProgressCannotEnqueueIndexUpdate, err)
		}
	})
}
