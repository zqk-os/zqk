package paths

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/gitconstants"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ResolveProjectRoot returns the project root using a single, explicit precedence so callers
// are always sure which root is in use. Use this everywhere project root is needed.
//
// Terminology: "Workspace root" = topmost directory containing .zqk (where .zqk/current_root lives).
// "Project root" = the directory used for this run (may be workspace root or a nested root).
//
// Precedence:
//  1. ZQK_PROJECT_ROOT — explicit production root (scripting, multi-repo)
//  2. ZQK_TEST_ROOT — explicit test root (test isolation)
//  3. Persisted current root — workspace's .zqk/current_root
//  4. FindNearestProjectRoot(startPath) — CWD-based discovery (walk up; nearest .zqk after filtering)
//
// When either env var is set, it is used and CWD/persisted are skipped for that process.
func resolveExplicitRootEnv(v string) string {
	abs := v
	if a, err := filepath.Abs(v); err == nil {
		abs = a
	}
	if IsManagedAgentWorktreePath(abs) {
		if settingsRoot := LoadBrandSettingsProjectRoot(abs); settingsRoot != "" && !IsManagedAgentWorktreePath(settingsRoot) {
			return settingsRoot
		}
		if main, err := AgentWorktreeMainRepo(abs); err == nil && IsValidProjectRoot(main) {
			return main
		}
		return ""
	}
	return abs
}

func ResolveProjectRoot(startPath string) string {
	if v := zqkenv.ProjectRoot().Get(); v != emptyValue {
		return resolveExplicitRootEnv(v)
	}
	if v := zqkenv.TestRoot().Get(); v != emptyValue {
		return resolveExplicitRootEnv(v)
	}
	if workspaceRoot := FindWorkspaceRoot(startPath); workspaceRoot != emptyValue {
		if r := ReadPersistedCurrentRoot(workspaceRoot); r != emptyValue {
			return r
		}
		return workspaceRoot
	}
	root := FindNearestProjectRoot(startPath)
	if root != "" && IsManagedAgentWorktreePath(root) {
		if settingsRoot := LoadBrandSettingsProjectRoot(root); settingsRoot != "" && !IsManagedAgentWorktreePath(settingsRoot) {
			return settingsRoot
		}
		if main, err := AgentWorktreeMainRepo(root); err == nil && IsValidProjectRoot(main) {
			return main
		}
		return ""
	}
	if root == "" {
		if wtRoot := FindWorktreeProjectRoot(startPath); wtRoot != "" {
			return wtRoot
		}
	}
	return root
}

// FindWorkspaceRoot returns the topmost canonical directory (walking up from startPath) that contains .zqk.
// If none is found and startPath is in a linked git worktree, it returns the main repository root.
// Invariant: project roots must not be nested, so topmost workspace root always takes precedence.
func FindWorkspaceRoot(startPath string) string {
	dir, err := filepath.Abs(startPath)
	if err != nil {
		dir = startPath
	}
	var topmost string
	for {
		if _, err := fileutil.Stat(filepath.Join(dir, ProjectDataDir)); err == nil {
			if !isIgnoredNestedProjectRoot(dir) {
				topmost = dir
			}
		}
		gitEntry := filepath.Join(dir, GitWorktreeMetadataEntry)
		st, gitErr := fileutil.Stat(gitEntry)
		if gitErr == nil && !st.IsDir() && topmost == "" {
			if wtRoot := resolveGitWorktreeFile(dir, gitEntry); wtRoot != "" {
				return wtRoot
			}
		}
		if gitBoundaryStopsWalk(dir, gitErr == nil, gitErr == nil && st.IsDir()) {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if topmost != "" {
		return topmost
	}
	return emptyValue
}

// ReadPersistedCurrentRoot reads workspace's .zqk/current_root and returns the project root path if valid.
func ReadPersistedCurrentRoot(workspaceRoot string) string {
	path := filepath.Join(workspaceRoot, ProjectDataDir, CurrentRootFile)
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return ""
	}
	content := strings.TrimSpace(string(data))
	if content == emptyValue {
		return ""
	}
	var resolved string
	if filepath.IsAbs(content) {
		resolved = filepath.Clean(content)
	} else {
		resolved = filepath.Clean(filepath.Join(workspaceRoot, content))
	}
	workspaceAbs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		fileutil.ObserveSwallowedError(err)
		return ""
	}
	resolvedAbs, err := filepath.Abs(resolved)
	if err != nil {
		return ""
	}
	if !UnderProjectRoot(workspaceAbs, resolvedAbs) {
		return ""
	}
	if !IsValidProjectRoot(resolvedAbs) {
		return ""
	}
	return resolvedAbs
}

