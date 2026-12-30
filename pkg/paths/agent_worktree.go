package paths

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/gitconstants"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const agentWorktreeTempBucket = "zqk-worktrees"

// AgentWorktreeDir returns an isolated git-worktree path for taskID that is
// **not** under projectRoot. Default: $TMPDIR/zqk-worktrees/<repo-key>/<taskID>.
// Override base with env AgentWorktreeRoot (brand-prefixed); in-project
// overrides are ignored so Studio load cannot fork-bomb the kernel tree.
// Kernel: POL-AGENT-WORKTREE-ISOLATION-001. TRACK
// AgentWorktreeContainer is the parent directory that holds per-task worktrees.
func AgentWorktreeContainer(projectRoot string) string {
	absRoot, err := filepath.Abs(strings.TrimSpace(projectRoot))
	if err != nil || absRoot == "" {
		absRoot = projectRoot
	}
	if override := strings.TrimSpace(zqkenv.AgentWorktreeRoot().Get()); override != "" {
		if !pathUnderRoot(absRoot, override) {
			return override
		}
	}
	return filepath.Join(fileutil.TempDir(), agentWorktreeTempBucket, worktreeRepoKey(absRoot))
}

func sanitizeWorktreeTaskID(taskID string) string {
	id := strings.TrimSpace(taskID)
	if id == "" {
		return "unnamed"
	}
	replacer := strings.NewReplacer("/", "_", "\\", "_", "\x00", "_", "..", "_")
	id = strings.TrimSpace(replacer.Replace(id))
	if id == "" || id == "." || id == ".." {
		return "unnamed"
	}
	return id
}

// AgentWorktreeDir returns an isolated git-worktree path for taskID that is
// **not** under projectRoot. Default: $TMPDIR/zqk-worktrees/<repo-key>/<taskID>.
func AgentWorktreeDir(projectRoot, taskID string) string {
	return filepath.Join(AgentWorktreeContainer(projectRoot), sanitizeWorktreeTaskID(taskID))
}

// AgentWorktreeLookupDirs is the isolated path plus the legacy in-tree location
// so teardown/fail-closed still sees old .zqk/worktrees trees.
func AgentWorktreeLookupDirs(projectRoot, taskID string) []string {
	id := sanitizeWorktreeTaskID(taskID)
	isolated := AgentWorktreeDir(projectRoot, id)
	legacy := filepath.Join(projectRoot, ProjectDataDir, "worktrees", id)
	if filepath.Clean(legacy) == filepath.Clean(isolated) {
		return []string{isolated}
	}
	return []string{isolated, legacy}
}

func worktreeRepoKey(absRoot string) string {
	sum := sha256.Sum256([]byte(absRoot))
	base := filepath.Base(absRoot)
	if base == "." || base == string(filepath.Separator) || base == "" {
		base = "repo"
	}
	return base + "-" + hex.EncodeToString(sum[:4])
}

func pathUnderRoot(root, p string) bool {
	absP, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, absP)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(fileutil.PathSeparator))
}

// IsManagedAgentWorktreePath reports whether path p is an orchestrator-managed
// isolated agent-task worktree (under zqk-worktrees, .zqk/worktrees,
// ZQK_AGENT_WORKTREE_ROOT, /tmp/ATK-*, or a linked git worktree explicitly
// seated to a parent kernel via config/zqk-local.yaml).
// Unlike IsAgentWorktreePath, this returns false for standalone linked git
// worktrees created via `git worktree add` so ZQK_PROJECT_ROOT and CWD-based
// root discovery honor them directly.
func IsManagedAgentWorktreePath(p string) bool {
	cleanP := filepath.Clean(strings.TrimSpace(p))
	if cleanP == "" || cleanP == "." {
		return false
	}
	if isAgentWorktreeBucketPath(cleanP) {
		return true
	}
	if isLinkedGitWorktreePath(cleanP) {
		if seated := LoadBrandSettingsProjectRoot(cleanP); seated != "" && filepath.Clean(seated) != cleanP {
			return true
		}
	}
	return false
}

func isAgentWorktreeBucketPath(cleanP string) bool {
	sep := string(filepath.Separator)
	if strings.Contains(cleanP, sep+agentWorktreeTempBucket+sep) || strings.HasSuffix(cleanP, sep+agentWorktreeTempBucket) {
		return true
	}
	if strings.Contains(cleanP, sep+ProjectDataDir+sep+"worktrees"+sep) || strings.HasSuffix(cleanP, sep+ProjectDataDir+sep+"worktrees") {
		return true
	}
	if override := strings.TrimSpace(zqkenv.AgentWorktreeRoot().Get()); override != "" {
		if pathUnderRoot(override, cleanP) {
			return true
		}
	}
	tempBucket := filepath.Join(fileutil.TempDir(), agentWorktreeTempBucket)
	if pathUnderRoot(tempBucket, cleanP) {
		return true
	}
	base := filepath.Base(cleanP)
	if strings.HasPrefix(base, "ATK-") || strings.HasPrefix(base, "atk-") {
		if pathUnderRoot(fileutil.TempDir(), cleanP) || pathUnderRoot("/tmp", cleanP) || pathUnderRoot("/private/tmp", cleanP) || pathUnderRoot("/var/tmp", cleanP) {
			return true
		}
	}
	slash := filepath.ToSlash(cleanP)
	if strings.Contains(slash, "/ATK-") || strings.Contains(slash, "/atk-") {
		if strings.HasPrefix(slash, "/tmp/") || strings.HasPrefix(slash, "/private/tmp/") || strings.HasPrefix(slash, "/var/tmp/") || pathUnderRoot(fileutil.TempDir(), cleanP) {
			return true
		}
	}
	return false
}

