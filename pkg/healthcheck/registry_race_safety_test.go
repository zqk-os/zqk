package healthcheck

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubOKMonitor struct{ id string }

func (m stubOKMonitor) ID() string          { return m.id }
func (m stubOKMonitor) Name() string        { return m.id }
func (m stubOKMonitor) Description() string { return "stub" }
func (m stubOKMonitor) Run(_ context.Context, _ string) (*Result, error) {
	return &Result{Status: statusOK, Summary: "ok"}, nil
}

func TestDefaultRegistryImpl_ConcurrentBindAndRunRaceFree(t *testing.T) {
	t.Parallel()

	rootA := t.TempDir()
	rootB := t.TempDir()
	reg := NewRegistry(rootA)
	reg.Register(stubOKMonitor{id: "stub-1"})

	errCh := make(chan error, 80)
	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("healthcheck_bind_worker", "rebind project root").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			target := rootA
			if i%2 != 0 {
				target = rootB
			}
			if err := reg.BindProjectRoot(target); err != nil {
				errCh <- err
			}
		}
	})
	goroutinelabels.NewGoroutine("healthcheck_run_worker", "run monitor concurrently").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			res, err := reg.Run(context.Background(), "", "stub-1")
			if err != nil {
				errCh <- err
				continue
			}
			if res == nil || res.Status != statusOK {
				errCh <- errors.New("unexpected monitor result during concurrent run")
			}
		}
	})
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent bind/run error: %v", err)
	}
}

func TestDefaultRegistryImpl_SetEnabledRollsBackOnSaveFailure(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	blocker := filepath.Join(root, ".zqk")
	if err := fileutil.WriteFile(blocker, []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	reg := NewRegistry(root)
	reg.Register(stubOKMonitor{id: "stub-rollback"})
	if !reg.IsEnabled("stub-rollback") {
		t.Fatal("expected monitor enabled by default")
	}
	if err := reg.SetEnabled("stub-rollback", false); err == nil {
		t.Fatal("expected SetEnabled to fail when .zqk is a regular file")
	}
	if !reg.IsEnabled("stub-rollback") {
		t.Fatal("expected SetEnabled to roll back to enabled=true on save failure")
	}
}
