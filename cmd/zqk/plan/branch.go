package plan

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/gitconstants"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
	"github.com/zqk-os/zqk/pkg/workflow/batchdag"
)

const (
	subcmdSymbolicRef    = "symbolic-ref"
	flagConfigGet        = "--get"
	configInitDefault    = "init.defaultBranch"
	remoteOriginHeadRef  = "refs/remotes/origin/HEAD"
	originHeadShort      = "origin/HEAD"
	originMainRef        = "origin/main"
	originMasterRef      = "origin/master"
	localMainRef         = "main"
	localMasterRef       = "master"
	ambientStateSubdir   = "ambient"
	ambientDaemonPIDFile = "daemon.pid"
	mcpDaemonPIDPrefix   = "daemon-"
	mcpDaemonPIDSuffix   = ".pid"
)

// PlanBranchOptions configures provisioning of a Priority Plan integration branch.
type PlanBranchOptions struct {
	PlanID       string
	BaseRef      string
	RepoDir      string
	WorktreePath string
	DryRun       bool
	NoFetch      bool
	Checkout     bool
	Force        bool
}

// PlanBranchResult describes the outcome (or planned actions in --dry-run) of `zqk plan branch`.
type PlanBranchResult struct {
	PlanID       string   `json:"plan_id" yaml:"plan_id"`
	Branch       string   `json:"branch" yaml:"branch"`
	BaseRef      string   `json:"base_ref" yaml:"base_ref"`
	BaseCommit   string   `json:"base_commit,omitempty" yaml:"base_commit,omitempty"`
	WorktreePath string   `json:"worktree_path,omitempty" yaml:"worktree_path,omitempty"`
	Action       string   `json:"action" yaml:"action"`
	DryRun       bool     `json:"dry_run" yaml:"dry_run"`
	Fetched      bool     `json:"fetched" yaml:"fetched"`
	Commands     []string `json:"commands" yaml:"commands"`
}

func readPlanBaseAndDryRun(cmd *cobra.Command, flags *clipkg.FlagBag) (string, bool) {
	return flags.String(cmd, "base"), flags.Bool(cmd, "dry-run")
}

func resolvePlanRepoDir() (string, error) {
	if repoDir := paths.ResolveProjectRoot("."); repoDir != "" {
		return repoDir, nil
	}
	cwd, err := fileutil.Getwd()
	if err != nil {
		return "", errfmt.Newf("resolve working directory").Wrap(err)
	}
	return cwd, nil
}

// NewBranchCmd creates the `zqk plan branch <PRI-ID>` subcommand.
func NewBranchCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewPlanBranchCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return errfmt.Errorf("plan ID argument is required")
		}
		var flags clipkg.FlagBag
		baseRef, dryRun := readPlanBaseAndDryRun(cmd, &flags)
		noFetch := flags.Bool(cmd, "no-fetch")
		checkout := flags.Bool(cmd, "checkout")
		worktreePath := flags.String(cmd, "worktree")
		force := flags.Bool(cmd, "force")
		if err := flags.Err(); err != nil {
			return err
		}
		repoDir, err := resolvePlanRepoDir()
		if err != nil {
			return err
		}
		res, err := ProvisionPlanBranch(cmd.Context(), PlanBranchOptions{
			PlanID:       args[0],
			BaseRef:      baseRef,
			RepoDir:      repoDir,
			WorktreePath: worktreePath,
			DryRun:       dryRun,
			NoFetch:      noFetch,
			Checkout:     checkout,
			Force:        force,
		})
		if err != nil {
			return err
		}
		if format := cli.GetFormat(cmd); format != "" {
			return cli.FormatOutput(cmd, res)
		}
		return cli.WriteOutput(cmd, []byte(formatPlanBranchText(res)))
	}
	return cmd
}

