package golang

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWorktreeBuildCheck_SafetyGuardsAndConcurrentIsolation(t *testing.T) {
	t.Parallel()

	var chk WorktreeBuildCheck

	if err := chk.Verify(context.Background(), "   "); err != nil {
		t.Fatalf("expected nil for blank worktreeRoot, got %v", err)
	}

	root := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(root, "go.mod"), []byte("module example.com/wtcheck\n\ngo 1.24\n")); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	cmdPath := filepath.Join(root, "cmd", brand.CanonicalExecutableToken)
	if err := fileutil.EnsureDir(cmdPath); err != nil {
		t.Fatalf("mkdir cmd: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(cmdPath, "main.go"), []byte("package main\nfunc main() {}\n")); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := chk.Verify(cancelledCtx, root); err == nil {
		t.Fatalf("expected error for cancelled context")
	}

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("worktree-build-safety-test", "concurrent build verification").StartSimple(func() {
			defer wg.Done()
			errs <- chk.Verify(context.Background(), root)
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Verify failed: %v", err)
		}
	}
}
