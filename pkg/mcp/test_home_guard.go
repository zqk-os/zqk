package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// isMCPTestProcess reports whether the current process is executing under go test
// or was explicitly spawned by a test harness (ZQK_TESTING=1 / ZQK_TEST_ROOT).
func isMCPTestProcess() bool {
	if testing.Testing() || zqkenv.IsInTest() || strings.TrimSpace(zqkenv.TestRoot().Get()) != "" {
		return true
	}
	if strings.TrimSpace(os.Getenv("ZQK_TESTING")) == "1" {
		return true
	}
	if len(os.Args) > 0 && strings.HasSuffix(filepath.Base(os.Args[0]), ".test") {
		return true
	}
	return false
}

// GuardHostGlobalConfigWrite refuses to write an MCP configuration file outside
// projectRoot when running under go test unless targetPath resolves inside
// os.TempDir(). This prevents test runs from mutating real developer host-global
// MCP configs (Claude Code, Claude Desktop, Cursor, Aider, Gemini).
func GuardHostGlobalConfigWrite(projectRoot, targetPath string) error {
	if !isMCPTestProcess() {
		return nil
	}
	if strings.TrimSpace(targetPath) == "" {
		return nil
	}

	resolvedTarget := resolvePathForContainment(targetPath)
	if trimmedRoot := strings.TrimSpace(projectRoot); trimmedRoot != "" {
		if pathWithinDir(resolvedTarget, resolvePathForContainment(trimmedRoot)) {
			return nil
		}
	}

	tempRoot := resolvePathForContainment(os.TempDir())
	if tempRoot != "" && pathWithinDir(resolvedTarget, tempRoot) {
		return nil
	}

	return fmt.Errorf(
		"refusing to write host-global MCP config %q outside project root under go test: isolate HOME and XDG_CONFIG_HOME inside os.TempDir()",
		targetPath,
	)
}

// resolvePathForContainment resolves symlinks on the deepest existing ancestor of p
// so containment checks remain accurate even when the target file does not yet exist
// (and handle macOS /var -> /private/var symlinks cleanly).
func resolvePathForContainment(p string) string {
	cleaned := filepath.Clean(strings.TrimSpace(p))
	if cleaned == "" || cleaned == "." {
		return ""
	}
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return filepath.Clean(resolved)
	}
	// Walk upward until an existing ancestor can be symlink-resolved, then rejoin the tail.
	curr := cleaned
	var tail []string
	for {
		parent := filepath.Dir(curr)
		if parent == curr {
			return cleaned
		}
		tail = append([]string{filepath.Base(curr)}, tail...)
		curr = parent
		if resolved, err := filepath.EvalSymlinks(curr); err == nil {
			parts := append([]string{resolved}, tail...)
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func pathWithinDir(target, dir string) bool {
	if target == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