// ProvisionPlanBranch fetches the remote base ref (when applicable) and creates
// `integration/<PlanID>` from the base commit tip without mutating the primary
// working tree by default. Callers may opt into `--worktree <path>` to create an
// isolated worktree or `--checkout` to switch the primary working tree (guarded
// against running project daemons and tracked `.zqk/` diffs unless `--force`).
func ProvisionPlanBranch(ctx context.Context, opts PlanBranchOptions) (*PlanBranchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	planID := strings.TrimSpace(opts.PlanID)
	if err := validatePlanIDForBranch(planID); err != nil {
		return nil, err
	}
	worktreePath := strings.TrimSpace(opts.WorktreePath)
	if worktreePath != "" {
		if err := validateWorktreePath(worktreePath); err != nil {
			return nil, err
		}
	}
	if opts.Checkout && worktreePath != "" {
		return nil, errfmt.Errorf("--checkout and --worktree cannot be used together")
	}
	repoDir := strings.TrimSpace(opts.RepoDir)
	if repoDir == "" {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return nil, errfmt.Newf("resolve repository directory").Wrap(err)
		}
		repoDir = cwd
	}

	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" {
		detected, err := detectTrunkBaseRef(ctx, repoDir)
		if err != nil {
			return nil, err
		}
		baseRef = detected
	}
	if err := validateBaseRef(baseRef); err != nil {
		return nil, err
	}

	branchName := batchdag.PlanBranchName(planID)
	res := &PlanBranchResult{
		PlanID:   planID,
		Branch:   branchName,
		BaseRef:  baseRef,
		DryRun:   opts.DryRun,
		Commands: []string{},
	}

	remote, remoteBranch, hasRemotePrefix := splitRemoteRef(baseRef)
	if hasRemotePrefix && (strings.HasPrefix(remote, "-") || strings.HasPrefix(remoteBranch, "-")) {
		return nil, errfmt.Errorf("invalid base ref %q: remote and branch segments must not start with '-'", baseRef)
	}
	remoteExists := false
	if hasRemotePrefix && !opts.NoFetch {
		remoteExists = gitRemoteExists(ctx, repoDir, remote)
	}

	if remoteExists {
		fetchCmd := fmt.Sprintf("git fetch %s %s", remote, remoteBranch)
		res.Commands = append(res.Commands, fetchCmd)
		if !opts.DryRun {
			if out, err := runGit(ctx, repoDir, gitconstants.SubcmdFetch, "--", remote, remoteBranch); err != nil {
				return nil, errfmt.Errorf("failed to fetch %s/%s: %v (%s)", remote, remoteBranch, err, strings.TrimSpace(out))
			}
			res.Fetched = true
		}
	}

	baseCommit, err := resolveGitCommit(ctx, repoDir, baseRef)
	if err != nil {
		return nil, errfmt.Errorf("base ref %q could not be resolved: %v (pass --base <ref> to specify an existing ref)", baseRef, err)
	}
	res.BaseCommit = baseCommit

	existsLocally := gitLocalBranchExists(ctx, repoDir, branchName)

	if worktreePath != "" {
		return provisionPlanWorktree(ctx, repoDir, branchName, baseRef, worktreePath, existsLocally, opts.DryRun, res)
	}
	if opts.Checkout {
		return provisionPlanCheckout(ctx, repoDir, branchName, baseRef, existsLocally, opts.DryRun, opts.Force, res)
	}
	return provisionPlanRefOnly(ctx, repoDir, branchName, baseRef, existsLocally, opts.DryRun, res)
}

func validateBaseRef(ref string) error {
	if ref == "" {
		return errfmt.Errorf("base ref cannot be empty")
	}
	if strings.HasPrefix(ref, "-") {
		return errfmt.Errorf("invalid base ref %q: must not start with '-'", ref)
	}
	if strings.Contains(ref, "..") || strings.ContainsAny(ref, " \t\r\n\x00") {
		return errfmt.Errorf("invalid base ref %q: contains forbidden characters or '..'", ref)
	}
	return nil
}

func validateWorktreePath(path string) error {
	if strings.HasPrefix(path, "-") {
		return errfmt.Errorf("invalid --worktree path %q: must not start with '-'", path)
	}
	if strings.ContainsAny(path, "\r\n\x00") {
		return errfmt.Errorf("invalid --worktree path %q: contains control characters", path)
	}
	return nil
}

func provisionPlanRefOnly(
	ctx context.Context,
	repoDir, branchName, baseRef string,
	existsLocally, dryRun bool,
	res *PlanBranchResult,
) (*PlanBranchResult, error) {
	if existsLocally {
		if dryRun {
			res.Action = "dry_run_exists"
			return res, nil
		}
		res.Action = "exists"
		return res, nil
	}

	branchCmd := fmt.Sprintf("git branch %s %s", branchName, baseRef)
	res.Commands = append(res.Commands, branchCmd)
	if dryRun {
		res.Action = "dry_run_create"
		return res, nil
	}
	if out, err := runGit(ctx, repoDir, gitconstants.SubcmdBranch, branchName, baseRef); err != nil {
		return nil, errfmt.Errorf("failed to create branch ref %s from %s: %v (%s)", branchName, baseRef, err, strings.TrimSpace(out))
	}
	res.Action = "create"
	return res, nil
}

