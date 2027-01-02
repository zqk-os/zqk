package system

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// disabledHookSuffix marks a hook as intentionally off. Git only runs a file
	// named exactly after the hook, so renaming it out of the way is the standard
	// way to disable one, and it stays visible in `ls .git/hooks`.
	disabledHookSuffix = ".disabled"
	// gitSampleHookSuffix marks the inert examples git creates in every repo.
	gitSampleHookSuffix = ".sample"
	ownerExecuteBit     = 0o100
)

// removeSymlinkIfPresent unlinks path when Lstat shows it is a symbolic link so
// subsequent writes replace the link itself rather than following it to an
// external target (#1967).
func removeSymlinkIfPresent(path string) error {
	linfo, err := fileutil.Lstat(path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}
	if linfo.Mode()&fs.ModeSymlink != 0 {
		return fileutil.Remove(path)
	}
	return nil
}

// writeHookTemplateSafely writes hook content to path after unlinking any
// symlink at path so template refreshes cannot overwrite files outside the repo.
func writeHookTemplateSafely(path string, content []byte) error {
	if err := removeSymlinkIfPresent(path); err != nil {
		return err
	}
	return fileutil.WriteFile(path, content, paths.DirPerm755)
}

// installHook copies a hook template into place with the executable mode git
// requires before it will run the hook. If installedPath is a symlink, the
// symlink itself is removed first so sync never writes through to an outside file.
func installHook(templatePath, installedPath string) error {
	if err := removeSymlinkIfPresent(installedPath); err != nil {
		return err
	}
	return fileutil.CopyExecutableFile(templatePath, installedPath)
}

// NewSyncGitHooksCmd creates a new command to synchronize git hooks from templates.
func NewSyncGitHooksCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemSyncGitHooksCommandBuilder()
	cli.BindAsyncProgress(cmd, runSyncGitHooks)
	return cmd
}

type wave5SyncGitHooksFlags struct {
	dryRun      bool
	sourceDir   string
	targetDir   string
	listHooks   bool
	disableHook string
	enableHook  string
	fromBuiltin bool
	force       bool
}

func wave5ParseSyncGitHooksFlags(cmd *cobra.Command) (wave5SyncGitHooksFlags, error) {
	var flags clipkg.FlagBag
	cfg := wave5SyncGitHooksFlags{
		dryRun:      flags.Bool(cmd, "dry-run"),
		sourceDir:   flags.String(cmd, "source"),
		targetDir:   flags.String(cmd, "target"),
		listHooks:   flags.Bool(cmd, "list"),
		disableHook: flags.String(cmd, "disable"),
		enableHook:  flags.String(cmd, "enable"),
		fromBuiltin: flags.Bool(cmd, "from-builtin"),
		force:       flags.Bool(cmd, "force"),
	}
	return cfg, flags.Err()
}

var wave5ValidGitHooks = map[string]bool{
	"applypatch-msg": true, "pre-applypatch": true, "post-applypatch": true,
	"pre-commit": true, "pre-merge-commit": true, "prepare-commit-msg": true,
	"commit-msg": true, "post-commit": true, "pre-rebase": true,
	"post-checkout": true, "post-merge": true, "pre-push": true,
	"pre-receive": true, "update": true, "proc-receive": true,
	"post-receive": true, "post-update": true, "reference-transaction": true,
	"push-to-checkout": true, "pre-auto-gc": true, "post-rewrite": true,
	"sendemail-validate": true, "fsmonitor-watchman": true, "p4-changelist": true,
	"p4-prepare-changelist": true, "p4-post-changelist": true, "p4-pre-submit": true,
}

func runSyncGitHooks(cmd *cobra.Command, _ []string) error {
	projectRoot := cli.ResolveProjectRoot(".")
	cfg, err := wave5ParseSyncGitHooksFlags(cmd)
	if err != nil {
		return err
	}

	templatesDir := cfg.sourceDir
	if !filepath.IsAbs(templatesDir) {
		templatesDir = filepath.Join(projectRoot, templatesDir)
	}
	installDir := cfg.targetDir
	if !filepath.IsAbs(installDir) {
		installDir = filepath.Join(projectRoot, installDir)
	}

	// Inspecting or toggling installed hooks does not need the templates.
	switch {
	case cfg.listHooks:
		return listGitHooks(cmd, installDir)
	case cfg.disableHook != "":
		return setGitHookEnabled(cmd, installDir, cfg.disableHook, false)
	case cfg.enableHook != "":
		return setGitHookEnabled(cmd, installDir, cfg.enableHook, true)
	}

	return wave5SyncHookTemplates(cmd, cfg, templatesDir, installDir)
}

func wave5SyncHookTemplates(cmd *cobra.Command, cfg wave5SyncGitHooksFlags, templatesDir, installDir string) error {
	updated := false
	outOfSync := false

	// Refresh stale zqk-managed pre-commit template from built-in template when
	// syncing from the default project-local tools/git-hooks or when --from-builtin is set.
	if shouldCheckBuiltinTemplates(cmd.Flags().Changed("source"), cfg.fromBuiltin, cfg.sourceDir) {
		if _, statErr := fileutil.Stat(templatesDir); statErr == nil || cfg.fromBuiltin {
			builtinUpdated, builtinOutOfSync, err := reconcileBuiltinPreCommitTemplate(
				cmd, templatesDir, cfg.sourceDir, cfg.dryRun, cfg.force, cfg.fromBuiltin,
			)
			if err != nil {
				return err
			}
			updated = updated || builtinUpdated
			outOfSync = outOfSync || builtinOutOfSync
		}
	}

	files, err := fileutil.ReadDir(templatesDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			if cfg.dryRun && outOfSync {
				cmd.Printf("%s", formatSyncGitHooksRemediation(cmd, cfg.sourceDir, cfg.targetDir, cfg.fromBuiltin, cfg.force))
				return fmt.Errorf("git hooks are out of sync")
			}
			cmd.Printf(strutil.GlyphWarning+"  Source templates directory not found: %s; skipping hook sync\n", cfg.sourceDir)
			return nil
		}
		return fmt.Errorf("failed to read source directory %s: %w", templatesDir, err)
	}

	if _, err := fileutil.Stat(installDir); fileutil.IsNotExist(err) {
		cmd.Printf(strutil.GlyphWarning+"  Target hooks directory not found: %s; skipping hook sync\n", cfg.targetDir)
		return nil
	}

	for _, file := range files {
		if file.IsDir() || !wave5ValidGitHooks[file.Name()] {
			continue
		}
		hookUpdated, hookOutOfSync, err := wave5SyncSingleHook(cmd, file.Name(), templatesDir, installDir, cfg.dryRun)
		if err != nil {
			return err
		}
		updated = updated || hookUpdated
		outOfSync = outOfSync || hookOutOfSync
	}

	if cfg.dryRun && outOfSync {
		cmd.Printf("%s", formatSyncGitHooksRemediation(cmd, cfg.sourceDir, cfg.targetDir, cfg.fromBuiltin, cfg.force))
		return fmt.Errorf("git hooks are out of sync")
	}

	if updated {
		cmd.Printf("   Hooks are now current with %s/\n", cfg.sourceDir)
	} else if !outOfSync {
		cmd.Println("   All git hooks are up to date.")
	}

	return nil
}

