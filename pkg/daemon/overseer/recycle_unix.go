//go:build !windows

package overseer

import (
	"context"
	"os"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"golang.org/x/sys/unix"
)

func terminateSinglePID(ctx context.Context, pid int, grace time.Duration) error {
	if pid <= 1 || pid == os.Getpid() {
		return errfmt.Errorf("refusing to signal invalid or self PID %d", pid)
	}
	if err := unix.Kill(pid, unix.SIGTERM); err != nil {
		if err == unix.ESRCH || err == unix.EPERM {
			return nil
		}
		return errfmt.Newf("send SIGTERM to pid %d", pid).Wrap(err)
	}

	deadline := time.Now().Add(grace)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	for {
		if err := unix.Kill(pid, 0); err == unix.ESRCH || err == unix.EPERM {
			return nil
		}
		if time.Now().After(deadline) {
			if killErr := unix.Kill(pid, unix.SIGKILL); killErr != nil && killErr != unix.ESRCH && killErr != unix.EPERM {
				logging.LogSwallowedError(killErr)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			if killErr := unix.Kill(pid, unix.SIGKILL); killErr != nil && killErr != unix.ESRCH && killErr != unix.EPERM {
				logging.LogSwallowedError(killErr)
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Setsid: true,
	}
}
