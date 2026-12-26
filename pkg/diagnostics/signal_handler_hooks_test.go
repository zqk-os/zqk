//go:build !windows

package diagnostics

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runSignalHandlerCase(t *testing.T, root, prefix string, wantErr bool) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	captureCh := make(chan error, 1)
	exitCh := make(chan struct{}, 1)

	setupSignalHandlerWithHooks(
		ctx,
		root,
		prefix,
		func(err error) {
			select {
			case captureCh <- err:
			default:
			}
		},
		func() {
			select {
			case exitCh <- struct{}{}:
			default:
			}
		},
	)

	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		cancel()
		t.Fatalf("send SIGUSR1: %v", err)
	}

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()

	select {
	case err := <-captureCh:
		if wantErr && err == nil {
			cancel()
			t.Fatal("expected capture error, got nil")
		}
		if !wantErr && err != nil {
			cancel()
			t.Fatalf("expected clean capture, got error: %v", err)
		}
	case <-timer.C:
		cancel()
		t.Fatal("timed out waiting for SIGUSR1 diagnostics capture")
	}

	cancel()
	exitTimer := time.NewTimer(3 * time.Second)
	defer exitTimer.Stop()
	select {
	case <-exitCh:
	case <-exitTimer.C:
		t.Fatal("timed out waiting for signal handler exit hook")
	}
}

func TestSetupSignalHandlerWithHooks_SuccessFailureAndBudget(t *testing.T) {
	prevBudget := goroutinelabels.DefaultBudget()
	goroutinelabels.SetDefaultBudget(goroutinelabels.NewBudget(goroutinelabels.BudgetConfig{MaxTotal: 32}))
	t.Cleanup(func() {
		goroutinelabels.SetDefaultBudget(prevBudget)
	})

	successRoot := t.TempDir()
	runSignalHandlerCase(t, successRoot, "hook_ok", false)

	targetDir := filepath.Join(successRoot, paths.ProjectDataDir, diagnosticsSubdir, "hook_ok")
	entries, err := fileutil.ReadDir(targetDir)
	if err != nil {
		t.Fatalf("read diagnostics output dir: %v", err)
	}
	if len(entries) < 5 {
		t.Fatalf("expected at least 5 captured diagnostic files, got %d", len(entries))
	}

	blockedRoot := t.TempDir()
	blocker := filepath.Join(blockedRoot, paths.ProjectDataDir)
	if err := fileutil.WriteFile(blocker, []byte("file-blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	runSignalHandlerCase(t, blockedRoot, "hook_err", true)

	origCapture := captureDiagnosticsFn
	t.Cleanup(func() {
		captureDiagnosticsFn = origCapture
	})
	captureDiagnosticsFn = func(string, string) error {
		panic("simulated capture panic")
	}
	runSignalHandlerCase(t, t.TempDir(), "hook_panic", false)
}
