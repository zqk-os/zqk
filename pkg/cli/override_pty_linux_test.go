//go:build linux

package cli

import (
	"fmt"
	"os"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"golang.org/x/sys/unix"
)

func openOverridePTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()

	master, err := fileutil.OpenFile("/dev/ptmx", fileutil.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	fd := int(master.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		closeOverrideFile(t, master)
		t.Fatalf("TIOCSPTLCK: %v", err)
	}
	ptsNum, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		closeOverrideFile(t, master)
		t.Fatalf("TIOCGPTN: %v", err)
	}
	slave, err := fileutil.OpenFile(fmt.Sprintf("/dev/pts/%d", ptsNum), fileutil.O_RDWR, 0)
	if err != nil {
		closeOverrideFile(t, master)
		t.Fatalf("open pty slave: %v", err)
	}
	return master, slave
}
