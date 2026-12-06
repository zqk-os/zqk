package graph

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/databook"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

// NewExportCmd creates a new graph export command.
func NewExportCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGraphExportCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		format, _ := cmd.Flags().GetString("format")
		kind, _ := cmd.Flags().GetString("kind")
		outputPath, _ := cmd.Flags().GetString("output")
		return runExport(cmd, format, kind, outputPath)
	}
	return cmd
}

func runExport(cmd *cobra.Command, format, kind, outputPath string) error {
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return err
	}

	storageProvider := proc.Storage()
	if storageProvider == nil {
		return errfmt.Errorf("storage provider unavailable")
	}

	ctx := proc.OperationContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()

	filter := storage.ListFilter{}
	if trimmedKind := strings.TrimSpace(kind); trimmedKind != "" {
		filter.Kind = trimmedKind
	}

	res, err := storageProvider.List(ctx, secCtx, storageCtx, filter)
	if err != nil {
		return errfmt.Newf("failed to list objects for graph export").Wrap(err)
	}

	db, err := databook.BuildDataBookFromObjects(res.Objects, "zqk-os")
	if err != nil {
		return errfmt.Newf("failed to construct W3C Holon DataBook").Wrap(err)
	}

	normalizedFormat := strings.ToLower(strings.TrimSpace(format))
	effectiveFormat := normalizedFormat
	var outputBytes []byte
	switch normalizedFormat {
	case "turtle", "ttl", "rdf":
		outputBytes = []byte(databook.ExportToTurtle(db))
	case "databook", "json-ld", "json", "table", "":
		if effectiveFormat == "" {
			effectiveFormat = "databook"
		}
		outputBytes, err = databook.ExportToJSONLD(db)
		if err != nil {
			return errfmt.Newf("failed to serialize JSON-LD DataBook").Wrap(err)
		}
	default:
		return errfmt.Errorf("unsupported export format %q; valid formats: databook, turtle, json-ld", format)
	}

	outputPath = strings.TrimSpace(outputPath)
	if outputPath != "" && outputPath != "-" {
		if strings.ContainsRune(outputPath, '\x00') {
			return errfmt.Errorf("invalid output path: contains NUL byte")
		}
		if err := cli.WriteSafeOutputFile(cmd, outputPath, outputBytes, paths.FilePerm600); err != nil {
			return errfmt.Newf("failed to write export to %s", outputPath).Wrap(err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Exported %d holons to %s (format: %s)\n", len(db.Holons), outputPath, effectiveFormat)
		return nil
	}

	return cli.WriteOutput(cmd, outputBytes)
}
