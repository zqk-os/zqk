package testkit

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	ensureZqkBinaryMu   sync.Mutex
	ensureZqkBinaryPath string
	ensureZqkBinaryErr  error
)

// EnsureZqkBinary builds ./cmd/zqk once per process into an absolute path under
// the module's bin/zqk (creating bin/ when needed) so payload/police residuals
// that require ZQK_BIN or $ROOT/bin/zqk succeed in CI unit shards that do not
// stage a prebuilt binary. Safe for parallel tests.
func EnsureZqkBinary(t testing.TB, moduleRoot string) string {
	t.Helper()
	trimmed := filepath.Clean(moduleRoot)
	if trimmed == "" || trimmed == "." {
		t.Fatalf("testkit: moduleRoot required for EnsureZqkBinary")
	}

	ensureZqkBinaryMu.Lock()
	defer ensureZqkBinaryMu.Unlock()

	if ensureZqkBinaryPath != "" && ensureZqkBinaryErr == nil && fileutil.IsRegularFile(ensureZqkBinaryPath) {
		if st, err := fileutil.Stat(ensureZqkBinaryPath); err == nil && st.Mode().Perm()&0o111 != 0 {
			return ensureZqkBinaryPath
		}
	}

	binDir := filepath.Join(trimmed, "bin")
	if err := fileutil.EnsureDir(binDir); err != nil {
		ensureZqkBinaryErr = fmt.Errorf("ensure bin dir: %w", err)
		t.Fatalf("testkit: EnsureZqkBinary: %v", ensureZqkBinaryErr)
	}
	outPath := filepath.Join(binDir, "zqk")

	cmd := exec.Command("go", "build", "-o", outPath, "./cmd/zqk")
	cmd.Dir = trimmed
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		ensureZqkBinaryErr = fmt.Errorf("go build ./cmd/zqk: %w\n%s", err, string(out))
		t.Fatalf("testkit: EnsureZqkBinary: %v", ensureZqkBinaryErr)
	}
	if err := os.Chmod(outPath, paths.FilePerm755); err != nil {
		ensureZqkBinaryErr = fmt.Errorf("chmod bin/zqk: %w", err)
		t.Fatalf("testkit: EnsureZqkBinary: %v", ensureZqkBinaryErr)
	}
	ensureZqkBinaryPath = outPath
	ensureZqkBinaryErr = nil
	return outPath
}

// SubprocessEnvWithZqkBinary returns env with ZQK_BIN set to EnsureZqkBinary(moduleRoot).
func SubprocessEnvWithZqkBinary(t testing.TB, moduleRoot string, base []string) []string {
	t.Helper()
	bin := EnsureZqkBinary(t, moduleRoot)
	env := base
	if env == nil {
		env = os.Environ()
	}
	var filtered []string
	for _, e := range env {
		if strings.HasPrefix(e, "ZQK_BIN=") {
			continue
		}
		filtered = append(filtered, e)
	}
	return append(filtered, "ZQK_BIN="+bin)
}
