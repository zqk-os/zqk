package projecttemp

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunIsolatedRootStrip_RetriesTransientDirectoryNotEmpty(t *testing.T) {
	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	procDir := filepath.Join(zqkDir, "process")
	if err := fileutil.MkdirAll(procDir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(procDir, "seed.yaml"), []byte("seed: true\n"), 0o600); err != nil {
		t.Fatalf("write seed: %v", err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	goroutinelabels.NewGoroutine("projecttemp-retry-test", "simulate concurrent writer").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 6; i++ {
			select {
			case <-stop:
				return
			default:
				if err := fileutil.MkdirAll(procDir, 0o750); err != nil {
					continue
				}
				if err := fileutil.WriteFile(filepath.Join(procDir, "late.yaml"), []byte("late: true\n"), 0o600); err != nil {
					continue
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	})

	err := RunIsolatedRootStrip(root)
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatalf("RunIsolatedRootStrip: %v", err)
	}
	if _, err := os.Stat(zqkDir); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed, got err=%v", zqkDir, err)
	}
}
