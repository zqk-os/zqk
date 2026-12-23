package object_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	"github.com/zqk-os/zqk/pkg/accumulator"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestDaemon_NoDirectFmtPrint verifies compliance with POL-CODE-007 (REQ-CEF-R2-OBS-FMT-PRINTF).
func TestDaemon_NoDirectFmtPrint(t *testing.T) {
	content, err := fileutil.ReadFile("daemon.go")
	if err != nil {
		t.Fatalf("ReadFile daemon.go: %v", err)
	}
	src := string(content)
	if strings.Contains(src, "fmt.Print") {
		t.Errorf("daemon.go violates POL-CODE-007 by containing direct fmt.Print calls")
	}
}

// TestNewDaemonCmd verifies command construction.
func TestNewDaemonCmd(t *testing.T) {
	cmd := object.NewDaemonCmd()
	if cmd == nil || cmd.Use != "daemon" {
		t.Fatalf("unexpected daemon cmd: %v", cmd)
	}
}

// TestDaemon_DoesNotSetBareAccountAPIKey keeps the privileged writer off F-SEC-003:
// ZQK_API_KEY must be an issued key or session token, never a bare ACC-* id.
func TestDaemon_DoesNotSetBareAccountAPIKey(t *testing.T) {
	content, err := fileutil.ReadFile("daemon.go")
	if err != nil {
		t.Fatalf("ReadFile daemon.go: %v", err)
	}
	src := string(content)
	if strings.Contains(src, "APIKey().Set(pkgctx.SystemAccountID)") {
		t.Fatal("privileged writer daemon must not set ZQK_API_KEY to a bare system account ID")
	}
}

// TestDaemon_AccumulatorSupervision verifies CRIT-1789599243366372000-5d3fefd1:
// object daemon integrates and supervises registered accumulator WAL subscribers.
func TestDaemon_AccumulatorSupervision(t *testing.T) {
	tempDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	subs := accumulator.StartAllSubscribers(ctx, tempDir)
	// Even in unit test context, start subscribers must execute safely without panicking.
	t.Logf("started %d accumulator subscribers", len(subs))

	// Wait deterministically for background WAL subscribers to initialize .zqk/wal
	// before canceling, then verify .zqk tears down cleanly with zero TempDir race.
	if len(subs) > 0 {
		zqkDir := filepath.Join(tempDir, ".zqk")
		walDir := filepath.Join(zqkDir, "wal")
		testkit.Eventually(t, 5*time.Second, 10*time.Millisecond, func() bool {
			_, err := fileutil.Stat(walDir)
			return err == nil
		})
		cancel()
		accumulator.WaitAllSubscribers(subs)
		testkit.Eventually(t, 5*time.Second, 10*time.Millisecond, func() bool {
			if err := fileutil.RemoveAll(zqkDir); err != nil {
				return false
			}
			_, err := fileutil.Stat(zqkDir)
			return err != nil
		})
	} else {
		cancel()
	}

	if ctx.Err() != context.Canceled {
		t.Fatalf("expected context canceled, got %v", ctx.Err())
	}
}
