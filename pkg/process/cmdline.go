package process

import (
	"context"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ProcessCommandLine returns the command line string for a process PID across supported platforms.
// On Linux, it inspects /proc/<pid>/cmdline without invoking subprocesses.
// On Darwin and other Unix systems, it queries ps.
// On Windows, it returns an empty string without invoking ps.
func ProcessCommandLine(pid int) string {
	return processCommandLineForOS(runtime.GOOS, pid, "/proc", time.Sleep)
}

func processCommandLineForOS(goos string, pid int, procRoot string, sleepFn func(time.Duration)) string {
	if pid <= 0 {
		return ""
	}
	if goos == "linux" {
		procDir := filepath.Join(procRoot, strconv.Itoa(pid))
		cmdlinePath := filepath.Join(procDir, "cmdline")
		for attempt := 0; attempt < 5; attempt++ {
			data, err := fileutil.ReadFile(cmdlinePath)
			if err == nil && len(data) > 0 {
				parts := strings.Split(string(data), "\x00")
				return strings.TrimSpace(strings.Join(parts, " "))
			}
			if !fileutil.Exists(procDir) {
				return ""
			}
			if sleepFn != nil {
				sleepFn(5 * time.Millisecond)
			}
		}
		return ""
	}
	if goos == "windows" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := execwrap.CommandContext(ctx, "ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
