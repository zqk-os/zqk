package agentonboard

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
)

// LooksLikeHostWriteRestriction reports whether errText is more likely a host/sandbox
// write denial (EPERM / operation not permitted / read-only mount) than a simple
// chmod/ACL permission problem on a user-owned path (GH-2989).
func LooksLikeHostWriteRestriction(errText string) bool {
	lower := strings.ToLower(errText)
	markers := []string{
		"operation not permitted",
		"eperm",
		"read-only file system",
		"erofs",
		"permission denied", // still often sandbox; recovery text distinguishes below
	}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

// LooksLikeSandboxOrEPERM is stricter: true only for sandbox/EPERM-style denials,
// not generic "permission denied" from chmod 555 fixtures.
func LooksLikeSandboxOrEPERM(errText string) bool {
	lower := strings.ToLower(errText)
	for _, m := range []string{"operation not permitted", "eperm", "read-only file system", "erofs"} {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func hostIntegrationRecoveryStep(errText string) string {
	if LooksLikeSandboxOrEPERM(errText) {
		return "Kernel is ready; host integration writes were blocked by the host environment (sandbox/EPERM). Re-run " +
			paths.CLIUsage("system", "agent-onboard") + " once those paths are writable."
	}
	return "Fix workspace write errors, then re-run " + paths.CLIUsage("system", "agent-onboard")
}
