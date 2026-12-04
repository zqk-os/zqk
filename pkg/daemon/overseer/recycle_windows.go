//go:build windows

package overseer

import (
	"context"
	"os"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

func terminateSinglePID(_ context.Context, pid int, _ time.Duration) error {
	if pid <= 1 || pid == os.Getpid() {
		return errfmt.Errorf("refusing to signal invalid or self PID %d", pid)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return nil
	}
	return proc.Kill()
}

func detachedSysProcAttr() *syscall.SysProcAttr {
	return nil
}