// IsValidProjectRoot returns true if dir contains .zqk (the project/workspace marker)
// and is not an ignored root (such as system root, temp directories, or user home).
func IsValidProjectRoot(dir string) bool {
	if isIgnoredNestedProjectRoot(dir) {
		return false
	}
	_, err := fileutil.Stat(filepath.Join(dir, ProjectDataDir))
	return err == nil
}

func isIgnoredNestedProjectRoot(dir string) bool {
	d := filepath.Clean(dir)
	if d == "/" || d == "." || d == "/tmp" || d == "/var/tmp" || d == "/private/tmp" || d == "/private/var/tmp" || d == "/var/folders" || d == "/private/var/folders" {
		return true
	}
	// User home directory can contain ~/.zqk for global config/credentials, but is never a project root.
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := filepath.Clean(home)
		if d == cleanHome {
			return true
		}
		if evalHome, err := filepath.EvalSymlinks(cleanHome); err == nil && d == filepath.Clean(evalHome) {
			return true
		}
	}
	// System temporary directory and its ancestors can never be valid project roots
	tempDir := filepath.Clean(os.TempDir())
	evalTemp := tempDir
	if et, err := filepath.EvalSymlinks(tempDir); err == nil {
		evalTemp = filepath.Clean(et)
	}
	evalD := d
	if ed, err := filepath.EvalSymlinks(d); err == nil {
		evalD = filepath.Clean(ed)
	}

	if d == tempDir || d == evalTemp || evalD == tempDir || evalD == evalTemp {
		return true
	}
	for p := tempDir; p != "/" && p != "." && p != filepath.Dir(p); p = filepath.Dir(p) {
		if d == p || evalD == p {
			return true
		}
	}
	for p := evalTemp; p != "/" && p != "." && p != filepath.Dir(p); p = filepath.Dir(p) {
		if d == p || evalD == p {
			return true
		}
	}
	slash := filepath.ToSlash(d)
	for _, part := range strings.Split(slash, "/") {
		if part == "testdata" || strings.HasPrefix(part, ".tmp") {
			return true
		}
	}
	if filepath.Base(d) == "system" {
		d = filepath.Dir(d)
		if filepath.Base(d) == "zqk" {
			d = filepath.Dir(d)
			return filepath.Base(d) == "cmd"
		}
	}
	return false
}

