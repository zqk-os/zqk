package precommit

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/precommit"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// NewWriteResultCmd creates the pre-commit write-result command from spec-driven builder; RunE reads flags and writes category result.
func NewWriteResultCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewPreCommitWriteResultCommandBuilder()
	cmd.RunE = runPreCommitWriteResult
	return cmd
}

func runPreCommitWriteResult(cmd *cobra.Command, _ []string) error {
	projectRoot, category, err := resolvePreCommitCategory(cmd, "e.g. lint, integrity, policy, docman")
	if err != nil {
		return err
	}
	var flags clipkg.FlagBag
	ok := flags.Bool(cmd, "ok")
	summary := flags.String(cmd, "summary")
	blocking := flags.Bool(cmd, "blocking")
	details := flags.StringArray(cmd, "details")
	if err := flags.Err(); err != nil {
		return err
	}
	result := precommit.CategoryResult{
		OK:        ok,
		Summary:   summary,
		Details:   details,
		Blocking:  blocking,
		UpdatedAt: zqktime.NowRFC3339UTC(),
	}
	return precommit.WriteCategory(projectRoot, category, result)
}
