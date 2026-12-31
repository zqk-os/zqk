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
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}