// IsAgentWorktreePath reports whether path p is an isolated agent worktree directory
// or a linked git worktree.
func IsAgentWorktreePath(p string) bool {
	cleanP := filepath.Clean(strings.TrimSpace(p))
	if cleanP == "" || cleanP == "." {
		return false
	}
	if isAgentWorktreeBucketPath(cleanP) {
		return true
	}
	return isLinkedGitWorktreePath(cleanP)
}

const (
	gitDirPointerPrefix = "gitdir:"
	gitWorktreesSegment = "/worktrees/"
)

// isLinkedGitWorktreePath walks up from p to detect any linked git worktree
// in a vendor-neutral way: a linked worktree root has a regular `.git` file
// whose content begins with `gitdir:` and points into a `/worktrees/` metadata
// directory. A primary repository checkout has a `.git` directory instead.
func isLinkedGitWorktreePath(p string) bool {
	dir := p
	if info, err := fileutil.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		gitEntry := filepath.Join(dir, GitWorktreeMetadataEntry)
		if info, err := fileutil.Stat(gitEntry); err == nil {
			if info.IsDir() {
				// Primary repository checkout (.git directory), not a linked worktree.
				return false
			}
			return isLinkedWorktreeGitFile(gitEntry)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func isLinkedWorktreeGitFile(gitFilePath string) bool {
	data, err := fileutil.ReadFile(gitFilePath)
	if err != nil {
		return false
	}
	line := strings.TrimSpace(string(data))
	if len(line) < len(gitDirPointerPrefix) || !strings.EqualFold(line[:len(gitDirPointerPrefix)], gitDirPointerPrefix) {
		return false
	}
	target := strings.TrimSpace(line[len(gitDirPointerPrefix):])
	if target == "" {
		return false
	}
	normalized := filepath.ToSlash(target)
	return strings.Contains(normalized, gitWorktreesSegment)
}

// AgentWorktreeMainRepo returns the studio git checkout bound to this
// isolated worktree. Worktrees are not nested under the project; parent
// directory hops are not a valid mapping (POL-AGENT-WORKTREE-ISOLATION-001).
// Resolve order: seated kernel in worktree local config, then git common-dir.
func AgentWorktreeMainRepo(worktreeRoot string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(worktreeRoot))
	if clean == "" || clean == "." {
		return "", errfmt.Errorf("empty worktree root")
	}
	if seated := LoadBrandSettingsProjectRoot(clean); seated != "" && !IsAgentWorktreePath(seated) {
		return seated, nil
	}
	main, err := gitCommonWorkingTree(clean)
	if err != nil {
		return "", err
	}
	if IsAgentWorktreePath(main) {
		return "", errfmt.Errorf("git common dir resolved to another worktree (%s); refuse parent-dir guess", main)
	}
	return main, nil
}

func gitCommonWorkingTree(worktreeRoot string) (string, error) {
	cmd := execwrap.Command(gitconstants.BinaryGit, gitconstants.SubcmdRevParse, gitconstants.FlagGitCommonDir)
	cmd.Dir = worktreeRoot
	out, err := cmd.Output()
	if err != nil {
		return "", errfmt.Newf("resolve studio checkout from worktree %s", worktreeRoot).Wrap(err)
	}
	common := strings.TrimSpace(string(out))
	if common == "" {
		return "", errfmt.Errorf("git %s returned empty for %s", gitconstants.FlagGitCommonDir, worktreeRoot)
	}
	if !filepath.IsAbs(common) {
		common = filepath.Clean(filepath.Join(worktreeRoot, common))
	} else {
		common = filepath.Clean(common)
	}
	if filepath.Base(common) == GitWorktreeMetadataEntry {
		return filepath.Dir(common), nil
	}
	return common, nil
}

// BootstrapWorktreeConfig writes config/zqk-local.yaml in worktreeDir
// binding kernel_state.project_root and paths.project_root to the absolute seated kernel,
// and marks config/zqk-local.yaml as assume-unchanged so it remains clean in porcelain status.
func BootstrapWorktreeConfig(worktreeDir, seatedProjectRoot string) error {
	seatedAbs, err := filepath.Abs(strings.TrimSpace(seatedProjectRoot))
	if err != nil || seatedAbs == "" {
		seatedAbs = seatedProjectRoot
	}
	cfgDir := filepath.Join(worktreeDir, ConfigDir)
	if err := fileutil.EnsureDir(cfgDir); err != nil {
		return err
	}
	configPath := filepath.Join(cfgDir, ZqkLocalConfigFileName)
	content := "# Worktree seated kernel configuration\nkernel_state:\n  project_root: " + seatedAbs + "\npaths:\n  project_root: " + seatedAbs + "\n"
	if err := fileutil.WriteStandardFile(configPath, []byte(content)); err != nil {
		return err
	}
	AssumeUnchangedWorktreeConfig(worktreeDir)
	return nil
}

// AssumeUnchangedWorktreeConfig marks config/zqk-local.yaml as assume-unchanged in git
// within worktreeDir so that local worktree configuration does not appear in git status --porcelain.
func AssumeUnchangedWorktreeConfig(worktreeDir string) {
	relConfig := WorktreeLocalConfigRel()
	cmd := execwrap.Command("git", "update-index", "--assume-unchanged", relConfig)
	cmd.Dir = worktreeDir
	if err := cmd.Run(); err != nil {
		fileutil.ObserveSwallowedError(err)
	}
}

// BootstrapWorktreeSettings binds worktreeDir to seatedProjectRoot by calling BootstrapWorktreeConfig.
func BootstrapWorktreeSettings(worktreeDir, seatedProjectRoot string) error {
	return BootstrapWorktreeConfig(worktreeDir, seatedProjectRoot)
}