func wave5SyncSingleHook(cmd *cobra.Command, hook, templatesDir, installDir string, dryRun bool) (updated, outOfSync bool, err error) {
	templatePath := filepath.Join(templatesDir, hook)
	installedPath := filepath.Join(installDir, hook)

	// An operator who turned a hook off keeps it off; sync must not quietly
	// re-arm it on the next commit.
	if _, statErr := fileutil.Stat(installedPath + disabledHookSuffix); statErr == nil {
		cmd.Printf("⏸  Skipping %s hook (disabled)\n", hook)
		return false, false, nil
	}

	// Check if installed file exists without following symlinks (#1967).
	info, err := fileutil.Lstat(installedPath)
	if fileutil.IsNotExist(err) {
		return wave5ApplyHookInstallOrDryRun(cmd, dryRun, templatePath, installedPath,
			fmt.Sprintf(strutil.GlyphWarning+"  Hook out of sync: %s (not installed)\n", hook),
			fmt.Sprintf(strutil.GlyphSuccessEmoji+" Installed %s hook from template\n", hook),
			fmt.Sprintf("failed to copy hook %s", hook))
	}
	if err != nil {
		return false, false, fmt.Errorf("failed to inspect hook %s: %w", hook, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return wave5ApplyHookInstallOrDryRun(cmd, dryRun, templatePath, installedPath,
			fmt.Sprintf(strutil.GlyphWarning+"  Hook out of sync: %s (installed path is a symlink; would replace with regular file)\n", hook),
			fmt.Sprintf(strutil.GlyphSuccessEmoji+" Updated %s hook from template (replaced symlink with regular file)\n", hook),
			fmt.Sprintf("failed to replace symlinked hook %s", hook))
	}

	equal, err := compareFiles(templatePath, installedPath)
	if err != nil {
		return false, false, fmt.Errorf("failed to compare hook %s: %w", hook, err)
	}
	if !equal {
		return wave5ApplyHookInstallOrDryRun(cmd, dryRun, templatePath, installedPath,
			fmt.Sprintf(strutil.GlyphWarning+"  Hook out of sync: %s (template differs from installed)\n", hook),
			fmt.Sprintf(strutil.GlyphSuccessEmoji+" Updated %s hook from template (was out of sync)\n", hook),
			fmt.Sprintf("failed to update hook %s", hook))
	}

	// Content matching is not enough. Git skips a hook that lost its
	// executable bit, printing only a hint, so an up-to-date hook can sit
	// there doing nothing. Content comparison alone never noticed.
	if info.Mode().Perm()&ownerExecuteBit == 0 {
		if dryRun {
			cmd.Printf(strutil.GlyphWarning+"  Hook out of sync: %s (installed but not executable; git ignores it)\n", hook)
			return false, true, nil
		}
		if err := fileutil.EnsureExecutable(installedPath); err != nil {
			return false, true, fmt.Errorf("failed to make hook %s executable: %w", hook, err)
		}
		cmd.Printf(strutil.GlyphSuccessEmoji+" Repaired %s hook permissions (was not executable, so git ignored it)\n", hook)
		return true, true, nil
	}
	return false, false, nil
}

func wave5ApplyHookInstallOrDryRun(cmd *cobra.Command, dryRun bool, templatePath, installedPath, dryRunMsg, updatedMsg, errPrefix string) (updated, outOfSync bool, err error) {
	if dryRun {
		cmd.Print(dryRunMsg)
		return false, true, nil
	}
	if err := installHook(templatePath, installedPath); err != nil {
		return false, true, fmt.Errorf("%s: %w", errPrefix, err)
	}
	cmd.Print(updatedMsg)
	return true, true, nil
}

// listGitHooks reports each installed hook and whether git will actually run it.
// A hook counts as off when it is parked as <hook>.disabled or when it lost its
// executable bit, since git skips both and says so only in a hint.
func listGitHooks(cmd *cobra.Command, installDir string) error {
	entries, err := fileutil.ReadDir(installDir)
	if err != nil {
		return fmt.Errorf("failed to read hooks directory %s: %w", installDir, err)
	}

	found := false
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, "._") || strings.HasSuffix(name, gitSampleHookSuffix) {
			continue
		}
		hook := strings.TrimSuffix(name, disabledHookSuffix)
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("failed to stat hook %s: %w", name, err)
		}

		found = true
		switch {
		case strings.HasSuffix(name, disabledHookSuffix):
			cmd.Printf("  %-22s disabled\n", hook)
		case info.Mode().Perm()&ownerExecuteBit == 0:
			cmd.Printf("  %-22s disabled (not executable; run sync-git-hooks to repair)\n", hook)
		default:
			cmd.Printf("  %-22s enabled\n", hook)
		}
	}
	if !found {
		cmd.Printf("No git hooks installed in %s\n", installDir)
	}
	return nil
}

// setGitHookEnabled parks a hook as <hook>.disabled or restores it. Renaming is
// how git itself ships inactive hooks (*.sample), so the state is obvious from
// a directory listing and needs no extra config file to stay in sync.
func setGitHookEnabled(cmd *cobra.Command, installDir, hook string, enable bool) error {
	hook = strings.TrimSpace(hook)
	if hook == "" || strings.Contains(hook, "..") || strings.ContainsAny(hook, "/\\\x00") {
		return fmt.Errorf("invalid hook name %q: must be a plain hook filename without path separators or traversal segments", hook)
	}
	activePath, err := safepath.JoinUnderRoot(installDir, hook)
	if err != nil {
		return fmt.Errorf("invalid hook name %q: %w", hook, err)
	}
	disabledPath, err := safepath.JoinUnderRoot(installDir, hook+disabledHookSuffix)
	if err != nil {
		return fmt.Errorf("invalid hook name %q: %w", hook, err)
	}

	from, to := activePath, disabledPath
	if enable {
		from, to = disabledPath, activePath
	}

	if _, err := fileutil.Stat(from); err != nil {
		if fileutil.IsNotExist(err) {
			if _, err := fileutil.Stat(to); err == nil {
				cmd.Printf("Hook %s is already %s\n", hook, enabledWord(enable))
				return nil
			}
			return fmt.Errorf("hook %s not found in %s", hook, installDir)
		}
		return fmt.Errorf("failed to stat hook %s: %w", hook, err)
	}

	if err := fileutil.RenameFile(from, to); err != nil {
		return fmt.Errorf("failed to %s hook %s: %w", enabledVerb(enable), hook, err)
	}
	if enable {
		// A parked hook may also have lost its executable bit; restoring the
		// name alone would leave git still ignoring it.
		if err := fileutil.EnsureExecutable(to); err != nil {
			return fmt.Errorf("failed to make hook %s executable: %w", hook, err)
		}
	}

	cmd.Printf(strutil.GlyphSuccessEmoji+" Hook %s %s\n", hook, enabledWord(enable))
	return nil
}

func enabledWord(enable bool) string {
	if enable {
		return "enabled"
	}
	return "disabled"
}

func enabledVerb(enable bool) string {
	if enable {
		return "enable"
	}
	return "disable"
}

func compareFiles(path1, path2 string) (bool, error) {
	b1, err := fileutil.ReadFile(path1)
	if err != nil {
		return false, err
	}
	b2, err := fileutil.ReadFile(path2)
	if err != nil {
		return false, err
	}
	// Normalize line endings to prevent false positives on Windows/Mac differences
	norm1 := bytes.ReplaceAll(b1, []byte("\r\n"), []byte("\n"))
	norm2 := bytes.ReplaceAll(b2, []byte("\r\n"), []byte("\n"))
	return bytes.Equal(norm1, norm2), nil
}

