package ci

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/localci"
	"github.com/zqk-os/zqk/pkg/paths"

	"github.com/spf13/cobra"

	testcmd "github.com/zqk-os/zqk/cmd/zqk/test"
	pkgci "github.com/zqk-os/zqk/pkg/ci"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// NewCICmd creates the top-level `ci` command group (Local CI).
func NewCICmd() *cobra.Command {
	cmd := bldr.NewCiCommandBuilder()
	cmd.AddCommand(newCheckoutCmd())
	cmd.AddCommand(newRunCmd())
	cmd.AddCommand(newStatusCmd())
	cmd.AddCommand(newDemoteCmd())
	cmd.AddCommand(newInitCmd())
	cmd.AddCommand(newReleasePreflightCmd())
	cmd.AddCommand(newReleaseNotesCmd())
	return cmd
}

func newInitCmd() *cobra.Command {
	cmd := bldr.NewCiInitCommandBuilder()
	cli.BindAsyncProgress(cmd, runCIInit)
	return cmd
}

// isZQKSourceRepo reports whether repoRoot is the zqk-os/zqk source repository.
func isZQKSourceRepo(repoRoot string) bool {
	goModPath := filepath.Join(repoRoot, "go.mod")
	data, err := fileutil.ReadFile(goModPath)
	if err != nil {
		return false
	}
	if !strings.Contains(string(data), "module github.com/zqk-os/zqk") {
		return false
	}
	return fileutil.Exists(filepath.Join(repoRoot, "cmd", "zqk", "main.go"))
}

// ensureGitRepoWithCommit verifies repoRoot is a git repository with at least one commit
// so commands return a friendly actionable message instead of raw git exit errors.
func ensureGitRepoWithCommit(repoRoot, commandName string) error {
	checkGit := execwrap.Command("git", "-C", repoRoot, "rev-parse", "--is-inside-work-tree")
	if err := checkGit.Run(); err != nil {
		return errfmt.Errorf("%s requires a git repository (run 'git init' and create an initial commit first)", commandName)
	}
	checkHead := execwrap.Command("git", "-C", repoRoot, "rev-parse", "--verify", "HEAD")
	if err := checkHead.Run(); err != nil {
		return errfmt.Errorf("%s requires a git repository with at least one commit (create an initial commit first)", commandName)
	}
	return nil
}

func runCIInit(cmd *cobra.Command, args []string) error {
	studio, err := resolveStudioRoot()
	if err != nil {
		return err
	}
	if !isZQKSourceRepo(studio) {
		return errfmt.Errorf("ci init is restricted to the zqk-os/zqk source repository (it scaffolds ZQK's Homebrew formula and release audit workflow; %q is not the zqk source repo)", studio)
	}
	var f clipkg.FlagBag
	dryRun := f.Bool(cmd, "dry-run")
	force := f.Bool(cmd, "force")
	workflowPath := f.String(cmd, "workflow-path")
	formulaPath := f.String(cmd, "formula-path")
	if err := f.Err(); err != nil {
		return errfmt.Errorf("ci init failed: %w", err)
	}

	res, err := pkgci.InitCI(cmd.Context(), pkgci.InitOptions{
		RepoRoot:     studio,
		WorkflowPath: workflowPath,
		FormulaPath:  formulaPath,
		DryRun:       dryRun,
		Force:        force,
	})
	if err != nil {
		return errfmt.Errorf("ci init failed: %w", err)
	}

	if res.DryRun {
		fmt.Fprintf(cmd.OutOrStdout(), "ci init (dry-run): would scaffold %s and %s\n", res.WorkflowPath, res.FormulaPath)
		return nil
	}

	for _, f := range res.WrittenFiles {
		fmt.Fprintf(cmd.OutOrStdout(), "ci init: created %s\n", f)
	}
	return nil
}

func newDemoteCmd() *cobra.Command {
	cmd := bldr.NewCiDemoteCommandBuilder()
	cli.BindAsyncProgress(cmd, runDemote)
	return cmd
}

func newCheckoutCmd() *cobra.Command {
	cmd := bldr.NewCiCheckoutCommandBuilder()
	cli.BindAsyncProgress(cmd, runCheckout)
	return cmd
}

func newRunCmd() *cobra.Command {
	cmd := bldr.NewCiRunCommandBuilder()
	cli.BindAsyncProgress(cmd, runCIRun)
	return cmd
}

func newStatusCmd() *cobra.Command {
	// Uses dedicated local CI status command (not scheduler status).
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show Local CI SOURCE_SHA and workdir",
	}
	cli.BindAsyncProgress(cmd, runStatus)
	return cmd
}

func runCheckout(cmd *cobra.Command, args []string) error {
	return runLocalCICheckout(cmd)
}

