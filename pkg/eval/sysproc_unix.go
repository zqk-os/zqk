//go:build !windows

package eval

import (
	"os/exec"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
)

const harnessWaitDelay = 2 * time.Second

func configureHarnessProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	execwrap.SetProcessGroup(cmd)
	cmd.WaitDelay = harnessWaitDelay
	cmd.Cancel = func() error {
		return execwrap.KillProcessGroup(cmd)
	}
}