const defaultPreCommitHookScript = `#!/bin/sh
#
# Pre-commit hook for ZQK
# Fail-closed enforcement for projects initialized with ZQK:
# 0. Branch Protection Gate: Direct commits to main/master prohibited (POL-WORKFLOW-002)
# 1. CAS Membrane Integrity Gate (Prevent hand-editing of files past the CAS membrane)
# 2. Knowledge Kernel CAS & Referential Integrity Gate (zqk system check)
# 3. Test-Driven Development & Lineage Gate (zqk test dashboard --check-dod)
# 4. Secret & Credential Leak Scanning Gate (scripts/scan-secrets.sh)
# 5. Codebase Verification Gate (zqk-vet hygiene & tree police; docs suite when pkg/ is staged)

set -e

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
cd "$REPO_ROOT" || exit 1
export ZQK_PROJECT_ROOT="$REPO_ROOT"

# If this repository does not contain a .zqk directory, nothing to enforce
if [ ! -d "$REPO_ROOT/.zqk" ]; then
	exit 0
fi

# Locate ZQK binary (local repo bin, or system PATH)
ZQK_BIN=""
if [ -x "$REPO_ROOT/bin/zqk" ]; then
	ZQK_BIN="$REPO_ROOT/bin/zqk"
elif [ -x "$REPO_ROOT/bin/zcom" ]; then
	ZQK_BIN="$REPO_ROOT/bin/zcom"
elif command -v zqk >/dev/null 2>&1; then
	ZQK_BIN="$(command -v zqk)"
elif command -v zcom >/dev/null 2>&1; then
	ZQK_BIN="$(command -v zcom)"
fi

if [ -z "$ZQK_BIN" ]; then
	# ZQK binary not installed or in PATH; allow commit to proceed cleanly
	exit 0
fi

# 0. Branch Protection Gate (POL-WORKFLOW-002)
# Committing directly to protected branches (main, master, or configured default) is strictly prohibited.
DEFAULT_BRANCH="${ZQK_DEFAULT_BRANCH:-}"
if [ -z "$DEFAULT_BRANCH" ]; then
	DEFAULT_BRANCH="$(git config --get zqk.defaultBranch 2>/dev/null || true)"
fi
if [ -z "$DEFAULT_BRANCH" ]; then
	ORIGIN_HEAD_REF="$(git symbolic-ref --quiet --short refs/remotes/origin/HEAD 2>/dev/null || true)"
	case "$ORIGIN_HEAD_REF" in
		origin/*) DEFAULT_BRANCH="${ORIGIN_HEAD_REF#origin/}" ;;
	esac
fi
if [ -z "$DEFAULT_BRANCH" ]; then
	if git rev-parse --verify origin/main >/dev/null 2>&1; then
		DEFAULT_BRANCH="main"
	elif git rev-parse --verify origin/master >/dev/null 2>&1; then
		DEFAULT_BRANCH="master"
	else
		DEFAULT_BRANCH="$(git config --get init.defaultBranch 2>/dev/null || echo "")"
		[ -z "$DEFAULT_BRANCH" ] && DEFAULT_BRANCH="main"
	fi
fi
CURRENT_BRANCH="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo "")"
if [ "$CURRENT_BRANCH" = "main" ] || [ "$CURRENT_BRANCH" = "master" ] || [ "$CURRENT_BRANCH" = "$DEFAULT_BRANCH" ]; then
	if [ "${ZQK_ALLOW_MAIN_COMMIT}" != "1" ]; then
		echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
		echo "❌ [ZQK PRE-COMMIT] FAIL-CLOSED BRANCH PROTECTION VIOLATION" >&2
		echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
		echo "Direct commit to protected branch '$CURRENT_BRANCH' is strictly forbidden." >&2
		echo "" >&2
		echo "All code changes MUST be committed on a topic/feature/integration branch" >&2
		echo "and merged through a validated Pull Request (POL-WORKFLOW-002)." >&2
		echo "" >&2
		echo "Remediation:" >&2
		echo "  1. Switch to a feature/integration branch:" >&2
		echo "     git checkout -b <branch-name>" >&2
		echo "  2. Commit your staged changes there:" >&2
		echo "     git commit -m \"...\"" >&2
		echo "  3. Open a Pull Request once tests and criteria pass:" >&2
		echo "     gh pr create --fill" >&2
		echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
		exit 1
	fi
fi

# 0b. Upstream Base-Synchronization Gate (POL-WORKFLOW-003)
# Any integration/feature branch MUST be rooted on the latest tip of origin/<default>.
# Exception: an active merge commit whose MERGE_HEAD already incorporates origin/<default>
# is the exact operation bringing the branch into sync and must be allowed.
if [ "$CURRENT_BRANCH" != "main" ] && [ "$CURRENT_BRANCH" != "master" ] && [ "$CURRENT_BRANCH" != "$DEFAULT_BRANCH" ]; then
	if git rev-parse --verify "origin/$DEFAULT_BRANCH" >/dev/null 2>&1; then
		BEHIND_COUNT="$(git rev-list --count "HEAD..origin/$DEFAULT_BRANCH" 2>/dev/null || echo "0")"
		if [ "$BEHIND_COUNT" -gt 0 ]; then
			MERGE_INCORPORATES_DEFAULT=0
			MERGE_HEAD_FILE="$(git rev-parse --git-path MERGE_HEAD 2>/dev/null || true)"
			if [ -n "$MERGE_HEAD_FILE" ] && [ -f "$MERGE_HEAD_FILE" ]; then
				while IFS= read -r MERGE_PARENT || [ -n "$MERGE_PARENT" ]; do
					if [ -n "$MERGE_PARENT" ] && git merge-base --is-ancestor "origin/$DEFAULT_BRANCH" "$MERGE_PARENT" >/dev/null 2>&1; then
						MERGE_INCORPORATES_DEFAULT=1
						break
					fi
				done < "$MERGE_HEAD_FILE"
			fi
			if [ "$MERGE_INCORPORATES_DEFAULT" -eq 1 ]; then
				echo "ℹ️  [ZQK PRE-COMMIT] Allowing merge commit on '$CURRENT_BRANCH': MERGE_HEAD already incorporates origin/$DEFAULT_BRANCH (POL-WORKFLOW-003)." >&2
			elif [ "${ZQK_ALLOW_STALE_BASE}" != "1" ]; then
				echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
				echo "❌ [ZQK PRE-COMMIT] FAIL-CLOSED UPSTREAM SYNC VIOLATION (POL-WORKFLOW-003)" >&2
				echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
				echo "Branch '$CURRENT_BRANCH' is behind 'origin/$DEFAULT_BRANCH' by $BEHIND_COUNT commit(s)." >&2
				echo "Committing on a stale base causes PR merge conflicts and triggers redundant 40m CI builds." >&2
				echo "" >&2
				echo "Remediation (bring '$CURRENT_BRANCH' up to date with '$DEFAULT_BRANCH' via merge or rebase, per project policy; e.g. merge without switching branches):" >&2
				echo "  1. git stash push   (merge refuses to run over staged changes)" >&2
				echo "  2. git fetch origin && git merge --no-edit origin/$DEFAULT_BRANCH" >&2
				echo "  3. git stash pop, re-run your tests, then commit again." >&2
				echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
				exit 1
			fi
		fi
	fi
fi

# 0c. Designated Agent Git Identity Gate (#2767)
# Refuse commits from an agent session authored under a non-agent identity.
if [ -n "${ZQK_AGENT_ID:-}" ] || [ -n "${ZQK_HOST_SESSION_ID:-}" ] || [ -n "${ZQK_PARENT_SESSION_ID:-}" ]; then
	WHOAMI_JSON="$("$ZQK_BIN" auth whoami -f json 2>/dev/null || true)"
	if [ -n "$WHOAMI_JSON" ]; then
		EXPECTED_EMAIL="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"git_author_email"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
		EXPECTED_NAME="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"git_author_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
		AUTHOR_EMAIL="${GIT_AUTHOR_EMAIL:-$(git config user.email 2>/dev/null || echo "")}"
		if [ -n "$EXPECTED_EMAIL" ]; then
			ALLOWED_MATCH="0"
			if [ "$AUTHOR_EMAIL" = "$EXPECTED_EMAIL" ]; then
				ALLOWED_MATCH="1"
			elif printf '%s' "$WHOAMI_JSON" | grep -F "\"$AUTHOR_EMAIL\"" >/dev/null 2>&1; then
				ALLOWED_MATCH="1"
			fi
			if [ "$ALLOWED_MATCH" != "1" ]; then
				echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
				echo "❌ [ZQK PRE-COMMIT] AGENT GIT IDENTITY VIOLATION (#2767)" >&2
				echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
				echo "Commit from an agent session cannot be authored under non-agent identity: '$AUTHOR_EMAIL'" >&2
				echo "Expected agent git identity: ${EXPECTED_NAME:-ZQK Agent} <$EXPECTED_EMAIL>" >&2
				echo "" >&2
				echo "Remediation:" >&2
				echo "  Set GIT_AUTHOR_NAME=\"${EXPECTED_NAME:-ZQK Agent}\" GIT_AUTHOR_EMAIL=\"$EXPECTED_EMAIL\"" >&2
				echo "  or configure agent_identity in .zqk/project.yaml." >&2
				echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
				exit 1
			fi
		fi
	fi
fi

# 1. CAS Membrane Integrity Gate (Prevent hand-editing of files past the CAS membrane)
# Any staged file under .zqk/process/**/*.yaml must:
# a) Have its filename match sha256 of its staged content (CAS content-addressable hash invariant)
# b) Not be in a preliminary status (conceptual) - those must remain on the draft plane (.zqk/object_drafts/)
STAGED_CAS_FILES=$(git diff --cached --name-only --diff-filter=ACMR | grep -E '^\.zqk/process/.*\.ya?ml$' || true)
if [ -n "$STAGED_CAS_FILES" ]; then
	SHASUM_CMD=""
	if command -v sha256sum >/dev/null 2>&1; then
		SHASUM_CMD="sha256sum"
	elif command -v shasum >/dev/null 2>&1; then
		SHASUM_CMD="shasum -a 256"
	fi

	for f in $STAGED_CAS_FILES; do
		# Verify preliminary status (conceptual) is prohibited in .zqk/process/ (draft status may be valid in CAS)
		if git show ":$f" 2>/dev/null | grep -E '^[[:space:]]*status:[[:space:]]*["'\'']?conceptual["'\'']?[[:space:]]*$' >/dev/null 2>&1; then
			echo "❌ [ZQK PRE-COMMIT] CAS Membrane Violation: Preliminary status (conceptual) detected in $f"
			echo "   Objects with preliminary status (conceptual) must remain on the draft plane (.zqk/object_drafts/)."
			echo "   Promote the object via '$ZQK_BIN object promote' before committing to CAS."
			exit 1
		fi

		# Verify filename equals sha256 hash of staged content
		base=$(basename "$f" | sed -E 's/\.ya?ml$//')
		if echo "$base" | grep -E '^[0-9a-fA-F]{64}$' >/dev/null 2>&1; then
			if [ -n "$SHASUM_CMD" ]; then
				actual_hash=$(git show ":$f" 2>/dev/null | $SHASUM_CMD | awk '{print $1}')
				if [ "$base" != "$actual_hash" ]; then
					echo "❌ [ZQK PRE-COMMIT] CAS Membrane Violation: Hash mismatch in $f"
					echo "   Expected hash: $base"
					echo "   Actual hash:   $actual_hash"
					echo "   Direct hand-editing of objects past the CAS membrane (.zqk/process/) is strictly prohibited."
					echo "   Use '$ZQK_BIN object update' or CLI mutation commands to update objects cleanly."
					exit 1
				fi
			fi
		fi
	done
fi

is_hook_timeout_failure() {
	rc="$1"
	out_file="$2"
	out_text="$3"
	if [ "$rc" -eq 124 ]; then
		return 0
	fi
	if [ -n "$out_file" ] && [ -f "$out_file" ]; then
		if grep -qiE 'context deadline exceeded|command timed out|idle watchdog deadline' "$out_file"; then
			return 0
		fi
	elif [ -n "$out_text" ]; then
		if printf '%s' "$out_text" | grep -qiE 'context deadline exceeded|command timed out|idle watchdog deadline'; then
			return 0
		fi
	fi
	return 1
}

# 2. Knowledge Kernel CAS & Referential Integrity Gate
if [ -d "$REPO_ROOT/.zqk/process" ]; then
	echo "🔍 [ZQK PRE-COMMIT] Verifying Knowledge Kernel integrity..."
	DEFAULT_TIMEOUT="120s"
	if [ -d "$REPO_ROOT/.zqk/process" ]; then
		CAS_OBJ_COUNT=$(find "$REPO_ROOT/.zqk/process" -type f \( -name "*.yaml" -o -name "*.yml" \) 2>/dev/null | wc -l || echo "0")
		if [ "$CAS_OBJ_COUNT" -gt 1500 ]; then
			DEFAULT_TIMEOUT="180s"
		fi
	fi
	PRECOMMIT_TIMEOUT="${ZQK_SYSTEM_CHECK_TIMEOUT:-${ZQK_PRECOMMIT_TIMEOUT:-$DEFAULT_TIMEOUT}}"
	SYSCHECK_LOG="$(mktemp "${TMPDIR:-/tmp}/zqk-precommit-syscheck.XXXXXX" 2>/dev/null || echo "")"
	SYSCHECK_OUT=""
	SYSCHECK_RC=0
	set +e
	if [ -n "$SYSCHECK_LOG" ]; then
		"$ZQK_BIN" system check --tier 1 --timeout "$PRECOMMIT_TIMEOUT" >"$SYSCHECK_LOG" 2>&1
		SYSCHECK_RC=$?
		cat "$SYSCHECK_LOG"
	else
		SYSCHECK_OUT="$("$ZQK_BIN" system check --tier 1 --timeout "$PRECOMMIT_TIMEOUT" 2>&1)"
		SYSCHECK_RC=$?
		[ -n "$SYSCHECK_OUT" ] && printf '%s\n' "$SYSCHECK_OUT"
	fi
	set -e
	if [ "$SYSCHECK_RC" -ne 0 ]; then
		if is_hook_timeout_failure "$SYSCHECK_RC" "$SYSCHECK_LOG" "$SYSCHECK_OUT"; then
			rm -f "$SYSCHECK_LOG"
			echo "⏱️  [ZQK PRE-COMMIT] Check timed out! System check exceeded $PRECOMMIT_TIMEOUT (exit $SYSCHECK_RC; not a graph integrity failure)." >&2
			echo "   Raise the timeout with ZQK_SYSTEM_CHECK_TIMEOUT=5m (or ZQK_PRECOMMIT_TIMEOUT=5m) or update 'system check' in config/command_timeouts.yaml." >&2
			exit 1
		fi
		rm -f "$SYSCHECK_LOG"
		echo "❌ [ZQK PRE-COMMIT] System check failed! Blocking violations found in kernel graph."
		echo "   Run '$ZQK_BIN system check --details' to inspect and resolve."
		exit 1
	fi
	rm -f "$SYSCHECK_LOG"
fi

# 3. Test-Driven Development (TDD) Definition of Done Verification
if [ -d "$REPO_ROOT/.zqk/process/test_cases" ] || [ -f "$REPO_ROOT/.zqk/state/test_dashboard_lite.json" ]; then
	echo "⚡ [ZQK PRE-COMMIT] Verifying Test Matrix Definition of Done..."
	DOD_LOG="$(mktemp "${TMPDIR:-/tmp}/zqk-precommit-dod.XXXXXX" 2>/dev/null || echo "")"
	DOD_OUT=""
	DOD_RC=0
	set +e
	if [ -n "$DOD_LOG" ]; then
		"$ZQK_BIN" test dashboard --check-dod >"$DOD_LOG" 2>&1
		DOD_RC=$?
		cat "$DOD_LOG"
	else
		DOD_OUT="$("$ZQK_BIN" test dashboard --check-dod 2>&1)"
		DOD_RC=$?
		[ -n "$DOD_OUT" ] && printf '%s\n' "$DOD_OUT"
	fi
	set -e
	if [ "$DOD_RC" -ne 0 ]; then
		if is_hook_timeout_failure "$DOD_RC" "$DOD_LOG" "$DOD_OUT"; then
			SATISFIED_BEFORE_TIMEOUT=0
			if [ -n "$DOD_LOG" ] && [ -f "$DOD_LOG" ]; then
				if grep -q "Definition of Done SATISFIED" "$DOD_LOG" 2>/dev/null; then
					SATISFIED_BEFORE_TIMEOUT=1
				fi
			elif printf '%s' "$DOD_OUT" | grep -q "Definition of Done SATISFIED" 2>/dev/null; then
				SATISFIED_BEFORE_TIMEOUT=1
			fi
			rm -f "$DOD_LOG"
			if [ "$SATISFIED_BEFORE_TIMEOUT" -eq 1 ]; then
				echo "⏱️  [ZQK PRE-COMMIT] Check timed out! Definition of Done check timed out after reporting 'Definition of Done SATISFIED' (exit $DOD_RC; not broken lineage)." >&2
			else
				echo "⏱️  [ZQK PRE-COMMIT] Check timed out! Definition of Done check timed out before completing (exit $DOD_RC; not a broken-lineage failure)." >&2
			fi
			echo "   Raise the timeout with '$ZQK_BIN test dashboard --check-dod --timeout 5m', update 'test dashboard' in config/command_timeouts.yaml, or check ZQK_PRECOMMIT_TIMEOUT." >&2
			exit 1
		fi
		rm -f "$DOD_LOG"
		echo "❌ [ZQK PRE-COMMIT] Definition of Done validation failed! Broken lineage detected."
		echo "   Run '$ZQK_BIN test dashboard' to inspect broken bindings."
		exit 1
	fi
	rm -f "$DOD_LOG"
fi

# 4. Secret & Credential Leak Scanning Gate
# 4a. Unconditional Keystore Private Key Leak Guard (always active, even without scripts/scan-secrets.sh)
STAGED_KEYSTORE_FILES=$(git diff --cached --name-only --diff-filter=ACMR | grep -E '(^\.zqk/keystore/|(^|/)auditor\.priv$)' || true)
if [ -n "$STAGED_KEYSTORE_FILES" ]; then
	echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
	echo "❌ [ZQK PRE-COMMIT] FAIL-CLOSED KEYSTORE PRIVATE KEY LEAK VIOLATION" >&2
	echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
	echo "Refusing to commit private keystore / QA auditor signing key material:" >&2
	echo "$STAGED_KEYSTORE_FILES" | sed 's/^/  - /' >&2
	echo "" >&2
	echo "Private signing keys (.zqk/keystore/auditor.priv) must NEVER be committed to git." >&2
	echo "" >&2
	echo "Remediation:" >&2
	echo "  1. Unstage the key file(s) immediately:" >&2
	echo "     git reset HEAD .zqk/keystore/" >&2
	echo "  2. Ensure '.zqk/keystore/' is listed in .gitignore." >&2
	echo "  3. If this key was ever committed or pushed, rotate it immediately" >&2
	echo "     (see SECURITY.md: 'Rotating the QA Auditor Signing Key')." >&2
	echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
	exit 1
fi
if [ -f "$REPO_ROOT/scripts/scan-secrets.sh" ]; then
	echo "🔒 [ZQK PRE-COMMIT] Scanning repository for credentials and secrets..."
	if ! /bin/sh "$REPO_ROOT/scripts/scan-secrets.sh" "$REPO_ROOT"; then
		echo "❌ [ZQK PRE-COMMIT] Potential secrets detected! Commit aborted."
		exit 1
	fi
else
	echo "ℹ️  [ZQK PRE-COMMIT] [info] Optional scripts/scan-secrets.sh not present; built-in keystore leak guard active."
fi

export PATH="/usr/local/go/bin:/opt/homebrew/bin:$HOME/go/bin:$GOPATH/bin:$PATH"

# 5. Codebase Verification Gate (zqk-vet) & Staged Go Source Hygiene
# Enforces AST hygiene (paths, permissions, CLI names, raw goroutines), tree policing, and invariants.
# NOTE: zqk-vet and internal Go source hygiene only apply to ZQK engine codebases
# (identified by the presence of cmd/zqk-vet/main.go). In consumer/bare repos, this gate is cleanly skipped.
if [ -f "$REPO_ROOT/cmd/zqk-vet/main.go" ]; then
	ZQK_VET_BIN=""

	# Rebuild zqk-vet if missing or if sources/config are newer than the binary
	NEED_VET_BUILD=0
	if [ ! -x "$REPO_ROOT/bin/zqk-vet" ]; then
		NEED_VET_BUILD=1
	elif [ -n "$(find "$REPO_ROOT/cmd/zqk-vet" "$REPO_ROOT/pkg/vet" "$REPO_ROOT/config/gates.yaml" -newer "$REPO_ROOT/bin/zqk-vet" 2>/dev/null)" ]; then
		NEED_VET_BUILD=1
	fi

	if [ "$NEED_VET_BUILD" -eq 1 ]; then
		if command -v go >/dev/null 2>&1; then
			echo "⚙️  [ZQK PRE-COMMIT] Compiling bin/zqk-vet..."
			mkdir -p "$REPO_ROOT/bin"
			go build -trimpath -o "$REPO_ROOT/bin/zqk-vet" "$REPO_ROOT/cmd/zqk-vet" 2>/dev/null || true
		fi
	fi

	if [ -x "$REPO_ROOT/bin/zqk-vet" ]; then
		ZQK_VET_BIN="$REPO_ROOT/bin/zqk-vet"
	elif command -v zqk-vet >/dev/null 2>&1; then
		ZQK_VET_BIN="$(command -v zqk-vet)"
	fi

	if [ -z "$ZQK_VET_BIN" ]; then
		echo "❌ [ZQK PRE-COMMIT] Failed to find or compile zqk-vet verification engine! Aborting commit." >&2
		echo "   Ensure 'go' is installed and available in PATH to compile bin/zqk-vet." >&2
		exit 1
	fi

	echo "🛡️  [ZQK PRE-COMMIT] Running zqk-vet hygiene and tree police checks..."
	VET_SUITES="${ZQK_VET_SUITE:-hygiene,tree_police}"
	if ! "$ZQK_VET_BIN" --suite "$VET_SUITES"; then
		echo "❌ [ZQK PRE-COMMIT] zqk-vet verification failed! Please resolve findings before committing." >&2
		exit 1
	fi

	# 5b. Package README Catalog Drift Gate
	# Adding, removing or renaming pkg/ files without regenerating pkg/README.md fails CI
	# (doc/package_readme_catalog_drift), so the docs suite runs whenever pkg/ is staged.
	STAGED_PKG_CATALOG_FILES=$(git diff --cached --name-only --diff-filter=ACMRD | grep -E '^pkg/(.*\.go|README\.md)$' || true)
	if [ -n "$STAGED_PKG_CATALOG_FILES" ]; then
		echo "🛡️  [ZQK PRE-COMMIT] Running zqk-vet docs suite (pkg/README.md catalog drift)..."
		if ! "$ZQK_VET_BIN" --suite docs; then
			PRIVATE_ZQK="${TMPDIR:-/tmp}/zqk-readme-index-$(basename "$REPO_ROOT")"
			echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
			echo "❌ [ZQK PRE-COMMIT] PACKAGE README CATALOG DRIFT GATE FAILED" >&2
			echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
			echo "zqk-vet docs findings block this commit; CI fails Lint & Format and Unit Tests on them." >&2
			echo "For a stale pkg/README.md catalog (doc/package_readme_catalog_drift):" >&2
			echo "  1. go build -trimpath -o \"$PRIVATE_ZQK\" ./cmd/zqk   (private build; leave shared bin/zqk alone)" >&2
			echo "  2. \"$PRIVATE_ZQK\" system sync-package-readme-index --target pkg" >&2
			echo "  3. git add pkg/README.md" >&2
			echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
			exit 1
		fi
	fi

	# 6. Staged Go Source Hygiene Ratchet Gate
	# Enforces that all newly added or modified Go files strictly use:
	# - goroutinelabels instead of raw 'go func('
	# - pkg/utils/fileutil instead of raw os.WriteFile/ReadFile/MkdirAll
	STAGED_GO_FILES=$(git diff --cached --name-only --diff-filter=ACM | grep '\.go$' || true)
	if [ -n "$STAGED_GO_FILES" ]; then
		RAW_GOROUTINE_VIOLATIONS=0
		FILEUTIL_VIOLATIONS=0
		for gf in $STAGED_GO_FILES; do
			# Skip exemptions (vendor, testdata, goroutinelabels itself, fileutil itself)
			case "$gf" in
				vendor/*|*/testdata/*|testdata/*|pkg/goroutinelabels/*|pkg/utils/fileutil/*)
					continue
					;;
			esac

			# Check for raw goroutines
			if git show ":$gf" 2>/dev/null | grep -E '^[[:space:]]*go[[:space:]]+func\(' >/dev/null 2>&1; then
				echo "❌ [ZQK PRE-COMMIT] Raw goroutine violation in staged file: $gf" >&2
				echo "   Naked 'go func()' is strictly prohibited (POL-CONCURRENCY)." >&2
				echo "   Use goroutinelabels.NewGoroutine(\"<name>\", \"<purpose>\").StartSimple(...) instead." >&2
				RAW_GOROUTINE_VIOLATIONS=$((RAW_GOROUTINE_VIOLATIONS + 1))
			fi

			# Check for direct os filesystem calls instead of fileutil
			if git show ":$gf" 2>/dev/null | grep -E '\bos\.(WriteFile|ReadFile|Mkdir|MkdirAll|RemoveAll)\(' >/dev/null 2>&1; then
				echo "❌ [ZQK PRE-COMMIT] Filesystem abstraction violation in staged file: $gf" >&2
				echo "   Direct standard library 'os.*' filesystem operations prohibited." >&2
				echo "   Use 'github.com/zqk-os/zqk/pkg/utils/fileutil' (e.g. fileutil.WriteFile, fileutil.ReadFile, fileutil.MkdirAll)." >&2
				FILEUTIL_VIOLATIONS=$((FILEUTIL_VIOLATIONS + 1))
			fi
		done

		if [ "$RAW_GOROUTINE_VIOLATIONS" -gt 0 ] || [ "$FILEUTIL_VIOLATIONS" -gt 0 ]; then
			echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
			echo "❌ [ZQK PRE-COMMIT] Staged Go source hygiene gate failed ($RAW_GOROUTINE_VIOLATIONS goroutine, $FILEUTIL_VIOLATIONS filesystem violations)." >&2
			echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
			exit 1
		fi
	fi

	# 7. Gofmt Formatting Ratchet Gate
	# Enforces that all staged Go files are strictly formatted according to gofmt standards.
	if [ -n "$STAGED_GO_FILES" ]; then
		FORMAT_VIOLATIONS=0
		for gf in $STAGED_GO_FILES; do
			# Skip exemptions (vendor, testdata)
			case "$gf" in
				vendor/*|*/testdata/*|testdata/*)
					continue
					;;
			esac

			if [ -f "$gf" ]; then
				if [ -n "$(gofmt -l "$gf" 2>/dev/null)" ]; then
					echo "❌ [ZQK PRE-COMMIT] Formatting violation in staged file: $gf" >&2
					echo "   File is not formatted according to gofmt standards." >&2
					echo "   Remediation: run 'gofmt -w $gf' and stage the changes." >&2
					FORMAT_VIOLATIONS=$((FORMAT_VIOLATIONS + 1))
				fi
			fi
		done

		if [ "$FORMAT_VIOLATIONS" -gt 0 ]; then
			exit 1
		fi
	fi
fi
`

