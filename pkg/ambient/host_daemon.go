package ambient

import (
	"os"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// HostDaemonEnabled reports whether the ambient host daemon should start for root.
// Go test binaries must not detach Setsid children that outlive the test process.
func HostDaemonEnabled(projectRoot string) bool {
	return hostDaemonEnabled(projectRoot, testing.Testing, zqkenv.IsInTest, os.Executable, zqkenv.IsGoTestBinary)
}

func hostDaemonEnabled(
	projectRoot string,
	testingFn func() bool,
	isInTestFn func() bool,
	executableFn func() (string, error),
	isGoTestBinaryFn func(string) bool,
) bool {
	if strings.TrimSpace(projectRoot) == "" {
		return false
	}
	if testingFn() || isInTestFn() {
		return false
	}
	if exe, err := executableFn(); err == nil && isGoTestBinaryFn(exe) {
		return false
	}
	return true
}
