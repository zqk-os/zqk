// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package ux

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/briandowns/spinner"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"golang.org/x/term"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func closePTYFile(t *testing.T, f *os.File) {
	t.Helper()
	if err := f.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		t.Errorf("close PTY file: %v", err)
	}
}

// openTestPTY allocates a real pseudo-terminal master/slave pair on Darwin and Linux
// so briandowns/spinner and term.IsTerminal observe an actual TTY file descriptor.
func openTestPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()

	master, err := fileutil.OpenFile("/dev/ptmx", fileutil.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}

	slavePath, err := resolvePTYSlavePath(master.Fd())
	if err != nil {
		closePTYFile(t, master)
		t.Fatalf("resolve PTY slave path: %v", err)
	}

	slave, err := fileutil.OpenFile(slavePath, fileutil.O_RDWR, 0)
	if err != nil {
		closePTYFile(t, master)
		t.Fatalf("open PTY slave %s: %v", slavePath, err)
	}

	t.Cleanup(func() {
		closePTYFile(t, slave)
		closePTYFile(t, master)
	})

	if !term.IsTerminal(int(slave.Fd())) {
		t.Fatalf("expected PTY slave %s to report term.IsTerminal=true", slavePath)
	}
	return master, slave
}

func resolvePTYSlavePath(masterFd uintptr) (string, error) {
	switch runtime.GOOS {
	case "darwin":
		const (
			tiocPTYGrant = 0x20007454
			tiocPTYUnlk  = 0x20007452
			tiocPTYGName = 0x40807453
		)
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, masterFd, tiocPTYGrant, 0); errno != 0 {
			return "", errno
		}
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, masterFd, tiocPTYUnlk, 0); errno != 0 {
			return "", errno
		}
		var nameBuf [128]byte
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, masterFd, tiocPTYGName, uintptr(unsafe.Pointer(&nameBuf[0]))); errno != 0 {
			return "", errno
		}
		end := bytes.IndexByte(nameBuf[:], 0)
		if end <= 0 {
			return "", errors.New("empty darwin pty slave name")
		}
		return string(nameBuf[:end]), nil
	case "linux":
		const (
			tiocSPTLck = 0x40045431
			tiocGPTN   = 0x80045430
		)
		var unlock int32
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, masterFd, tiocSPTLck, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
			return "", errno
		}
		var ptn uint32
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, masterFd, tiocGPTN, uintptr(unsafe.Pointer(&ptn))); errno != 0 {
			return "", errno
		}
		return fmt.Sprintf("/dev/pts/%d", ptn), nil
	default:
		return "", fmt.Errorf("unsupported GOOS %q for PTY helper", runtime.GOOS)
	}
}

func saveAndRestoreUXState(t *testing.T) {
	t.Helper()
	uxMu.Lock()
	origTTY := isTTY
	origSuppressed := suppressed
	origSpinner := globalSpinner
	uxMu.Unlock()

	t.Cleanup(func() {
		uxMu.Lock()
		if globalSpinner != nil && globalSpinner.Active() {
			globalSpinner.Stop()
		}
		isTTY = origTTY
		suppressed = origSuppressed
		globalSpinner = origSpinner
		uxMu.Unlock()
	})
}

func newPTYBackedSpinner(slave *os.File, out *syncBuffer) *spinner.Spinner {
	s := spinner.New(spinner.CharSets[14], 50*time.Millisecond, spinner.WithWriterFile(slave))
	s.Lock()
	s.Writer = out
	s.Unlock()
	return s
}

