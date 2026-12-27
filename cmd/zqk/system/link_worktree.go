package system

import (
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

// NewLinkWorktreeCmd records the owning task of a git worktree.
// Spec: .zqk/cli/specs/system/link_worktree_command.yaml
func NewLinkWorktreeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemLinkWorktreeCommandBuilder()
	cmd.RunE = runLinkWorktree
	return cmd
}

func runLinkWorktree(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		task := strings.TrimSpace(flagutil.String(cmd, "task"))
		if task == "" {
			return errfmt.Errorf("--task is required")
		}
		path, err := filepath.Abs(args[0])
		if err != nil {
			return err
		}
		ctx := cli.CommandContext(cmd)
		if _, readErr := proc.Storage().Read(ctx, proc.ResolvedSecurityContext(), task); readErr != nil {
			return errfmt.Newf("task %s not found", task).Wrap(readErr)
		}
		link := diskmaint.WorktreeLink{TaskID: task, Path: path, LinkedBy: paths.CLIUsage("system", "link-worktree")}
		if err := diskmaint.WriteWorktreeTaskLink(ctx, path, link); err != nil {
			return errfmt.Newf("link worktree").Wrap(err)
		}
		written, ok, err := diskmaint.ReadWorktreeTaskLink(ctx, path)
		if err != nil {
			return errfmt.Newf("verify worktree link for %s", path).Wrap(err)
		}
		if !ok {
			return errfmt.Errorf("worktree link for %s was not written", path)
		}
		if outFmt, ok := parseStructuredOutputFormat(flagutil.String(cmd, "format")); ok {
			return cli.FormatOutputAs(cmd, outFmt, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusSuccess, "link": written})
		}
		cmd.Printf("Linked %s to %s\n", path, task)
		return nil
	})(cmd, args)
}
