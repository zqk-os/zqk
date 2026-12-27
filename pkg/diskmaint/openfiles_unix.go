//go:build unix

package diskmaint

import (
	"syscall"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func currentUID() int { return syscall.Getuid() }

func currentPID() int { return syscall.Getpid() }

func ownerUID(path string) (int, bool) {
	info, err := fileutil.Stat(path)
	if err != nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}