func TestDetermineIsTTY_EnvBoundaries(t *testing.T) {
	t.Setenv("CI", "1")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("ZQK_NON_INTERACTIVE", "")
	if determineIsTTY() {
		t.Fatal("expected determineIsTTY=false when CI is set")
	}

	t.Setenv("CI", "")
	t.Setenv("TERM", "dumb")
	if determineIsTTY() {
		t.Fatal("expected determineIsTTY=false when TERM=dumb")
	}

	t.Setenv("TERM", "xterm-256color")
	t.Setenv("ZQK_NON_INTERACTIVE", "1")
	if determineIsTTY() {
		t.Fatal("expected determineIsTTY=false when ZQK_NON_INTERACTIVE=1")
	}

	// Clearing all env guards reaches the underlying term.IsTerminal(os.Stdout.Fd()) check.
	t.Setenv("ZQK_NON_INTERACTIVE", "")
	want := term.IsTerminal(int(os.Stdout.Fd()))
	if got := determineIsTTY(); got != want {
		t.Fatalf("determineIsTTY() = %v, want %v", got, want)
	}
}

func TestWriteClearLine_SuccessAndErrorBoundary(t *testing.T) {
	var buf bytes.Buffer
	writeClearLine(&buf)
	if got := buf.String(); got != "\r\033[K" {
		t.Fatalf("writeClearLine wrote %q, want %q", got, "\r\033[K")
	}

	// Error path must log swallowed error without panicking.
	writeClearLine(failingWriter{err: errors.New("broken pipe")})
}

func TestClearLineIfInteractive_RealTTYAndGuards(t *testing.T) {
	saveAndRestoreUXState(t)
	master, slave := openTestPTY(t)

	SetSuppressed(false)
	SetInteractive(true)

	ClearLineIfInteractive(slave)

	buf := make([]byte, 32)
	n, err := master.Read(buf)
	if err != nil {
		t.Fatalf("read ANSI clear sequence from PTY master: %v", err)
	}
	if got := string(buf[:n]); !strings.Contains(got, "\033[K") {
		t.Fatalf("expected ANSI clear-to-EOL escape on PTY, got %q", got)
	}
}

func TestActiveSpinner_StopSuccessFailClearAndSuppress(t *testing.T) {
	saveAndRestoreUXState(t)
	_, slave := openTestPTY(t)

	out := &syncBuffer{}
	uxMu.Lock()
	globalSpinner = newPTYBackedSpinner(slave, out)
	uxMu.Unlock()

	SetSuppressed(false)
	SetInteractive(true)

	// 1. Active spinner -> StopSpinner(true, ...) emits success marker.
	StartSpinner("checking success")
	if !globalSpinner.Active() {
		t.Fatal("expected PTY-backed spinner to be active after StartSpinner")
	}
	StopSpinner(true, "all checks passed")
	if globalSpinner.Active() {
		t.Fatal("expected spinner inactive after StopSpinner(true)")
	}
	if !strings.Contains(out.String(), "all checks passed") {
		t.Fatalf("expected success message in spinner output, got %q", out.String())
	}

	// 2. Active spinner -> StopSpinner(false, ...) emits failure marker.
	StartSpinner("checking failure")
	if !globalSpinner.Active() {
		t.Fatal("expected PTY-backed spinner to be active for failure test")
	}
	StopSpinner(false, "check failed")
	if !strings.Contains(out.String(), "check failed") {
		t.Fatalf("expected failure message in spinner output, got %q", out.String())
	}

	// 3. Active spinner -> ClearSpinner stops and clears line.
	StartSpinner("checking clear")
	if !globalSpinner.Active() {
		t.Fatal("expected PTY-backed spinner to be active before ClearSpinner")
	}
	ClearSpinner()
	if globalSpinner.Active() {
		t.Fatal("expected spinner inactive after ClearSpinner")
	}

	// 4. Active spinner -> SetSuppressed(true) immediately stops active spinner.
	StartSpinner("checking suppress")
	if !globalSpinner.Active() {
		t.Fatal("expected PTY-backed spinner to be active before SetSuppressed")
	}
	SetSuppressed(true)
	if globalSpinner.Active() {
		t.Fatal("expected SetSuppressed(true) to stop active spinner")
	}
}
