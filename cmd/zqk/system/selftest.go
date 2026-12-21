package system

import (
	"github.com/spf13/cobra"

	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/errfmt"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
)

const (
	selfTestFlagSkipMCP = "skip-mcp"
	selfTestFlagTimeout = "timeout"
)

// NewSelfTestCmd creates the bounded offline post-install self-test command.
func NewSelfTestCmd() *cobra.Command {
	return configureStandaloneSystemCmd(bldr_cli_cmd_v1.NewSystemSelfTestCommandBuilder(), runSystemSelfTest)
}

func runSystemSelfTest(cmd *cobra.Command, _ []string) error {
	projectRoot := resolveUpgradeProjectRoot(cmd)
	if projectRoot == emptyValue {
		return errfmt.Errorf("project root not found")
	}

	skipMCP, err := cmd.Flags().GetBool(selfTestFlagSkipMCP)
	if err != nil {
		return err
	}

	timeout, err := cmd.Flags().GetDuration(selfTestFlagTimeout)
	if err != nil {
		return err
	}
	if timeout < 0 {
		return errfmt.Errorf("invalid --timeout duration %v: must be non-negative", timeout)
	}

	ctx := concurrency.ContextOrBackground(cmd.Context())

	report := pkgsystem.RunSelfTest(ctx, pkgsystem.SelfTestOptions{
		ProjectRoot: projectRoot,
		Timeout:     timeout,
		SkipMCP:     skipMCP,
	})

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		if err := cli.FormatOutput(cmd, report); err != nil {
			return err
		}
	} else {
		if err := cli.WriteOutput(cmd, []byte(pkgsystem.FormatSelfTestText(report))); err != nil {
			return err
		}
	}

	if !report.Passed {
		return errfmt.Errorf(
			"system self-test failed (%d/%d passed, %d failed, %d skipped)",
			report.PassedCount,
			report.Total,
			report.FailedCount,
			report.SkippedCount,
		)
	}
	return nil
}