func runCIRun(cmd *cobra.Command, args []string) error {
	var f clipkg.FlagBag
	checkoutOnly := f.Bool(cmd, "checkout-only")
	if err := f.Err(); err != nil {
		return err
	}
	if err := runLocalCICheckout(cmd); err != nil {
		return err
	}
	if checkoutOnly {
		return nil
	}
	return runTestCasesAfterCheckout(cmd)
}

func resolveStudioRoot() (string, error) {
	studio := cli.ResolveProjectRoot(".")
	if studio == "" {
		return "", errfmt.Errorf("project root not found")
	}
	return studio, nil
}

func runLocalCICheckout(cmd *cobra.Command) error {
	studio, err := resolveStudioRoot()
	if err != nil {
		return err
	}
	if err := ensureGitRepoWithCommit(studio, "ci checkout/run"); err != nil {
		return err
	}
	var f clipkg.FlagBag
	sha := f.String(cmd, "sha")
	allowDirty := f.Bool(cmd, "allow-dirty")
	noArchive := f.Bool(cmd, "no-archive")
	if err := f.Err(); err != nil {
		return errfmt.Errorf("local-ci checkout failed: %w", err)
	}

	res, err := localci.Checkout(cmd.Context(), localci.Options{
		RepoRoot:   studio,
		SHA:        sha,
		SHAPinned:  strings.TrimSpace(sha) != "",
		AllowDirty: allowDirty,
		Archive:    !noArchive,
	})
	if err != nil {
		return errfmt.Errorf("local-ci checkout failed: %w", err)
	}
	if res.Skipped {
		fmt.Fprintf(cmd.OutOrStdout(), "local-ci checkout skipped: %s already checked out at %s\n", res.SHA, res.Workdir)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "local-ci checkout: %s checked out at %s\n", res.SHA, res.Workdir)
	}
	return nil
}

func resolveCIWorkdir() (base string, workdir string, err error) {
	studio, err := resolveStudioRoot()
	if err != nil {
		return "", "", err
	}
	base = localci.BaseDir(studio, "")
	workdir = filepath.Join(base, paths.LocalCIWorkdirName)
	return base, workdir, nil
}

func runTestCasesAfterCheckout(cmd *cobra.Command) error {
	_, workdir, err := resolveCIWorkdir()
	if err != nil {
		return err
	}
	if _, err := fileutil.Stat(filepath.Join(workdir, "go.mod")); err != nil {
		return errfmt.Errorf("local-ci workdir missing go.mod at %s (run checkout first)", workdir)
	}
	run := testcmd.NewRunCmd()
	run.SetContext(cmd.Context())
	run.SetOut(cmd.OutOrStdout())
	run.SetErr(cmd.ErrOrStderr())
	run.SetArgs([]string{"--all"})
	return run.Execute()
}

type localCIStatusOutput struct {
	SourceSHA    string `json:"source_sha,omitempty" yaml:"source_sha,omitempty"`
	Workdir      string `json:"workdir" yaml:"workdir"`
	WorkdirReady bool   `json:"workdir_ready" yaml:"workdir_ready"`
}

func runStatus(cmd *cobra.Command, args []string) error {
	base, workdir, err := resolveCIWorkdir()
	if err != nil {
		return err
	}
	shaPath := filepath.Join(base, paths.LocalCISourceSHAFile)
	status := localCIStatusOutput{
		Workdir: workdir,
	}
	if raw, err := fileutil.ReadFile(shaPath); err == nil {
		status.SourceSHA = strings.TrimSpace(string(raw))
	}
	if st, err := fileutil.Stat(filepath.Join(workdir, "go.mod")); err == nil && !st.IsDir() {
		status.WorkdirReady = true
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, status)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Local CI status\n")
	if status.SourceSHA != "" {
		fmt.Fprintf(&b, "  SOURCE_SHA=%s\n", status.SourceSHA)
	} else {
		fmt.Fprintf(&b, "%s", paths.RewriteCanonicalCLIInvocations("  SOURCE_SHA=(not set — run: zqk ci checkout)\n"))
	}
	if status.WorkdirReady {
		fmt.Fprintf(&b, "  workdir=%s\n", status.Workdir)
	} else {
		fmt.Fprintf(&b, "  workdir=(missing)\n")
	}
	return cli.WriteOutput(cmd, []byte(b.String()))
}

func runDemote(cmd *cobra.Command, args []string) error {
	studio, err := resolveStudioRoot()
	if err != nil {
		return err
	}
	if err := localci.Demote(cmd.Context(), localci.Options{
		RepoRoot: studio,
	}); err != nil {
		return errfmt.Errorf("local-ci demote failed: %w", err)
	}
	fmt.Fprintln(cmd.OutOrStdout(), "local-ci demote: worktrees and pointer files removed")
	return nil
}
