package agentprompt

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vendorregistry"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// Prompt host identifiers controlling how agent briefings are tailored to the executing host.
const (
	HostAuto        = ""
	HostClaudeCode  = vendorregistry.VendorClaudeCode
	HostAntigravity = vendorregistry.VendorAntigravity
	HostCursor      = vendorregistry.VendorCursor
	HostGrokBuild   = vendorregistry.VendorGrokBuild
	HostGeneric     = vendorregistry.VendorGeneric
)

// NormalizePromptHost canonicalizes a user-supplied host flag value.
func NormalizePromptHost(raw string) string {
	norm := vendorregistry.Normalize(raw)
	if norm == "" {
		return HostAuto
	}
	return norm
}

// ValidatePromptHost returns an error if explicitHost is non-empty and not a supported host.
func ValidatePromptHost(explicitHost string) error {
	norm := NormalizePromptHost(explicitHost)
	if norm == HostAuto || vendorregistry.SupportsPromptProfile(norm) {
		return nil
	}
	return errfmt.Errorf("unsupported --host %q: expected one of claude_code, antigravity, cursor, grok_build, generic", explicitHost)
}

// ResolvePromptHost determines the effective prompt host from an explicit flag value,
// environment variables, and workspace markers.
//
// Auto-detection selects claude_code when:
//   - CLAUDECODE or CLAUDE_CODE_ENTRYPOINT is set (outside test runs unless ZQK_TEST_ALLOW_HOST_ENV is set), OR
//   - projectRoot contains .mcp.json without Antigravity/Cursor/Grok Build markers.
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
	desc, ok := vendorregistry.Lookup(HostClaudeCode)
	if !ok {
		return false
	}
	for _, envKey := range desc.EnvMarkers {
		if strings.TrimSpace(os.Getenv(envKey)) != "" {
			return true
		}
	}
	return false
}

func hasClaudeCodeProjectMarkerOnly(projectRoot string) bool {
	claudeDesc, ok := vendorregistry.Lookup(HostClaudeCode)
	if !ok || len(claudeDesc.ProjectMarkers) == 0 {
		return false
	}
	hasClaudeMarker := false
	for _, rel := range claudeDesc.ProjectMarkers {
		if fileutil.Exists(filepath.Join(projectRoot, filepath.FromSlash(rel))) {
			hasClaudeMarker = true
			break
		}
	}
	if !hasClaudeMarker {
		return false
	}
	for _, otherHost := range []string{HostAntigravity, HostCursor, HostGrokBuild} {
		desc, found := vendorregistry.Lookup(otherHost)
		if !found {
			continue
		}
		for _, rel := range desc.ProjectMarkers {
			if fileutil.Exists(filepath.Join(projectRoot, filepath.FromSlash(rel))) {
				return false
			}
		}
	}
	return true
}
