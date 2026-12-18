//go:build unix

package cleanup

import (
	"errors"
	"syscall"
)

// IsProcessGroupDead implements Gate 1: syscall.Kill(-pgid, 0) == ESRCH.
func IsProcessGroupDead(pgid int) bool {
	if pgid <= 0 {
		return true
	}
	err := syscall.Kill(-pgid, 0)
	return errors.Is(err, syscall.ESRCH)
}
