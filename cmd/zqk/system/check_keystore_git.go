package system

import (
	stdcontext "context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	keystoreSubdirName            = "keystore"
	keystoreTrackedSecurityObjID  = "KEYSTORE-GIT-TRACKED-SECURITY"
	keystoreHookGuardMissingObjID = "KEYSTORE-HOOK-GUARD-MISSING"
	keystoreGitCheckTimeout       = 2 * time.Second
	keystoreAuditorPrivFileName   = "auditor.priv"
	keystoreGitDirEntryName       = ".git"
	categorySecurity              = "security"
)

// hasGitAncestor reports whether projectRoot or any parent directory contains a .git entry
// (directory for standard repos or file for git worktrees). This avoids spawning git in
// non-git temp workspaces during unit tests and offline runs.
func hasGitAncestor(projectRoot string) bool {
	if projectRoot == emptyValue {
		return false
	}
	dir := filepath.Clean(projectRoot)
	for {
		if _, err := fileutil.Stat(filepath.Join(dir, keystoreGitDirEntryName)); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// findTrackedKeystoreFiles returns any git-tracked paths under <ProjectDataDir>/keystore/.
// Non-git directories or environments without git return nil with zero errors.
func findTrackedKeystoreFiles(projectRoot string) []string {
	if !hasGitAncestor(projectRoot) {
		return nil
	}

	keystoreRel := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, keystoreSubdirName))
	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), keystoreGitCheckTimeout)
	defer cancel()

	gitCmd := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "ls-files", "--", keystoreRel)
	out, err := gitCmd.Output()
	if err != nil {
		return nil
	}

	raw := strings.TrimSpace(string(out))
	if raw == emptyValue {
		return nil
	}

	lines := strings.Split(raw, "\n")
	tracked := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != emptyValue {
			tracked = append(tracked, trimmed)
		}
	}
	return tracked
}

// checkTrackedKeystoreSecurity inspects projectRoot for git-tracked keystore material
// (especially auditor.priv) and returns a Layer-0 integrity/security violation when found.
func checkTrackedKeystoreSecurity(projectRoot string) []CheckResult {
	tracked := findTrackedKeystoreFiles(projectRoot)
	if len(tracked) == 0 {
		return nil
	}

	keystoreRel := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, keystoreSubdirName))
	fixCmd := fmt.Sprintf("git rm --cached %s", strings.Join(tracked, " "))

	hasPrivKey := false
	for _, p := range tracked {
		if filepath.Base(p) == keystoreAuditorPrivFileName {
			hasPrivKey = true
			break
		}
	}

	privNote := "Private signing keys must NEVER be tracked in git."
	if hasPrivKey {
		privNote = fmt.Sprintf("QA auditor private signing key (%s) is exposed in git!", keystoreAuditorPrivFileName)
	}

	msg := fmt.Sprintf(
		"SECURITY VIOLATION: Git-tracked keystore file(s) detected under %s/: %s. %s "+
			"Untrack immediately with `%s`, ensure `%s/` is in .gitignore, and rotate the compromised auditor signing key (see SECURITY.md).",
		keystoreRel,
		strings.Join(tracked, ", "),
		privNote,
		fixCmd,
		keystoreRel,
	)

	return []CheckResult{
		{
			ObjectID:   keystoreTrackedSecurityObjID,
			ObjectKind: "system",
			FilePath:   filepath.Join(projectRoot, filepath.FromSlash(tracked[0])),
			Issues: []Issue{
				{
					Tier:        1,
					Category:    categoryIntegrity,
					Message:     msg,
					AutoFixable: false,
					FixCommand:  fixCmd,
				},
			},
		},
	}
}

// checkPreCommitKeystoreGuard inspects existing git pre-commit hook files in
// projectRoot and emits a defense-in-depth warning if any installed/template
// pre-commit hook lacks .zqk/keystore/ private key leak guard coverage (#1421).
// Non-git directories and repos without pre-commit hooks return nil cleanly.
func checkPreCommitKeystoreGuard(projectRoot string) []CheckResult {
	if !hasGitAncestor(projectRoot) {
		return nil
	}

	candidates := []string{
		filepath.Join("tools", "git-hooks", preCommitHookName),
		filepath.Join(keystoreGitDirEntryName, "hooks", preCommitHookName),
	}

	var missing []string
	var firstMissingPath string
	for _, rel := range candidates {
		absPath := filepath.Join(projectRoot, rel)
		content, err := fileutil.ReadFile(absPath)
		if err != nil {
			continue
		}
		if !hasKeystoreLeakGuard(content) {
			missing = append(missing, filepath.ToSlash(rel))
			if firstMissingPath == emptyValue {
				firstMissingPath = absPath
			}
		}
	}

	if len(missing) == 0 {
		return nil
	}

	syncCmd := paths.CLIInvocation("system sync-git-hooks")
	keystoreRel := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, keystoreSubdirName))
	msg := fmt.Sprintf(
		"SECURITY WARNING: Pre-commit hook(s) [%s] lack unconditional %s/ private key leak guard coverage. "+
			"Run `%s` to refresh managed git hooks with the built-in keystore leak guard.",
		strings.Join(missing, ", "),
		keystoreRel,
		syncCmd,
	)

	return []CheckResult{
		{
			ObjectID:   keystoreHookGuardMissingObjID,
			ObjectKind: "system",
			FilePath:   firstMissingPath,
			Issues: []Issue{
				{
					Tier:        2,
					Category:    categorySecurity,
					Message:     msg,
					AutoFixable: false,
					FixCommand:  syncCmd,
				},
			},
		},
	}
}

// appendTrackedKeystoreResults appends Layer-0 security violations when keystore files are tracked in git
// and defense-in-depth warnings when existing pre-commit hooks lack keystore leak guard coverage.
func appendTrackedKeystoreResults(cmd *cobra.Command, projectRoot string, results []CheckResult) []CheckResult {
	if projectRoot == emptyValue {
		return results
	}
	if cmd != nil {
		args := cmd.Flags().Args()
		isWorkspaceCheck := len(args) == 0 || (len(args) == 1 && args[0] == "all")
		if !isWorkspaceCheck {
			return results
		}
	}
	if keystoreResults := checkTrackedKeystoreSecurity(projectRoot); len(keystoreResults) > 0 {
		results = append(results, keystoreResults...)
	}
	if hookGuardResults := checkPreCommitKeystoreGuard(projectRoot); len(hookGuardResults) > 0 {
		results = append(results, hookGuardResults...)
	}
	return results
}
