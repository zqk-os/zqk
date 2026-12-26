//go:build linux

package tui

import (
	"fmt"
	"os"
	"testing"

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
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		closeTestFile(t, master)
		t.Fatalf("TIOCSPTLCK: %v", err)
	}
	ptsNum, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		closeTestFile(t, master)
		t.Fatalf("TIOCGPTN: %v", err)
	}
	slavePath := fmt.Sprintf("/dev/pts/%d", ptsNum)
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
