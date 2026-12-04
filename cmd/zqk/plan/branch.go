package plan

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/gitconstants"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/batchdag"
)

const (
	defaultPlanBranchBase = "origin/main"
	flagVerify            = "--verify"
	flagQuiet             = "--quiet"
)

// PlanBranchOptions configures provisioning of a Priority Plan integration branch.
type PlanBranchOptions struct {
	PlanID  string
	BaseRef string
	RepoDir string
	DryRun  bool
	NoFetch bool
}

// PlanBranchResult describes the outcome (or planned actions in --dry-run) of `zqk plan branch`.
type PlanBranchResult struct {
	PlanID     string   `json:"plan_id" yaml:"plan_id"`
	Branch     string   `json:"branch" yaml:"branch"`
	BaseRef    string   `json:"base_ref" yaml:"base_ref"`
	BaseCommit string   `json:"base_commit,omitempty" yaml:"base_commit,omitempty"`
	Action     string   `json:"action" yaml:"action"`
	DryRun     bool     `json:"dry_run" yaml:"dry_run"`
	Fetched    bool     `json:"fetched" yaml:"fetched"`
	Commands   []string `json:"commands" yaml:"commands"`
}

// NewBranchCmd creates the `zqk plan branch <PRI-ID>` subcommand.
func NewBranchCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewPlanBranchCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		baseRef, _ := cmd.Flags().GetString("base")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		noFetch, _ := cmd.Flags().GetBool("no-fetch")
		repoDir := paths.ResolveProjectRoot(".")
		if repoDir == "" {
			cwd, err := fileutil.Getwd()
			if err != nil {
				return errfmt.Newf("resolve working directory").Wrap(err)
			}
			repoDir = cwd
		}
		res, err := ProvisionPlanBranch(cmd.Context(), PlanBranchOptions{
			PlanID:  args[0],
			BaseRef: baseRef,
			RepoDir: repoDir,
			DryRun:  dryRun,
			NoFetch: noFetch,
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

// ProvisionPlanBranch fetches the remote base ref (when applicable) and creates or
// checks out `integration/<PlanID>` from the base commit tip.
func ProvisionPlanBranch(ctx context.Context, opts PlanBranchOptions) (*PlanBranchResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	planID := strings.TrimSpace(opts.PlanID)
	if err := validatePlanIDForBranch(planID); err != nil {
		return nil, err
	}
	baseRef := strings.TrimSpace(opts.BaseRef)
	if baseRef == "" {
		baseRef = defaultPlanBranchBase
	}
	repoDir := strings.TrimSpace(opts.RepoDir)
	if repoDir == "" {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return nil, errfmt.Newf("resolve repository directory").Wrap(err)
		}
		repoDir = cwd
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
	remoteExists := false
	if hasRemotePrefix && !opts.NoFetch {
		remoteExists = gitRemoteExists(ctx, repoDir, remote)
	}

	if remoteExists {
		fetchCmd := fmt.Sprintf("git fetch %s %s", remote, remoteBranch)
		res.Commands = append(res.Commands, fetchCmd)
		if !opts.DryRun {
			if out, err := runGit(ctx, repoDir, gitconstants.SubcmdFetch, remote, remoteBranch); err != nil {
				return nil, errfmt.Errorf("failed to fetch %s/%s: %v (%s)", remote, remoteBranch, err, strings.TrimSpace(out))
			}
			res.Fetched = true
		}
	}

	baseCommit, err := resolveGitCommit(ctx, repoDir, baseRef)
	if err != nil {
		return nil, errfmt.Errorf("base ref %q could not be resolved: %v", baseRef, err)
	}
	res.BaseCommit = baseCommit

	existsLocally := gitLocalBranchExists(ctx, repoDir, branchName)
	if existsLocally {
		checkoutCmd := fmt.Sprintf("git checkout %s", branchName)
		res.Commands = append(res.Commands, checkoutCmd)
		if opts.DryRun {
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
	if opts.DryRun {
		res.Action = "dry_run_create"
		return res, nil
	}
	if out, err := runGit(ctx, repoDir, gitconstants.SubcmdCheckout, gitconstants.FlagBranch, branchName, baseRef); err != nil {
		return nil, errfmt.Errorf("failed to create branch %s from %s: %v (%s)", branchName, baseRef, err, strings.TrimSpace(out))
	}
	res.Action = "create"
	return res, nil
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
	out, err := runGit(ctx, repoDir, gitconstants.SubcmdRevParse, flagVerify, ref+"^{commit}")
	if err != nil {
		return "", errfmt.Errorf("%v (%s)", err, strings.TrimSpace(out))
	}
	return strings.TrimSpace(out), nil
}

func gitLocalBranchExists(ctx context.Context, repoDir, branchName string) bool {
	_, err := runGit(ctx, repoDir, gitconstants.SubcmdShowRef, flagVerify, flagQuiet, "refs/heads/"+branchName)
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
	fmt.Fprintf(&b, "  Base Ref    : %s (%s)\n", res.BaseRef, shortSHA(res.BaseCommit))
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

func shortSHA(sha string) string {
	if len(sha) > 10 {
		return sha[:10]
	}
	return sha
}
