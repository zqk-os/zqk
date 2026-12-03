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
	keystoreSubdirName           = "keystore"
	keystoreTrackedSecurityObjID = "KEYSTORE-GIT-TRACKED-SECURITY"
	keystoreGitCheckTimeout      = 2 * time.Second
	keystoreAuditorPrivFileName  = "auditor.priv"
	keystoreGitDirEntryName      = ".git"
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

// appendTrackedKeystoreResults appends Layer-0 security violations when keystore files are tracked in git.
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
	keystoreResults := checkTrackedKeystoreSecurity(projectRoot)
	if len(keystoreResults) == 0 {
		return results
	}
	return append(results, keystoreResults...)
}