func provisionPlanWorktree(
	ctx context.Context,
	repoDir, branchName, baseRef, worktreePath string,
	existsLocally, dryRun bool,
	res *PlanBranchResult,
) (*PlanBranchResult, error) {
	res.WorktreePath = worktreePath
	if existsLocally {
		wtCmd := fmt.Sprintf("git worktree add %s %s", worktreePath, branchName)
		res.Commands = append(res.Commands, wtCmd)
		if dryRun {
			res.Action = "dry_run_worktree_existing"
			return res, nil
		}
		if out, err := runGit(ctx, repoDir, gitconstants.SubcmdWorktree, gitconstants.ActionAdd, worktreePath, branchName); err != nil {
			return nil, errfmt.Errorf("failed to add worktree %s for existing branch %s: %v (%s)", worktreePath, branchName, err, strings.TrimSpace(out))
		}
		res.Action = "worktree_existing"
		linkPlanWorktree(ctx, repoDir, worktreePath, res.PlanID, branchName)
		return res, nil
	}

	wtCmd := fmt.Sprintf("git worktree add -b %s %s %s", branchName, worktreePath, baseRef)
	res.Commands = append(res.Commands, wtCmd)
	if dryRun {
		res.Action = "dry_run_worktree_create"
		return res, nil
	}
	if out, err := runGit(ctx, repoDir, gitconstants.SubcmdWorktree, gitconstants.ActionAdd, gitconstants.FlagBranch, branchName, worktreePath, baseRef); err != nil {
		return nil, errfmt.Errorf("failed to add worktree %s on new branch %s from %s: %v (%s)", worktreePath, branchName, baseRef, err, strings.TrimSpace(out))
	}
	res.Action = "worktree_create"
	linkPlanWorktree(ctx, repoDir, worktreePath, res.PlanID, branchName)
	return res, nil
}

// linkPlanWorktree ties the worktree to its plan so disk maintenance removes
// it only after the plan has ended and the worktree is clean and merged.
func linkPlanWorktree(ctx context.Context, repoDir, worktreePath, planID, branchName string) {
	if !filepath.IsAbs(worktreePath) {
		worktreePath = filepath.Join(repoDir, worktreePath)
	}
	link := diskmaint.WorktreeLink{TaskID: planID, Branch: branchName, LinkedBy: paths.CLIUsage("plan", "branch")}
	if err := diskmaint.WriteWorktreeTaskLink(ctx, worktreePath, link); err != nil {
		logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).
			Warn("link plan worktree failed; disk maintenance will keep it").
			WithError(err).
			String("worktree", worktreePath).
			Log()
	}
}

func provisionPlanCheckout(
	ctx context.Context,
	repoDir, branchName, baseRef string,
	existsLocally, dryRun, force bool,
	res *PlanBranchResult,
) (*PlanBranchResult, error) {
	if !force {
		targetRef := baseRef
		if existsLocally {
			targetRef = branchName
		}
		if err := checkPrimaryCheckoutSafety(ctx, repoDir, targetRef); err != nil {
			return nil, err
		}
	}

	if existsLocally {
		checkoutCmd := fmt.Sprintf("git checkout %s", branchName)
		res.Commands = append(res.Commands, checkoutCmd)
		if dryRun {
			res.Action = "dry_run_checkout_existing"
			return res, nil
		}
		if out, err := runGit(ctx, repoDir, gitconstants.SubcmdCheckout, branchName); err != nil {
			return nil, errfmt.Errorf("failed to checkout existing branch %s: %v (%s)", branchName, err, strings.TrimSpace(out))
		}
		res.Action = "checkout_existing"
		return res, nil
	}

	createCmd := fmt.Sprintf("git checkout -b %s %s", branchName, baseRef)
	res.Commands = append(res.Commands, createCmd)
	if dryRun {
		res.Action = "dry_run_checkout_create"
		return res, nil
	}
	if out, err := runGit(ctx, repoDir, gitconstants.SubcmdCheckout, gitconstants.FlagBranch, branchName, baseRef); err != nil {
		return nil, errfmt.Errorf("failed to create and checkout branch %s from %s: %v (%s)", branchName, baseRef, err, strings.TrimSpace(out))
	}
	res.Action = "checkout_create"
	return res, nil
}

