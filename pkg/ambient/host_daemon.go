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
	exe, err := os.Executable()
	if err != nil {
		exe = ""
	}
	return hostDaemonEnabled(projectRoot, testing.Testing() || zqkenv.IsInTest(), exe)
}

func hostDaemonEnabled(projectRoot string, inTest bool, executablePath string) bool {
	if strings.TrimSpace(projectRoot) == "" {
		return false
	}
	if inTest {
		return false
	}
	if executablePath != "" && zqkenv.IsGoTestBinary(executablePath) {
		return false
	}
	return true
}
