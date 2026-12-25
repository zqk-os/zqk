//go:build windows

package mcp

import (
	"os"
	"os/exec"

	"github.com/zqk-os/zqk/pkg/logging"
)

func setCommandProcessGroup(cmd *exec.Cmd) {}

func killProcessGroupNeg(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		logging.LogSwallowedError(p.Kill())
	}
}