// FindNearestProjectRoot discovers a project root by walking up from startPath and collecting every
// directory that contains .zqk. It skips ignored nested markers (cmd/zqk/system/.zqk), then returns
// the nearest remaining candidate (closest to startPath).
func FindNearestProjectRoot(startPath string) string {
	dir, err := filepath.Abs(startPath)
	if err != nil {
		dir = startPath
	}
	var candidates []string
	for {
		if _, err := fileutil.Stat(filepath.Join(dir, ProjectDataDir)); err == nil {
			candidates = append(candidates, dir)
		}
		gitEntry := filepath.Join(dir, GitWorktreeMetadataEntry)
		st, gitErr := fileutil.Stat(gitEntry)
		if gitErr == nil && !st.IsDir() && len(candidates) == 0 {
			if wtRoot := resolveGitWorktreeFile(dir, gitEntry); wtRoot != "" {
				return wtRoot
			}
		}
		if gitBoundaryStopsWalk(dir, gitErr == nil, gitErr == nil && st.IsDir()) {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	var topmostCandidate string
	for _, c := range candidates {
		if !isIgnoredNestedProjectRoot(c) {
			topmostCandidate = c
		}
	}
	if topmostCandidate != "" {
		return topmostCandidate
	}
	if wtRoot := FindWorktreeProjectRoot(startPath); wtRoot != "" {
		return wtRoot
	}
	return ""
}

// gitBoundaryStopsWalk reports whether dir ends project-root discovery.
// A linked worktree (.git file) always stops. A checkout stops only when it
// already has its own .zqk. A nested clone with no kernel does not stop the
// walk, so the parent project stays visible.
func gitBoundaryStopsWalk(dir string, hasGit, gitIsDir bool) bool {
	if !hasGit {
		return false
	}
	if !gitIsDir {
		return true
	}
	if _, err := fileutil.Stat(filepath.Join(dir, ProjectDataDir)); err != nil {
		return false
	}
	return !isIgnoredNestedProjectRoot(dir)
}

// FindWorktreeProjectRoot attempts to locate the parent repository's project root containing .zqk
// when startPath is within a linked git worktree (where .git is a file referencing the main repo).
func FindWorktreeProjectRoot(startPath string) string {
	dir, err := filepath.Abs(startPath)
	if err != nil {
		dir = startPath
	}
	for {
		gitEntry := filepath.Join(dir, GitWorktreeMetadataEntry)
		st, err := fileutil.Stat(gitEntry)
		if err == nil {
			if !st.IsDir() {
				// .git is a file -> linked git worktree
				if mainRoot := resolveGitWorktreeFile(dir, gitEntry); mainRoot != "" {
					return mainRoot
				}
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func resolveGitWorktreeFile(worktreeDir, gitFilePath string) string {
	b, err := fileutil.ReadFile(gitFilePath)
	if err != nil {
		return ""
	}
	content := strings.TrimSpace(string(b))
	const prefix = "gitdir:"
	if !strings.HasPrefix(strings.ToLower(content), prefix) {
		return ""
	}
	gitDirPath := strings.TrimSpace(content[len(prefix):])
	if !filepath.IsAbs(gitDirPath) {
		gitDirPath = filepath.Clean(filepath.Join(worktreeDir, gitDirPath))
	} else {
		gitDirPath = filepath.Clean(gitDirPath)
	}

	// 1. Check commondir inside gitDirPath
	commondirPath := filepath.Join(gitDirPath, "commondir")
	if cdata, err := fileutil.ReadFile(commondirPath); err == nil {
		commonRel := strings.TrimSpace(string(cdata))
		mainGitDir := filepath.Clean(filepath.Join(gitDirPath, commonRel))
		mainRepo := filepath.Dir(mainGitDir)
		if IsValidProjectRoot(mainRepo) {
			return mainRepo
		}
	}

	// 2. Structural path convention: .git/worktrees/<name>
	// Walking up two levels gets to .git, three levels gets to repo root
	parentGit := filepath.Dir(filepath.Dir(gitDirPath))
	if filepath.Base(parentGit) == GitWorktreeMetadataEntry {
		mainRepo := filepath.Dir(parentGit)
		if IsValidProjectRoot(mainRepo) {
			return mainRepo
		}
	}

	// 3. Fallback: try git rev-parse --git-common-dir
	if main, err := gitCommonWorkingTree(worktreeDir); err == nil && IsValidProjectRoot(main) {
		return main
	}

	return ""
}

// GitToplevel returns the top-level working tree directory for dir via
// `git rev-parse --show-toplevel`, or "" if dir is not inside a git worktree.
func GitToplevel(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	cmd := execwrap.Command(gitconstants.BinaryGit, gitconstants.SubcmdRevParse, "--show-toplevel")
	cmd.Dir = abs
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	top := strings.TrimSpace(string(out))
	if top == "" {
		return ""
	}
	return filepath.Clean(top)
}

func sameCanonicalPath(a, b string) bool {
	norm := func(p string) string {
		abs, err := filepath.Abs(p)
		if err == nil {
			p = abs
		}
		if eval, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Clean(eval)
		}
		return filepath.Clean(p)
	}
	return norm(a) == norm(b)
}

// ValidateProjectRootResolution fails loudly when the resolved project root
// contradicts an explicit ZQK_PROJECT_ROOT override or escapes a linked git
// worktree that owns its own .zqk directory.
func ValidateProjectRootResolution(startPath, resolvedRoot string) error {
	if resolvedRoot == "" {
		return nil
	}
	if envRoot := strings.TrimSpace(zqkenv.ProjectRoot().Get()); envRoot != "" {
		if !IsManagedAgentWorktreePath(envRoot) && !sameCanonicalPath(envRoot, resolvedRoot) {
			return errfmt.Errorf("resolved project root %q does not match ZQK_PROJECT_ROOT %q", resolvedRoot, envRoot)
		}
		return nil
	}
	if strings.TrimSpace(zqkenv.TestRoot().Get()) != "" {
		return nil
	}
	if top := GitToplevel(startPath); top != "" && isLinkedGitWorktreePath(top) && IsValidProjectRoot(top) && !IsManagedAgentWorktreePath(top) {
		if !sameCanonicalPath(top, resolvedRoot) {
			return errfmt.Errorf("resolved project root %q escaped linked git worktree %q", resolvedRoot, top)
		}
	}
	return nil
}
