//go:build windows

package overseer

import (
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

func probeProcessOS(pid int) (ProcessProbeState, error) {
	if pid <= 0 {
		return ProcessStateDead, nil
	}
	if syscallutil.IsProcessAlive(pid) {
		return ProcessStateAlive, nil
	}
	return ProcessStateDead, nil
}