const defaultPrePushHookScript = `#!/bin/sh
#
# Pre-push hook for ZQK
# Fail-closed enforcement for Git branch protection & PR workflow (POL-WORKFLOW-002)
#
# Rules:
# 1. Pushing directly to 'main' or 'master' is strictly prohibited.
# 2. All changes must be pushed to topic/integration/feature branches and merged via Pull Request.
# 3. Can be bypassed ONLY in exceptional manual emergencies via ZQK_ALLOW_MAIN_PUSH=1.

set -e

remote="$1"
url="$2"

# Resolve the repository's default branch without hardcoding 'main':
# 1. Explicit git config zqk.defaultBranch (or ZQK_DEFAULT_BRANCH env override)
# 2. Remote symbolic ref refs/remotes/origin/HEAD (e.g. origin/main -> main)
# 3. Existing origin/main or origin/master remote-tracking ref
# 4. git config init.defaultBranch, falling back to 'main'
DEFAULT_BRANCH="${ZQK_DEFAULT_BRANCH:-}"
if [ -z "$DEFAULT_BRANCH" ]; then
	DEFAULT_BRANCH="$(git config --get zqk.defaultBranch 2>/dev/null || true)"
fi
if [ -z "$DEFAULT_BRANCH" ]; then
	ORIGIN_HEAD_REF="$(git symbolic-ref --quiet --short refs/remotes/origin/HEAD 2>/dev/null || true)"
	case "$ORIGIN_HEAD_REF" in
		origin/*) DEFAULT_BRANCH="${ORIGIN_HEAD_REF#origin/}" ;;
	esac
fi
if [ -z "$DEFAULT_BRANCH" ]; then
	if git rev-parse --verify origin/main >/dev/null 2>&1; then
		DEFAULT_BRANCH="main"
	elif git rev-parse --verify origin/master >/dev/null 2>&1; then
		DEFAULT_BRANCH="master"
	else
		DEFAULT_BRANCH="$(git config --get init.defaultBranch 2>/dev/null || echo "")"
		[ -z "$DEFAULT_BRANCH" ] && DEFAULT_BRANCH="main"
	fi
fi

zero="0000000000000000000000000000000000000000"
PUSHED_OIDS=""

while read -r local_ref local_oid remote_ref remote_oid; do
	# Check if deleting remote ref
	if [ "$local_oid" = "$zero" ]; then
		# Remote branch deletion
		if [ "$remote_ref" = "refs/heads/main" ] || [ "$remote_ref" = "refs/heads/master" ] || [ "$remote_ref" = "refs/heads/$DEFAULT_BRANCH" ]; then
			echo "❌ [ZQK PRE-PUSH] Prohibited: Deleting protected branch '$remote_ref' is forbidden." >&2
			exit 1
		fi
		continue
	fi

	# Target branch is main, master, or configured default branch
	if [ "$remote_ref" = "refs/heads/main" ] || [ "$remote_ref" = "refs/heads/master" ] || [ "$remote_ref" = "refs/heads/$DEFAULT_BRANCH" ]; then
		if [ "${ZQK_ALLOW_MAIN_PUSH}" = "1" ]; then
			echo "⚠️  [ZQK PRE-PUSH] Warning: Direct push to protected branch '$remote_ref' permitted via ZQK_ALLOW_MAIN_PUSH=1." >&2
			continue
		fi

		echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
		echo "❌ [ZQK PRE-PUSH] FAIL-CLOSED BRANCH PROTECTION VIOLATION" >&2
		echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
		echo "Direct push to protected branch '$remote_ref' is strictly forbidden." >&2
		echo "" >&2
		echo "All code changes MUST be submitted via topic/feature/integration branches" >&2
		echo "and merged through a validated Pull Request (POL-WORKFLOW-002)." >&2
		echo "" >&2
		echo "Remediation:" >&2
		echo "  1. Create or switch to an integration/feature branch:" >&2
		echo "     git checkout -b <branch-name>" >&2
		echo "  2. Push your topic branch:" >&2
		echo "     git push -u origin <branch-name>" >&2
		echo "  3. Open a Pull Request on GitHub:" >&2
		echo "     gh pr create --fill" >&2
		echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
		exit 1
	fi

	PUSHED_OIDS="$PUSHED_OIDS $local_oid"
done

# 0b. Upstream Base-Synchronization Gate (POL-WORKFLOW-003)
# Any integration/feature branch push MUST be rooted on the latest tip of origin/<default>.
# origin/<default> is fetched first: a stale local ref would let a behind branch through.
# A failed fetch (offline, auth) only warns; the push itself needs the network anyway.
CURRENT_BRANCH="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo "")"
if [ -z "$PUSHED_OIDS" ] && [ "$CURRENT_BRANCH" != "main" ] && [ "$CURRENT_BRANCH" != "master" ] && [ "$CURRENT_BRANCH" != "$DEFAULT_BRANCH" ]; then
	HEAD_OID="$(git rev-parse HEAD 2>/dev/null || echo "")"
	[ -n "$HEAD_OID" ] && PUSHED_OIDS="$HEAD_OID"
fi
if [ -n "$PUSHED_OIDS" ]; then
	if git config --get remote.origin.url >/dev/null 2>&1; then
		if ! GIT_TERMINAL_PROMPT=0 git fetch --quiet --no-tags origin "+refs/heads/$DEFAULT_BRANCH:refs/remotes/origin/$DEFAULT_BRANCH" >/dev/null 2>&1; then
			echo "⚠️  [ZQK PRE-PUSH] Warning: could not fetch origin $DEFAULT_BRANCH; upstream sync check is using the last-fetched origin/$DEFAULT_BRANCH." >&2
		fi
	fi
	if git rev-parse --verify "origin/$DEFAULT_BRANCH" >/dev/null 2>&1; then
		for oid in $PUSHED_OIDS; do
			BEHIND_COUNT="$(git rev-list --count "$oid..origin/$DEFAULT_BRANCH" 2>/dev/null || echo "0")"
			if [ "$BEHIND_COUNT" -gt 0 ]; then
				if [ "${ZQK_ALLOW_STALE_BASE}" != "1" ]; then
					echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
					echo "❌ [ZQK PRE-PUSH] FAIL-CLOSED UPSTREAM SYNC VIOLATION (POL-WORKFLOW-003)" >&2
					echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
					echo "Pushed commit '$oid' (branch '$CURRENT_BRANCH') is behind 'origin/$DEFAULT_BRANCH' by $BEHIND_COUNT commit(s)." >&2
					echo "Pushing a stale branch causes PR merge conflicts and triggers redundant 40m CI builds." >&2
					echo "" >&2
					echo "Remediation (bring '$CURRENT_BRANCH' up to date with '$DEFAULT_BRANCH' via merge or rebase, per project policy; e.g. merge without switching branches):" >&2
					echo "  1. git fetch origin && git merge --no-edit origin/$DEFAULT_BRANCH" >&2
					echo "  2. Re-run affected tests, then push again." >&2
					echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
					exit 1
				fi
			fi
		done
	fi
fi

# Augment PATH so git GUI clients and subshells find go and tools
export PATH="/usr/local/go/bin:/opt/homebrew/bin:$HOME/go/bin:$GOPATH/bin:$PATH"

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"

# Codebase Verification Gate (zqk-vet)
# Secondary defense: catches any bypass of pre-commit (e.g. git commit --no-verify)
# NOTE: zqk-vet only applies to ZQK engine codebases (identified by presence of cmd/zqk-vet/main.go).
if [ -f "$REPO_ROOT/cmd/zqk-vet/main.go" ]; then
	ZQK_VET_BIN=""
	NEED_VET_BUILD=0
	if [ ! -x "$REPO_ROOT/bin/zqk-vet" ]; then
		NEED_VET_BUILD=1
	elif [ -n "$(find "$REPO_ROOT/cmd/zqk-vet" "$REPO_ROOT/pkg/vet" "$REPO_ROOT/config/gates.yaml" -newer "$REPO_ROOT/bin/zqk-vet" 2>/dev/null)" ]; then
		NEED_VET_BUILD=1
	fi

	if [ "$NEED_VET_BUILD" -eq 1 ]; then
		if command -v go >/dev/null 2>&1; then
			echo "⚙️  [ZQK PRE-PUSH] Compiling bin/zqk-vet..."
			mkdir -p "$REPO_ROOT/bin"
			go build -trimpath -o "$REPO_ROOT/bin/zqk-vet" "$REPO_ROOT/cmd/zqk-vet" 2>/dev/null || true
		fi
	fi

	if [ -x "$REPO_ROOT/bin/zqk-vet" ]; then
		ZQK_VET_BIN="$REPO_ROOT/bin/zqk-vet"
	elif command -v zqk-vet >/dev/null 2>&1; then
		ZQK_VET_BIN="$(command -v zqk-vet)"
	fi

	if [ -n "$ZQK_VET_BIN" ]; then
		echo "🛡️  [ZQK PRE-PUSH] Running zqk-vet verification before push..."
		VET_SUITES="${ZQK_VET_SUITE:-hygiene,tree_police}"
		if ! "$ZQK_VET_BIN" --suite "$VET_SUITES"; then
			echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
			echo "❌ [ZQK PRE-PUSH] CODEBASE VERIFICATION GATE FAILED" >&2
			echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
			echo "Push aborted because zqk-vet detected hygiene or tree police violations." >&2
			echo "Resolve all findings reported above before pushing to remote." >&2
			echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━" >&2
			exit 1
		fi
	fi
fi

if [ -d "$REPO_ROOT/.zqk" ]; then

	# ---------------------------------------------------------------------------
	# Attention-Hailing Mechanism & Project-Specific Pre-Push Batteries
	# ---------------------------------------------------------------------------
	# Projects can register custom push gates without modifying template hooks by:
	# 1. Placing executable scripts in .zqk/hooks/pre-push.d/
	# 2. Or setting ZQK_PRE_PUSH_BATTERY="<command>" in your environment / project config.
	if [ -d "$REPO_ROOT/.zqk/hooks/pre-push.d" ]; then
		for hook in "$REPO_ROOT/.zqk/hooks/pre-push.d"/*; do
			if [ -x "$hook" ]; then
				echo "🛡️  [ZQK PRE-PUSH] Executing project hook: $(basename "$hook")..."
				if ! "$hook"; then
					echo "❌ [ZQK PRE-PUSH] Project hook $hook failed! Push aborted." >&2
					exit 1
				fi
			fi
		done
	elif [ -n "${ZQK_PRE_PUSH_BATTERY:-}" ]; then
		echo "🛡️  [ZQK PRE-PUSH] Executing configured battery: ${ZQK_PRE_PUSH_BATTERY}..."
		if ! eval "${ZQK_PRE_PUSH_BATTERY}"; then
			echo "❌ [ZQK PRE-PUSH] Configured battery failed! Push aborted." >&2
			exit 1
		fi
	fi
fi

exit 0
`

