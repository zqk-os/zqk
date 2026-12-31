//go:build windows

package eval

import (
	"os/exec"
	"time"
)

const harnessWaitDelay = 2 * time.Second

func configureHarnessProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.WaitDelay = harnessWaitDelay
}
