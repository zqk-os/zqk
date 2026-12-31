//go:build !windows

package eval

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

const harnessWaitDelay = 2 * time.Second

func configureHarnessProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = harnessWaitDelay
	cmd.Cancel = func() error {
		return killHarnessProcessGroup(cmd)
	}
}

func killHarnessProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
