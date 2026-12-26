//go:build darwin || linux

package tui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func closeTestFile(t *testing.T, f *os.File) {
	t.Helper()
	if f == nil {
		return
	}
	if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		t.Errorf("close file %s: %v", f.Name(), err)
	}
}

func swapTestStdio(t *testing.T, in, out *os.File) {
	t.Helper()
	origIn := os.Stdin
	origOut := os.Stdout
	os.Stdin = in
	os.Stdout = out
	t.Cleanup(func() {
		os.Stdin = origIn
		os.Stdout = origOut
	})
}

type ptyOutputCapture struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	notify chan struct{}
}

func (c *ptyOutputCapture) append(p []byte) {
	c.mu.Lock()
	c.buf.Write(p)
	c.mu.Unlock()
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

func (c *ptyOutputCapture) snapshotLen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Len()
}

func (c *ptyOutputCapture) waitUntil(t *testing.T, desc string, pred func(data []byte) bool) {
	t.Helper()
	deadlineCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		c.mu.Lock()
		matched := pred(c.buf.Bytes())
		c.mu.Unlock()
		if matched {
			return
		}
		select {
		case <-c.notify:
		case <-deadlineCtx.Done():
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
}

func startMasterDrain(t *testing.T, master *os.File) (*ptyOutputCapture, func()) {
	t.Helper()
	capOut := &ptyOutputCapture{notify: make(chan struct{}, 1)}
	var wg sync.WaitGroup
	wg.Add(1)
	goroutinelabels.NewGoroutine("tui_test_pty_drain", "draining test PTY master output").
		StartSimple(func() {
			defer wg.Done()
			buf := make([]byte, 4096)
			for {
				n, err := master.Read(buf)
				if n > 0 {
					capOut.append(buf[:n])
				}
				if err != nil {
					if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
						return
					}
					return
				}
			}
		})
	return capOut, func() {
		wg.Wait()
		closeTestFile(t, master)
	}
}

func wakeBlockedSlaveReader(master *os.File) {
	if master == nil {
		return
	}
	if _, err := master.Write([]byte{'\n'}); err != nil && !errors.Is(err, os.ErrClosed) {
		return
	}
}

func waitForDone(t *testing.T, doneCh <-chan error, desc string) error {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case err := <-doneCh:
		return err
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", desc)
		return nil
	}
}

func TestSetupRawTerminal_PTYSuccessRestoreAndStdoutError(t *testing.T) {
	master, slave := openTestPTY(t, 100, 30)
	_, stopDrain := startMasterDrain(t, master)
	t.Cleanup(stopDrain)
	t.Cleanup(func() { closeTestFile(t, slave) })

	swapTestStdio(t, slave, slave)
	restore, err := SetupRawTerminal(int(slave.Fd()))
	if err != nil {
		t.Fatalf("SetupRawTerminal on PTY failed: %v", err)
	}
	restore()

	restoreAfterClose, err := SetupRawTerminal(int(slave.Fd()))
	if err != nil {
		t.Fatalf("second SetupRawTerminal on PTY failed: %v", err)
	}
	closeTestFile(t, slave)
	restoreAfterClose()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("create pipe: %v", err)
	}
	closeTestFile(t, r)
	closeTestFile(t, w)
	os.Stdout = w
	writeStdoutString("ignored write error")
}

func startPTYRunTUI(t *testing.T, ctx context.Context, goroutineName, goroutineDesc string) (*os.File, *ptyOutputCapture, <-chan error) {
	t.Helper()
	master, slave := openTestPTY(t, 90, 28)
	swapTestStdio(t, slave, slave)
	capOut, stopDrain := startMasterDrain(t, master)

	runCtx, runCancel := context.WithCancel(ctx)
	root := t.TempDir()
	sp := newMapBackedStorage(nil, nil, 0)
	sec := pkgctx.NewSystemSecurityContext()

	doneCh := make(chan error, 1)
	exited := make(chan struct{})
	goroutinelabels.NewGoroutine(goroutineName, goroutineDesc).
		StartSimple(func() {
			defer close(exited)
			doneCh <- RunTUIWithPorts(runCtx, root, "state", sp, sec, DataPorts{})
		})

	t.Cleanup(stopDrain)
	t.Cleanup(func() {
		closeTestFile(t, slave)
		wakeBlockedSlaveReader(master)
	})
	t.Cleanup(func() {
		runCancel()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-exited:
		case <-timer.C:
			t.Errorf("timed out waiting for RunTUIWithPorts goroutine shutdown")
		}
	})
	return master, capOut, doneCh
}

func TestRunTUIWithPorts_PTYEventLoopKeysResizeAndCancel(t *testing.T) {
	master, capOut, doneCh := startPTYRunTUI(t, context.Background(), "tui_test_runner", "running interactive TUI loop in PTY test")

	capOut.waitUntil(t, "initial PTY screen render", func(data []byte) bool {
		return bytes.Contains(data, []byte(AnsiClearToBottom))
	})
	afterInitial := capOut.snapshotLen()

	setTestPTYSize(t, master, 110, 34)
	if _, err := master.Write([]byte("2")); err != nil {
		t.Fatalf("write tab switch key: %v", err)
	}
	capOut.waitUntil(t, "post-tab-switch and resize PTY frame", func(data []byte) bool {
		if len(data) <= afterInitial {
			return false
		}
		tail := data[afterInitial:]
		return bytes.Contains(tail, []byte(AnsiClearScreen)) && bytes.Contains(tail, []byte(AnsiClearToBottom))
	})

	if _, err := master.Write([]byte("q")); err != nil {
		t.Fatalf("write quit key: %v", err)
	}

	if err := waitForDone(t, doneCh, "interactive TUI exit"); err != nil {
		t.Fatalf("RunTUIWithPorts interactive exit error: %v", err)
	}
}

func TestRunTUIWithPorts_PTYContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, capOut, doneCh := startPTYRunTUI(t, ctx, "tui_test_cancel_runner", "running TUI loop for context cancel test")

	capOut.waitUntil(t, "initial PTY frame before cancel", func(data []byte) bool {
		return bytes.Contains(data, []byte(AnsiClearToBottom))
	})
	cancel()

	if err := waitForDone(t, doneCh, "TUI context cancel exit"); err != nil {
		t.Fatalf("RunTUIWithPorts cancel error: %v", err)
	}
}
