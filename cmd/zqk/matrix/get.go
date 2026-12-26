package matrix

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/quality"
)

func runMatrixGet(cmd *cobra.Command, _ []string) error {
	_, resolved, err := resolveMatrixFromCmd(cmd)
	if err != nil {
		return err
	}

	var flags clipkg.FlagBag
	filterPairs := flags.StringArray(cmd, "filter")
	globPat := flags.String(cmd, "glob")
	goOnly := flags.Bool(cmd, "go-only")
	cvsID := flags.String(cmd, "cvs-id")
	limit := flags.Int(cmd, "limit")
	columnNames := flags.StringArray(cmd, "field")
	if err := flags.Err(); err != nil {
		return err
	}

	filters, err := quality.ParseColumnValuePairs(filterPairs, false, "--filter")
	if err != nil {
		return err
	}

	res, err := quality.QueryMatrixCSV(resolved.CSVPath, resolved.ProfilePath, resolved.Alias, filters, globPat, goOnly, cvsID, resolved.SessionRefColumn, limit, columnNames)
	if err != nil {
		return err
	}

	return cli.FormatOutput(cmd, res)
}
