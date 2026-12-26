//go:build darwin

package cli

import (
	"os"
	"syscall"
	"testing"
	"unsafe"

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
	for _, req := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(fd, req, 0); err != nil {
			closeOverrideFile(t, master)
			t.Fatalf("pty ioctl 0x%x: %v", req, err)
		}
	}
	var nameBuf [128]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); errno != 0 {
		closeOverrideFile(t, master)
		t.Fatalf("TIOCPTYGNAME: %v", errno)
	}
	slave, err := fileutil.OpenFile(unix.ByteSliceToString(nameBuf[:]), fileutil.O_RDWR, 0)
	if err != nil {
		closeOverrideFile(t, master)
		t.Fatalf("open pty slave: %v", err)
	}
	return master, slave
}