const defaultPrepareCommitMsgHookScript = `#!/bin/sh
#
# Prepare-commit-msg hook for ZQK (#2767)
# Appends agent identity trailers when agent_identity.git_carrier is "trailers" (default).

COMMIT_MSG_FILE="$1"
[ -z "$COMMIT_MSG_FILE" ] && exit 0

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
[ ! -d "$REPO_ROOT/.zqk" ] && exit 0

if [ -z "${ZQK_AGENT_ID:-}" ] && [ -z "${ZQK_HOST_SESSION_ID:-}" ] && [ -z "${ZQK_PARENT_SESSION_ID:-}" ]; then
	exit 0
fi

ZQK_BIN=""
if [ -x "$REPO_ROOT/bin/zqk" ]; then
	ZQK_BIN="$REPO_ROOT/bin/zqk"
elif command -v zqk >/dev/null 2>&1; then
	ZQK_BIN="$(command -v zqk)"
fi
[ -z "$ZQK_BIN" ] && exit 0

WHOAMI_JSON="$(ZQK_PROJECT_ROOT="$REPO_ROOT" "$ZQK_BIN" auth whoami -f json 2>/dev/null || true)"
[ -z "$WHOAMI_JSON" ] && exit 0

CARRIER="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"git_carrier"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
if [ -n "$CARRIER" ] && [ "$CARRIER" != "trailers" ]; then
	exit 0
fi

if grep -q '^ZQK-Account:' "$COMMIT_MSG_FILE" 2>/dev/null; then
	exit 0
fi

ACC="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"account_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
PER="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"persona_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
AGT="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"agent_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
SES="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"session_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
HST="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"host_session_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
PAR="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"parent_session_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"

{
	echo ""
	[ -n "$ACC" ] && echo "ZQK-Account: $ACC"
	[ -n "$PER" ] && echo "ZQK-Persona: $PER"
	[ -n "$AGT" ] && echo "ZQK-Agent: $AGT"
	[ -n "$SES" ] && echo "ZQK-Session: $SES"
	[ -n "$HST" ] && echo "ZQK-Host-Session: $HST"
	[ -n "$PAR" ] && echo "ZQK-Parent-Session: $PAR"
} >> "$COMMIT_MSG_FILE"
exit 0
`

