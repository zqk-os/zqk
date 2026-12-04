//go:build !windows

package overseer

import (
	"context"
	"os"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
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
			_ = unix.Kill(pid, unix.SIGKILL)
			return nil
		}
		select {
		case <-ctx.Done():
			_ = unix.Kill(pid, unix.SIGKILL)
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func startDetachedOverseer(_ context.Context, projectRoot, binaryPath string) (int, error) {
	devNull, err := fileutil.Open(os.DevNull)
	if err != nil {
		return 0, errfmt.Newf("open %s", os.DevNull).Wrap(err)
	}
	defer func() { _ = devNull.Close() }()

	logFile, err := openOverseerLogFile(projectRoot)
	if err != nil {
		logFile = devNull
	} else {
		defer func() { _ = logFile.Close() }()
	}

	env := append(os.Environ(),
		"ZQK_PROJECT_ROOT="+projectRoot,
		"ZQK_IS_DAEMON=1",
	)
	attr := &os.ProcAttr{
		Dir:   projectRoot,
		Env:   env,
		Files: []*os.File{devNull, logFile, logFile},
		Sys: &syscall.SysProcAttr{
			Setsid: true,
		},
	}

	proc, err := os.StartProcess(binaryPath, []string{binaryPath, "daemon", "run"}, attr)
	if err != nil {
		return 0, errfmt.Newf("spawn detached overseer %s", binaryPath).Wrap(err)
	}
	pid := proc.Pid
	_ = proc.Release()
	return pid, nil
}