// detectTrunkBaseRef auto-detects the repository trunk ref in order:
// origin/HEAD -> origin/main -> origin/master -> init.defaultBranch -> main -> master.
func detectTrunkBaseRef(ctx context.Context, repoDir string) (string, error) {
	// 1. origin/HEAD (prefer symbolic-ref target so remote fetching works cleanly)
	if out, err := runGit(ctx, repoDir, subcmdSymbolicRef, gitconstants.FlagQuietLong, gitconstants.FlagShortLong, remoteOriginHeadRef); err == nil {
		ref := strings.TrimSpace(out)
		if ref != "" {
			if _, resErr := resolveGitCommit(ctx, repoDir, ref); resErr == nil {
				return ref, nil
			}
		}
	}
	if _, err := resolveGitCommit(ctx, repoDir, originHeadShort); err == nil {
		return originHeadShort, nil
	}

	// 2 & 3. origin/main -> origin/master
	for _, candidate := range []string{originMainRef, originMasterRef} {
		if _, err := resolveGitCommit(ctx, repoDir, candidate); err == nil {
			return candidate, nil
		}
	}

	// 4. init.defaultBranch
	if out, err := runGit(ctx, repoDir, gitconstants.SubcmdConfig, flagConfigGet, configInitDefault); err == nil {
		defaultBranch := strings.TrimSpace(out)
		if defaultBranch != "" {
			for _, candidate := range []string{gitconstants.RemoteOrigin + "/" + defaultBranch, defaultBranch} {
				if _, resErr := resolveGitCommit(ctx, repoDir, candidate); resErr == nil {
					return candidate, nil
				}
			}
		}
	}

	// 5 & 6. local main -> master
	for _, candidate := range []string{localMainRef, localMasterRef} {
		if _, err := resolveGitCommit(ctx, repoDir, candidate); err == nil {
			return candidate, nil
		}
	}

	return "", errfmt.Errorf(
		"could not auto-detect trunk base ref (tried %s, %s, %s, %s, %s, %s); pass --base <ref> explicitly",
		originHeadShort, originMainRef, originMasterRef, configInitDefault, localMainRef, localMasterRef,
	)
}

func checkPrimaryCheckoutSafety(ctx context.Context, repoDir, targetRef string) error {
	var reasons []string
	if running := detectRunningProjectDaemons(repoDir); len(running) > 0 {
		reasons = append(reasons, fmt.Sprintf("project daemons are running (%s)", strings.Join(running, ", ")))
	}
	if gitDiffDetectsZQKChanges(ctx, repoDir, targetRef) {
		reasons = append(reasons, fmt.Sprintf("checking out %s would modify tracked %s/ kernel state relative to HEAD", targetRef, paths.ProjectDataDir))
	}
	if len(reasons) == 0 {
		return nil
	}
	return errfmt.Errorf(
		"refusing --checkout in the primary working tree: %s; omit --checkout to create a branch ref only, use --worktree <path> for an isolated worktree, or pass --force to override",
		strings.Join(reasons, "; "),
	)
}

func detectRunningProjectDaemons(repoDir string) []string {
	found := make(map[string]int)

	if active, err := singleton.ActiveDaemonPIDs(repoDir); err == nil {
		for name, pid := range active {
			if pid > 0 && syscallutil.IsProcessAlive(pid) {
				found[name] = pid
			}
		}
	}

	recordLivePID := func(name, path string) {
		if pid, alive := readLiveProjectPIDFile(path, repoDir); alive {
			if _, exists := found[name]; !exists {
				found[name] = pid
			}
		}
	}

	recordLivePID("scheduler", paths.SchedulerPIDFilePath(repoDir))
	recordLivePID("scheduler", filepath.Join(repoDir, paths.ProjectDataDir, paths.StateDir, paths.SchedulerPIDFile))
	recordLivePID("ambient", filepath.Join(repoDir, paths.ProjectDataDir, paths.StateDir, ambientStateSubdir, ambientDaemonPIDFile))

	mcpDir := paths.MCPDirPath(repoDir)
	if entries, err := fileutil.ReadDir(mcpDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasPrefix(name, mcpDaemonPIDPrefix) && strings.HasSuffix(name, mcpDaemonPIDSuffix) {
				label := "mcp:" + strings.TrimSuffix(name, mcpDaemonPIDSuffix)
				recordLivePID(label, filepath.Join(mcpDir, name))
			}
		}
	}

	if len(found) == 0 {
		return nil
	}
	names := make([]string, 0, len(found))
	for name := range found {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, fmt.Sprintf("%s (pid %d)", name, found[name]))
	}
	return out
}

