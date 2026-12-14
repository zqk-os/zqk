//go:build !windows

package overseer

import (
	"errors"

	"golang.org/x/sys/unix"
)

func probeProcessOS(pid int) (ProcessProbeState, error) {
	if pid <= 0 {
		return ProcessStateDead, nil
	}
	err := unix.Kill(pid, 0)
	if err == nil {
		return ProcessStateAlive, nil
	}
	if errors.Is(err, unix.ESRCH) {
		return ProcessStateDead, err
	}
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		return ProcessStateUnverifiable, err
	}
	return ProcessStateUnverifiable, err
}