const defaultPostCommitHookScript = `#!/bin/sh
#
# Post-commit hook for ZQK (#2767)
# Records agent identity via git notes (refs/notes/zqk-identity) or kernel state record
# when agent_identity.git_carrier is "notes" or "kernel".

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
[ ! -d "$REPO_ROOT/.zqk" ] && exit 0

if [ -z "${ZQK_AGENT_ID:-}" ] && [ -z "${ZQK_HOST_SESSION_ID:-}" ] && [ -z "${ZQK_PARENT_SESSION_ID:-}" ]; then
	exit 0
fi

ZQK_BIN=""
if [ -x "$REPO_ROOT/bin/zqk" ]; then
	ZQK_BIN="$REPO_ROOT/bin/zqk"
elif command -v zqk >/dev/null 2>&1; then
	ZQK_BIN="$(command -v zqk)"
fi
[ -z "$ZQK_BIN" ] && exit 0

WHOAMI_JSON="$(ZQK_PROJECT_ROOT="$REPO_ROOT" "$ZQK_BIN" auth whoami -f json 2>/dev/null || true)"
[ -z "$WHOAMI_JSON" ] && exit 0

CARRIER="$(printf '%s' "$WHOAMI_JSON" | sed -n 's/.*"git_carrier"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
COMMIT_SHA="$(git rev-parse HEAD 2>/dev/null || true)"
[ -z "$COMMIT_SHA" ] && exit 0

if [ "$CARRIER" = "notes" ]; then
	git notes --ref=refs/notes/zqk-identity add -f -m "$WHOAMI_JSON" "$COMMIT_SHA" >/dev/null 2>&1 || true
elif [ "$CARRIER" = "kernel" ]; then
	OUT_DIR="$REPO_ROOT/.zqk/state/commit_identities"
	mkdir -p "$OUT_DIR"
	printf '{"commit":"%s","carrier":"kernel","identity":%s}\n' "$COMMIT_SHA" "$WHOAMI_JSON" > "$OUT_DIR/$COMMIT_SHA.json"
fi
exit 0
`

