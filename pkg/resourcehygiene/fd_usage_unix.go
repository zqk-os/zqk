//go:build !windows

package resourcehygiene

import (
	"math"
	"runtime"
	"syscall"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func clampRlimitToInt(cur uint64) int {
	if cur > uint64(math.MaxInt) {
		return math.MaxInt
	}
	return int(cur)
}

// GetProcessFDUsage returns the number of open file descriptors for the current process
// and the soft limit configured for NOFILE.
func GetProcessFDUsage() (int, int, error) {
	fdDir := "/dev/fd"
	if runtime.GOOS == "linux" {
		fdDir = "/proc/self/fd"
	}
	f, err := fileutil.Open(fdDir)
	if err != nil {
		return -1, -1, err
	}
	defer f.Close()

	names, err := f.Readdirnames(-1)
	if err != nil {
		return -1, -1, err
	}
	// Subtract 1 for the directory fd used by Open/Readdirnames itself
	openCount := len(names)
	if openCount > 0 {
		openCount--
	}

	var rLimit syscall.Rlimit
	var maxLimit int = -1
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rLimit); err == nil {
		maxLimit = clampRlimitToInt(rLimit.Cur)
	}
	return openCount, maxLimit, nil
}
