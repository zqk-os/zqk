//go:build darwin

package tui

import (
	"os"
	"syscall"
	"testing"
	"unsafe"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"golang.org/x/sys/unix"
)

func openTestPTY(t *testing.T, cols, rows uint16) (*os.File, *os.File) {
	t.Helper()

	master, err := fileutil.OpenFile("/dev/ptmx", fileutil.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	fd := int(master.Fd())
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		closeTestFile(t, master)
		t.Fatalf("TIOCPTYGRANT: %v", err)
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		closeTestFile(t, master)
		t.Fatalf("TIOCPTYUNLK: %v", err)
	}
	var nameBuf [128]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); errno != 0 {
		closeTestFile(t, master)
		t.Fatalf("TIOCPTYGNAME: %v", errno)
	}
	slavePath := unix.ByteSliceToString(nameBuf[:])
	slave, err := fileutil.OpenFile(slavePath, fileutil.O_RDWR, 0)
	if err != nil {
		closeTestFile(t, master)
		t.Fatalf("open PTY slave %s: %v", slavePath, err)
	}
	setTestPTYSize(t, master, cols, rows)
	return master, slave
}

func setTestPTYSize(t *testing.T, master *os.File, cols, rows uint16) {
	t.Helper()
	ws := &unix.Winsize{Row: rows, Col: cols}
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, ws); err != nil {
		t.Fatalf("set PTY winsize: %v", err)
	}
}
