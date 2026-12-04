//go:build windows

package overseer

import (
	"context"
	"os"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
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
	}

	proc, err := os.StartProcess(binaryPath, []string{binaryPath, "daemon", "run"}, attr)
	if err != nil {
		return 0, errfmt.Newf("spawn detached overseer %s", binaryPath).Wrap(err)
	}
	pid := proc.Pid
	_ = proc.Release()
	return pid, nil
}
