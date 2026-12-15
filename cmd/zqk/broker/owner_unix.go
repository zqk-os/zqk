//go:build !windows

package broker

import (
	"os"
	"syscall"
)

func ownerUIDFromFileInfo(info os.FileInfo) (uid int, known bool) {
	if info == nil {
		return -1, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return -1, false
	}
	return int(stat.Uid), true
}
