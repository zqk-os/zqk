package accumulator

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestTier0WALTeardown_ThreeFoldProof verifies deterministic WAL subscriber
// teardown across rapid start-cancel-wait-close cycles and negative boundaries.
func TestTier0WALTeardown_ThreeFoldProof(t *testing.T) {
	t.Run("static_floor_waitable_contract", func(t *testing.T) {
		var _ WaitableWALSubscriber = (*Engine[SamplePayload])(nil)
	})

	t.Run("operational_rapid_start_cancel_close_cycles", func(t *testing.T) {
		const cycles = 10
		for i := 0; i < cycles; i++ {
			tempDir := t.TempDir()
			eng, err := NewEngine[SamplePayload](AccumulatorSpec{
				Name:         "teardown_audit_stress",
				ProjectRoot:  tempDir,
				PollInterval: 5 * time.Millisecond,
			}, NewMockAccumulator("teardown_audit_stress"))
			if err != nil {
				t.Fatalf("cycle %d: NewEngine failed: %v", i, err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			eng.StartBackgroundWALSubscriber(ctx, nil)
			cancel()
			eng.WaitBackgroundWALSubscribers()

			if err := lifecycle.CloseLifecycleWAL(tempDir); err != nil {
				t.Fatalf("cycle %d: CloseLifecycleWAL(%s) failed: %v", i, tempDir, err)
			}
			// Idempotent second wait and close must succeed cleanly.
			eng.WaitBackgroundWALSubscribers()
			if err := lifecycle.CloseLifecycleWAL(tempDir); err != nil {
				t.Fatalf("cycle %d: second CloseLifecycleWAL(%s) failed: %v", i, tempDir, err)
			}
		}
	})

	t.Run("negative_adversarial_nil_and_precanceled_boundaries", func(t *testing.T) {
		tempDir := t.TempDir()
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		var wg sync.WaitGroup
		invoked := false
		StartTrackedWALSubscriber(canceledCtx, &wg, "neg-canceled", "should not run", func() {
			invoked = true
		})
		StartTrackedWALSubscriber(context.Background(), &wg, "neg-nil-fn", "nil fn guard", nil)
		StartTrackedWALSubscriber(nil, &wg, "neg-nil-ctx", "nil ctx guard", func() { //nolint:staticcheck // intentional nil-context negative boundary proof
			invoked = true
		})
		wg.Wait()
		if invoked {
			t.Fatal("expected StartTrackedWALSubscriber not to invoke fn for canceled or nil contexts")
		}

		if subs := StartAllSubscribers(canceledCtx, tempDir); subs != nil {
			t.Fatalf("expected nil subscribers for pre-canceled ctx, got %d", len(subs))
		}
		if subs := StartAllSubscribers(context.Background(), ""); subs != nil {
			t.Fatalf("expected nil subscribers for empty projectRoot, got %d", len(subs))
		}
		WaitAllSubscribers(nil)
		WaitAllSubscribers([]WALSubscriber{nil})

		walDir := filepath.Join(tempDir, paths.ProjectDataDir, "wal")
		if _, err := fileutil.Stat(walDir); err == nil {
			t.Fatalf("expected zero WAL files created on pre-canceled boundary, found %s", walDir)
		}
	})
}