func readLiveProjectPIDFile(pidPath, projectRoot string) (int, bool) {
	if pid, ok := fileutil.ReadPIDFile(pidPath); ok {
		return pid, syscallutil.IsProcessAlive(pid)
	}
	meta, err := singleton.ReadLockMetadata(pidPath)
	if err != nil || meta == nil || meta.PID <= 0 {
		return 0, false
	}
	if singleton.IsForeignLock(meta.ProjectRoot, projectRoot) {
		return 0, false
	}
	return meta.PID, syscallutil.IsProcessAlive(meta.PID)
}

func gitDiffDetectsZQKChanges(ctx context.Context, repoDir, targetRef string) bool {
	_, err := runGit(ctx, repoDir, gitconstants.SubcmdDiff, gitconstants.FlagQuietLong, gitconstants.FlagHead, targetRef, gitconstants.FlagDoubleDash, paths.ProjectDataDir)
	if err == nil {
		return false
	}
	var exitCoder interface{ ExitCode() int }
	if errors.As(err, &exitCoder) && exitCoder.ExitCode() == 1 {
		return true
	}
	return false
}

func validatePlanIDForBranch(planID string) error {
	if planID == "" {
		return errfmt.Errorf("plan ID is required")
	}
	if strings.Contains(planID, "..") || strings.ContainsAny(planID, " \t\r\n~^:?*[\\") {
		return errfmt.Errorf("invalid plan ID %q for git branch name", planID)
	}
	if batchdag.PlanBranchName(planID) == "" {
		return errfmt.Errorf("plan ID %q produced an empty branch name", planID)
	}
	return nil
}

func splitRemoteRef(ref string) (remote, branch string, ok bool) {
	idx := strings.IndexByte(ref, '/')
	if idx <= 0 || idx >= len(ref)-1 {
		return "", "", false
	}
	return ref[:idx], ref[idx+1:], true
}

func gitRemoteExists(ctx context.Context, repoDir, remote string) bool {
	_, err := runGit(ctx, repoDir, gitconstants.SubcmdRemote, gitconstants.ActionGetURL, remote)
	return err == nil
}

func resolveGitCommit(ctx context.Context, repoDir, ref string) (string, error) {
	out, err := runGit(ctx, repoDir, gitconstants.SubcmdRevParse, gitconstants.FlagVerify, ref+"^{commit}")
	if err != nil {
		return "", errfmt.Errorf("%v (%s)", err, strings.TrimSpace(out))
	}
	return strings.TrimSpace(out), nil
}

func gitLocalBranchExists(ctx context.Context, repoDir, branchName string) bool {
	_, err := runGit(ctx, repoDir, gitconstants.SubcmdShowRef, gitconstants.FlagVerify, gitconstants.FlagQuietLong, gitconstants.RefPrefixHeads+branchName)
	return err == nil
}

func runGit(ctx context.Context, repoDir string, args ...string) (string, error) {
	cmd := execwrap.CommandContext(ctx, gitconstants.BinaryGit, args...)
	cmd.Dir = repoDir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func formatPlanBranchText(res *PlanBranchResult) string {
	var b strings.Builder
	if res.DryRun {
		fmt.Fprintf(&b, "[dry-run] Plan branch: %s\n", res.Branch)
	} else {
		fmt.Fprintf(&b, "Plan branch ready: %s (%s)\n", res.Branch, res.Action)
	}
	fmt.Fprintf(&b, "  Plan ID     : %s\n", res.PlanID)
	fmt.Fprintf(&b, "  Base Ref    : %s (%s)\n", res.BaseRef, strutil.ShortHash(res.BaseCommit, planShortSHALen))
	if res.WorktreePath != "" {
		fmt.Fprintf(&b, "  Worktree    : %s\n", res.WorktreePath)
	}
	if res.Fetched {
		fmt.Fprintf(&b, "  Fetched     : yes\n")
	}
	if len(res.Commands) > 0 {
		fmt.Fprintf(&b, "  Commands    :\n")
		for _, c := range res.Commands {
			fmt.Fprintf(&b, "    $ %s\n", c)
		}
	}
	return b.String()
}

const planShortSHALen = 10
