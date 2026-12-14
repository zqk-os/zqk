package agentprompt

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// Prompt host identifiers controlling how agent briefings are tailored to the executing host.
const (
	HostAuto        = ""
	HostClaudeCode  = "claude_code"
	HostAntigravity = "antigravity"
	HostCursor      = "cursor"
	HostGeneric     = "generic"
)

// NormalizePromptHost canonicalizes a user-supplied host flag value.
func NormalizePromptHost(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return HostAuto
	case "claude_code", "claude-code", "claude":
		return HostClaudeCode
	case "antigravity", "agent":
		return HostAntigravity
	case "cursor":
		return HostCursor
	case "generic":
		return HostGeneric
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// ValidatePromptHost returns an error if explicitHost is non-empty and not a supported host.
func ValidatePromptHost(explicitHost string) error {
	norm := NormalizePromptHost(explicitHost)
	switch norm {
	case HostAuto, HostClaudeCode, HostAntigravity, HostCursor, HostGeneric:
		return nil
	default:
		return errfmt.Errorf("unsupported --host %q: expected one of claude_code, antigravity, cursor, generic", explicitHost)
	}
}

// ResolvePromptHost determines the effective prompt host from an explicit flag value,
// environment variables, and workspace markers.
//
// Auto-detection selects claude_code when:
//   - CLAUDECODE or CLAUDE_CODE_ENTRYPOINT is set (outside test runs unless ZQK_TEST_ALLOW_HOST_ENV is set), OR
//   - projectRoot contains .mcp.json without Antigravity/Cursor markers.
//
// Otherwise it defaults to antigravity to preserve existing behavior.
func ResolvePromptHost(explicitHost, projectRoot string) string {
	if norm := NormalizePromptHost(explicitHost); norm != HostAuto {
		return norm
	}
	if isClaudeCodeEnv() {
		return HostClaudeCode
	}
	if projectRoot != "" && hasClaudeCodeProjectMarkerOnly(projectRoot) {
		return HostClaudeCode
	}
	return HostAntigravity
}

// IsGoProject reports whether projectRoot contains a go.mod file.
func IsGoProject(projectRoot string) bool {
	if strings.TrimSpace(projectRoot) == "" {
		return false
	}
	return fileutil.Exists(filepath.Join(projectRoot, "go.mod"))
}

func isClaudeCodeEnv() bool {
	if zqkenv.IsInTest() && strings.TrimSpace(os.Getenv("ZQK_TEST_ALLOW_HOST_ENV")) == "" {
		return false
	}
	return strings.TrimSpace(os.Getenv("CLAUDECODE")) != "" ||
		strings.TrimSpace(os.Getenv("CLAUDE_CODE_ENTRYPOINT")) != ""
}

func hasClaudeCodeProjectMarkerOnly(projectRoot string) bool {
	if !fileutil.Exists(filepath.Join(projectRoot, ".mcp.json")) {
		return false
	}
	antigravityOrCursorMarkers := []string{
		".agent",
		"ANTIGRAVITY.md",
		".cursor",
		".cursorrules",
		".ide",
		".iderules",
	}
	for _, rel := range antigravityOrCursorMarkers {
		if fileutil.Exists(filepath.Join(projectRoot, filepath.FromSlash(rel))) {
			return false
		}
	}
	return true
}
