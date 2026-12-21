package overseer

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReleaseCoverageExtraRecycleProjectDaemons(t *testing.T) {
	ctx := context.Background()
	if _, err := RecycleProjectDaemons(ctx, RecycleOptions{ProjectRoot: "  "}); err == nil || !strings.Contains(err.Error(), "project root is required") {
		t.Fatalf("missing project root error = %v", err)
	}

	root := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	stopped := 0
	result, err := RecycleProjectDaemons(ctx, RecycleOptions{
		ProjectRoot: root,
		BinaryPath:  executable,
		StopOnly:    true,
		GracePeriod: 20 * time.Millisecond,
		StopPID: func(context.Context, int, time.Duration) error {
			stopped++
			return nil
		},
	})
	if err != nil {
		t.Fatalf("stop-only recycle: %v", err)
	}
	if result.OverseerStarted || result.ProjectRoot == "" || result.MCPReconnectNote != MCPReconnectGuidance {
		t.Fatalf("stop-only result = %+v", result)
	}
	if result.Binary.Path == "" {
		t.Fatal("binary fingerprint has no path")
	}
	if stopped != 0 {
		t.Fatalf("stop callback ran %d times without active daemons", stopped)
	}

	started := false
	result, err = RecycleProjectDaemons(ctx, RecycleOptions{
		ProjectRoot:  root,
		BinaryPath:   executable,
		StartTimeout: 20 * time.Millisecond,
		StartOverseer: func(_ context.Context, projectRoot, binaryPath string) (int, error) {
			started = true
			if projectRoot == "" || binaryPath == "" {
				return 0, errors.New("missing start arguments")
			}
			return 4242, nil
		},
	})
	if err != nil || !started || !result.OverseerStarted || result.OverseerPID != 4242 {
		t.Fatalf("recycle with custom starter = %+v, started %v, err %v", result, started, err)
	}

	_, err = RecycleProjectDaemons(ctx, RecycleOptions{
		ProjectRoot: root,
		BinaryPath:  executable,
		StartOverseer: func(context.Context, string, string) (int, error) {
			return 0, errors.New("spawn failed")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "start overseer") {
		t.Fatalf("starter failure error = %v", err)
	}

	if !containsString([]string{"overseer", "scheduler"}, "scheduler") || containsString(nil, "overseer") {
		t.Fatal("containsString returned the wrong result")
	}
	if !waitForDaemonLockRelease(ctx, root, "overseer", 20*time.Millisecond) {
		t.Fatal("missing daemon lock was reported as held")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_ = waitForDaemonLockRelease(cancelled, root, "scheduler", time.Second)
}
