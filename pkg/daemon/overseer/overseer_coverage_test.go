package overseer

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestBoundedTailBuffer_WriteAndTailSummary(t *testing.T) {
	t.Run("nil buffer returns empty summary", func(t *testing.T) {
		var b *boundedTailBuffer
		if got := b.TailSummary(64); got != "" {
			t.Fatalf("expected empty summary for nil buffer, got %q", got)
		}
	})

	t.Run("non-positive max defaults to defaultStderrTailBytes", func(t *testing.T) {
		b := newBoundedTailBuffer(0)
		if b.max != defaultStderrTailBytes {
			t.Fatalf("expected default max %d, got %d", defaultStderrTailBytes, b.max)
		}
		if got := b.TailSummary(0); got != "" {
			t.Fatalf("expected empty summary on fresh buffer, got %q", got)
		}
	})

	t.Run("write larger than max keeps trailing bytes", func(t *testing.T) {
		b := newBoundedTailBuffer(10)
		n, err := b.Write([]byte("0123456789abcdef"))
		if err != nil || n != 16 {
			t.Fatalf("Write returned (%d, %v), want (16, nil)", n, err)
		}
		if got := b.TailSummary(64); got != "6789abcdef" {
			t.Fatalf("got %q, want %q", got, "6789abcdef")
		}
	})

	t.Run("incremental overflow drops oldest bytes and normalizes CRLF", func(t *testing.T) {
		b := newBoundedTailBuffer(24)
		_, _ = b.Write([]byte("first line\r\n"))
		_, _ = b.Write([]byte("second line\r\n"))
		_, _ = b.Write([]byte("final error\r\n   \r\n"))
		if got := b.TailSummary(64); got != "final error" {
			t.Fatalf("got %q, want %q", got, "final error")
		}
	})

	t.Run("truncates long line to maxChars with ellipsis", func(t *testing.T) {
		b := newBoundedTailBuffer(128)
		_, _ = b.Write([]byte("error: something went terribly wrong during startup"))
		got := b.TailSummary(15)
		if got != "error: somet..." {
			t.Fatalf("got %q, want %q", got, "error: somet...")
		}
	})
}

