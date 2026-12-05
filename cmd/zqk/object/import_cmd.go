package object

import (
	"fmt"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

// NewImportCmd creates the object import command
func NewImportCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewObjectImportCommandBuilder(), &cobra.Command{
		Use:   "import",
		Short: "Import objects from YAML or JSON file",
		Long: fmt.Sprintf(`Import objects from a file (YAML or JSON array).

Examples:
  # Create new objects only (skip existing)
  %s object import --file items.yaml --mode create_only
  # Create or update by ID
  %s object import --file items.json --mode upsert
  # Validate without writing
  %s object import --file items.yaml --dry-run`,
			paths.CLICommandName, paths.CLICommandName, paths.CLICommandName),
		Args: cobra.NoArgs,
		RunE: runImport,
	})
	cli.AddCommonFlags(cmd)
	cmd.Flags().String("file", "", "Path to YAML or JSON file to import")
	cmd.Flags().String("mode", "create_only", "Import mode (create_only, upsert)")
	cmd.Flags().Bool("dry-run", false, "Validate without writing")
	cmd.Flags().Bool("continue-on-error", false, "Continue importing other objects even if one fails")
	cmd.Flags().String("input-format", "", "Input format (yaml, json)")
	_ = cmd.MarkFlagRequired("file")
	return cmd
}

const (
	importUnknownObjectID = "<unknown>"
)

func runImport(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		filePath, data, err := readRequiredFileFlag(cmd)
		if err != nil {
			logging.FluentEvent(proc.Logger()).Error("Failed to read file", err).
				File(filePath).
				Log()
			return err
		}

		formatStr, _ := cmd.Flags().GetString("input-format")
		format := storage.ExportFormat(formatStr)

		dryRun, _ := cmd.Flags().GetBool("dry-run")
		continueOnError, _ := cmd.Flags().GetBool("continue-on-error")
		modeStr, _ := cmd.Flags().GetString("mode")

		mode := storage.ImportMode(modeStr)
		if modeStr == emptyValue {
			mode = storage.ImportModeCreateOnly
		}

		options := storage.ImportOptions{
			Mode:            mode,
			ValidateOnly:    dryRun,
			ContinueOnError: continueOnError,
		}

		result, err := storage.ImportObjects(
			proc.OperationContext(),
			proc.Storage(),
			proc.SecurityContext(),
			data,
			format,
			options,
		)

		writeImportReport(cmd, proc, result, dryRun)

		if err != nil {
			logging.FluentEvent(proc.Logger()).Error("Import failed", err).Log()
			return cli.Guard(cmd).Err(err).Wrapf("import failed: %w").Return()
		}
		if result != nil && result.Failed > 0 {
			failErr := fmt.Errorf("import completed with %d failure(s)", result.Failed)
			logging.FluentEvent(proc.Logger()).Error("Import failed", failErr).Log()
			return cli.Guard(cmd).Err(failErr).Return()
		}

		return nil
	})(cmd, nil)
}

func writeImportReport(cmd *cobra.Command, proc *cli.Processor, result *storage.ImportResult, dryRun bool) {
	if result == nil {
		return
	}

	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()

	if dryRun {
		for _, e := range result.Errors {
			idLabel := e.ID
			if idLabel == emptyValue {
				idLabel = importUnknownObjectID
			}
			_, _ = fmt.Fprintf(errOut, "failed [%s] (index %d): %s\n", idLabel, e.Index, e.Message)
		}
		_, _ = fmt.Fprintf(out, "dry-run: validated %d, failed %d\n", result.Skipped, result.Failed)
		logging.FluentEvent(proc.Logger()).Info("Import dry-run completed").
			Int("objects", result.Skipped).
			Int("failed", result.Failed).
			Log()
		return
	}

	for _, s := range result.SkippedItems {
		idLabel := s.ID
		if idLabel == emptyValue {
			idLabel = importUnknownObjectID
		}
		_, _ = fmt.Fprintf(out, "skipped [%s] (index %d): %s\n", idLabel, s.Index, s.Reason)
	}

	for _, e := range result.Errors {
		idLabel := e.ID
		if idLabel == emptyValue {
			idLabel = importUnknownObjectID
		}
		_, _ = fmt.Fprintf(errOut, "failed [%s] (index %d): %s\n", idLabel, e.Index, e.Message)
		logging.FluentEvent(proc.Logger()).Warn("Import error").
			String("id", e.ID).
			Int("index", e.Index).
			String("message", e.Message).
			Log()
	}

	imported := result.Created + result.Updated
	_, _ = fmt.Fprintf(out, "imported %d, skipped %d, failed %d\n", imported, result.Skipped, result.Failed)

	logging.FluentEvent(proc.Logger()).Info("Import completed").
		Int("created", result.Created).
		Int("updated", result.Updated).
		Int("skipped", result.Skipped).
		Int("failed", result.Failed).
		Log()
}