// EnsureGitHooks checks if a git repository is present and installs/updates
// the ZQK pre-commit and pre-push hooks into .git/hooks and tools/git-hooks.
func EnsureGitHooks(projectRoot string, logger logging.Logger) error {
	gitDir := filepath.Join(projectRoot, ".git")
	if _, err := fileutil.Stat(gitDir); err != nil {
		return nil //nolint:nilerr // not a git repo, skip cleanly
	}

	toolsDir := filepath.Join(projectRoot, "tools", "git-hooks")
	if err := fileutil.MkdirAll(toolsDir, paths.DirPerm755); err != nil {
		return fmt.Errorf("failed to create tools/git-hooks: %w", err)
	}

	hooksDir := filepath.Join(gitDir, "hooks")
	if err := fileutil.MkdirAll(hooksDir, paths.DirPerm755); err != nil {
		return fmt.Errorf("failed to create .git/hooks: %w", err)
	}

	standardHooks := []struct {
		name     string
		template string
	}{
		{name: "pre-commit", template: defaultPreCommitHookScript},
		{name: "prepare-commit-msg", template: defaultPrepareCommitMsgHookScript},
		{name: "post-commit", template: defaultPostCommitHookScript},
		{name: "pre-push", template: defaultPrePushHookScript},
	}

	for _, h := range standardHooks {
		templatePath := filepath.Join(toolsDir, h.name)
		if _, err := fileutil.Lstat(templatePath); fileutil.IsNotExist(err) {
			if err := writeHookTemplateSafely(templatePath, []byte(h.template)); err != nil {
				return fmt.Errorf("failed to write hook template %s: %w", templatePath, err)
			}
		}

		installedPath := filepath.Join(hooksDir, h.name)
		if _, err := fileutil.Stat(installedPath + disabledHookSuffix); err == nil {
			if logger != nil {
				logging.Fluent(logger).Info(fmt.Sprintf("%s hook is manually disabled (%s.disabled); skipping", h.name, installedPath)).Log()
			}
			continue
		}

		// Install or update if missing, symlinked, or different (#1967).
		if wave5HookNeedsInstall(templatePath, installedPath) {
			if err := installHook(templatePath, installedPath); err != nil {
				return fmt.Errorf("failed to install %s hook: %w", h.name, err)
			}
			if logger != nil {
				logging.Fluent(logger).Info(fmt.Sprintf("Installed %s hook into .git/hooks/%s", h.name, h.name)).Log()
			}
		}
	}

	return nil
}

