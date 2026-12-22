package system

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// waitUntilProjectCacheBgScheduled blocks until triggerBackgroundObjectIDCacheBuild has registered
// background state for root, or until deadline. When [DefaultBudget] is non-nil, Inc runs inside
// the worker goroutine; [WaitProjectCacheBackgroundWork] returns immediately if no state exists yet,
// which races the test that expects idle callbacks (flake under load).
func waitUntilProjectCacheBgScheduled(t *testing.T, root string) {
	t.Helper()
	root = ProjectRootOrResolveDot(root)
	require.Eventually(t, func() bool {
		return projectCacheBgHas(root)
	}, 10*time.Second, 2*time.Millisecond, "timed out waiting for background cache state for %q", root)
}

func TestWaitProjectCacheBackgroundWork_NoWorkIsImmediate(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := WaitProjectCacheBackgroundWork(ctx, root); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork: %v", err)
	}
}

func TestWaitProjectCacheBackgroundWork_JoinsBackgroundObjectIDBuild(t *testing.T) {
	root := ProjectRootOrResolveDot(t.TempDir())
	TriggerBackgroundObjectIDCacheBuild(root)
	waitUntilProjectCacheBgScheduled(t, root)
	if err := WaitProjectCacheBackgroundWork(context.Background(), root); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork: %v", err)
	}
}

func TestRegisterCacheSidecarsIdleCallback_FiresWhenBackgroundCompletes(t *testing.T) {
	root := ProjectRootOrResolveDot(t.TempDir())
	sawRootCh := make(chan string, 1)
	remove := RegisterCacheSidecarsIdleCallback(func(projectRoot string) {
		if projectRoot == root {
			select {
			case sawRootCh <- projectRoot:
			default:
			}
		}
	})
	defer remove()

	TriggerBackgroundObjectIDCacheBuild(root)
	waitUntilProjectCacheBgScheduled(t, root)
	if err := WaitProjectCacheBackgroundWork(context.Background(), root); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork: %v", err)
	}
	// Idle callbacks run after unlock (see notifyCacheSidecarsIdle after projectCacheBgDec*);
	// wait deterministically via channel delivery instead of polling with sleeps.
	select {
	case got := <-sawRootCh:
		if got != root {
			t.Fatalf("idle callback projectRoot: got %q want %q", got, root)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for idle callback for projectRoot %q", root)
	}
}
