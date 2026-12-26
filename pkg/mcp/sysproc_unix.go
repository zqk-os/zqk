//go:build !windows

package mcp

import (
	"os/exec"
	"syscall"

	"github.com/zqk-os/zqk/pkg/logging"
)

func setCommandProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroupNeg(pid int) {
	logging.LogSwallowedError(syscall.Kill(-pid, syscall.SIGKILL))
}
