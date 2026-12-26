package matrix

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/quality"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runMatrixReport(cmd *cobra.Command, _ []string) error {
	_, resolved, err := resolveMatrixFromCmd(cmd)
	if err != nil {
		name, nameErr := cmd.Flags().GetString("name")
		if nameErr != nil {
			logging.LogSwallowedError(nameErr)
		}
		trimmedName := strings.TrimSpace(name)
		if trimmedName == "" && (errors.Is(err, quality.ErrNoMatricesConfigured) || errors.Is(err, quality.ErrNoDefaultMatrix)) {
			cmd.PrintErrf("Warning: %v\n", err)
			sum := &quality.MatrixReportSummary{
				MatrixName:  "",
				GateColumns: []string{},
				PerGate:     map[string]quality.GateColumnCounts{},
			}
			return cli.FormatOutput(cmd, sum)
		}
		if trimmedName != "" && errors.Is(err, quality.ErrNoMatricesConfigured) {
			return errfmt.Errorf("matrix %q not found: %w", trimmedName, err)
		}
		return err
	}

	goOnly, err := cmd.Flags().GetBool("go-only")
	if err != nil {
		return err
	}

	sum, err := quality.SummarizeMatrixFromPaths(resolved.CSVPath, resolved.ProfilePath, goOnly, resolved.SessionRefColumn)
	if err != nil {
		if fileutil.IsNotExist(err) {
			cmd.PrintErrf("Warning: matrix file missing (%v). Returning empty summary.\n", err)
			sum := &quality.MatrixReportSummary{
				MatrixName:    resolved.Alias,
				CSVPath:       resolved.CSVPath,
				ProfilePath:   resolved.ProfilePath,
				GoOnly:        goOnly,
				RowTotal:      0,
				FullyDoneRows: 0,
				GateColumns:   []string{},
				PerGate:       map[string]quality.GateColumnCounts{},
			}
			return cli.FormatOutput(cmd, sum)
		}
		return err
	}
	sum.MatrixName = resolved.Alias

	return cli.FormatOutput(cmd, sum)
}