func TestFormatResourceBytes_AllUnits(t *testing.T) {
	cases := []struct {
		input uint64
		want  string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{bytesPerKiB, "1.0 KiB"},
		{5 * bytesPerMiB, "5.0 MiB"},
		{2 * bytesPerGiB, "2.00 GiB"},
	}
	for _, tc := range cases {
		if got := strutil.FormatBytesIECUpToGiB(tc.input); got != tc.want {
			t.Errorf("FormatBytesIECUpToGiB(%d) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestDefaultProcessInspector_SelfAndInvalidPIDs(t *testing.T) {
	var nilInspector *DefaultProcessInspector
	if got := nilInspector.timeout(); got != defaultInspectorTimeout {
		t.Fatalf("nil inspector timeout = %v, want %v", got, defaultInspectorTimeout)
	}

	insp := NewDefaultProcessInspector()
	if insp.timeout() != defaultInspectorTimeout {
		t.Fatalf("default inspector timeout = %v, want %v", insp.timeout(), defaultInspectorTimeout)
	}

	// Non-positive PIDs degrade gracefully without error.
	for _, pid := range []int{0, -1, -99999} {
		m, err := insp.InspectProcess(context.Background(), pid)
		if err != nil {
			t.Fatalf("InspectProcess(%d) unexpected err: %v", pid, err)
		}
		if m.RSSBytes != 0 || m.OpenFDs != 0 || m.ChildProcessCount != 0 {
			t.Fatalf("InspectProcess(%d) expected zero metrics, got %+v", pid, m)
		}
	}

	// Nil context falls back to background timeout cleanly.
	ctx, cancel := insp.withTimeout(context.TODO())
	defer cancel()
	if _, ok := ctx.Deadline(); !ok {
		t.Fatal("expected withTimeout to set a deadline")
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Live inspection of our own test process must succeed and report positive RSS.
	m, err := insp.InspectProcess(context.Background(), os.Getpid())
	if err != nil {
		t.Fatalf("InspectProcess(self) unexpected err: %v", err)
	}
	if m.RSSBytes == 0 {
		t.Fatalf("expected positive RSSBytes for self PID %d, got 0", os.Getpid())
	}

	// Host .test process counter must succeed with non-negative count.
	cnt, err := insp.CountTestProcesses(context.Background())
	if err != nil {
		t.Fatalf("CountTestProcesses unexpected err: %v", err)
	}
	if cnt < 0 {
		t.Fatalf("expected non-negative test process count, got %d", cnt)
	}
}

func TestFormatUnsupervisedStateAndRegistrySave(t *testing.T) {
	if got := FormatUnsupervisedState(0); got != ActualStateRunningUnsupervised {
		t.Fatalf("FormatUnsupervisedState(0) = %q, want %q", got, ActualStateRunningUnsupervised)
	}
	if got := FormatUnsupervisedState(4242); !strings.Contains(string(got), "pid=4242") {
		t.Fatalf("FormatUnsupervisedState(4242) = %q, want pid=4242", got)
	}

	dir := t.TempDir()
	regPath := filepath.Join(dir, "registry.json")
	reg := NewRegistry(regPath)
	if err := reg.Save(); err != nil {
		t.Fatalf("Registry.Save: %v", err)
	}
}

func TestIPCServer_ExecuteRequest_ValidationAndErrorPaths(t *testing.T) {
	dir := t.TempDir()
	reg := NewRegistry(filepath.Join(dir, "registry.json"))
	pgm, err := NewProcessGroupManager(false)
	if err != nil {
		t.Fatalf("NewProcessGroupManager: %v", err)
	}
	sup := NewSupervisor(dir, reg, pgm)
	srv := NewIPCServer(filepath.Join(dir, "overseer.sock"), sup)

	// status all succeeds with empty or default list
	if resp := srv.executeRequest(IPCRequest{Action: "status"}); !resp.Success {
		t.Fatalf("status all failed: %+v", resp)
	}

	// status unknown target fails
	if resp := srv.executeRequest(IPCRequest{Action: "status", Target: "nonexistent-daemon"}); resp.Success {
		t.Fatalf("expected error for unknown status target, got %+v", resp)
	}

	// start/enable/stop/disable validation
	for _, action := range []string{"start", "enable", "stop", "disable"} {
		if resp := srv.executeRequest(IPCRequest{Action: action}); resp.Success || !strings.Contains(resp.Error, "missing target") {
			t.Fatalf("%s with empty target: got %+v", action, resp)
		}
		if resp := srv.executeRequest(IPCRequest{Action: action, Target: "ghost"}); resp.Success || !strings.Contains(resp.Error, "unknown daemon") {
			t.Fatalf("%s with unknown target: got %+v", action, resp)
		}
	}

	// restart unknown target
	if resp := srv.executeRequest(IPCRequest{Action: "restart", Target: "ghost"}); resp.Success || !strings.Contains(resp.Error, "unknown daemon") {
		t.Fatalf("restart with unknown target: got %+v", resp)
	}

	// add validation
	if resp := srv.executeRequest(IPCRequest{Action: "add"}); resp.Success || !strings.Contains(resp.Error, "missing daemon specification") {
		t.Fatalf("add with nil spec: got %+v", resp)
	}
	if resp := srv.executeRequest(IPCRequest{Action: "add", Spec: &DaemonSpec{}}); resp.Success || !strings.Contains(resp.Error, "missing daemon specification") {
		t.Fatalf("add with empty name: got %+v", resp)
	}

	// remove validation
	if resp := srv.executeRequest(IPCRequest{Action: "remove"}); resp.Success || !strings.Contains(resp.Error, "missing target") {
		t.Fatalf("remove with empty target: got %+v", resp)
	}

	// unknown action
	if resp := srv.executeRequest(IPCRequest{Action: "bogus-action"}); resp.Success {
		t.Fatalf("expected error for unknown action, got %+v", resp)
	}

	// shutdown invokes registered callback asynchronously
	done := make(chan struct{}, 1)
	srv.mu.Lock()
	srv.onShutdown = func() {
		done <- struct{}{}
	}
	srv.mu.Unlock()
	if resp := srv.executeRequest(IPCRequest{Action: "shutdown"}); !resp.Success {
		t.Fatalf("shutdown failed: %+v", resp)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for shutdown callback")
	}
}