func wave5HookNeedsInstall(templatePath, installedPath string) bool {
	linfo, lerr := fileutil.Lstat(installedPath)
	if fileutil.IsNotExist(lerr) {
		return true
	}
	if lerr == nil && linfo.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	eq, err := compareFiles(templatePath, installedPath)
	if err != nil {
		logging.LogSwallowedError(err)
		return true
	}
	return !eq
}

// TestDashboardWarmer is a function that warms the test dashboard lite projection from storage.
type TestDashboardWarmer func(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) error

var (
	testDashboardWarmerMu     sync.RWMutex
	globalTestDashboardWarmer TestDashboardWarmer
)

// RegisterTestDashboardWarmer registers a handler to warm the test dashboard lite file.
func RegisterTestDashboardWarmer(warmer TestDashboardWarmer) {
	testDashboardWarmerMu.Lock()
	defer testDashboardWarmerMu.Unlock()
	globalTestDashboardWarmer = warmer
}

// WarmTestDashboard calls the registered test dashboard warmer if available.
func WarmTestDashboard(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) error {
	testDashboardWarmerMu.RLock()
	warmer := globalTestDashboardWarmer
	testDashboardWarmerMu.RUnlock()
	if warmer != nil {
		return warmer(ctx, projectRoot, sp)
	}
	return nil
}
