package graph

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/databook"
	"github.com/zqk-os/zqk/pkg/kindnames"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

// NewExportCmd creates a new graph export command.
func NewExportCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGraphExportCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var flags clipkg.FlagBag
		format := flags.String(cmd, "format")
		kind := flags.String(cmd, "kind")
		outputPath := flags.String(cmd, "output")
		if err := flags.Err(); err != nil {
			return err
		}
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
	storageCtx := proc.ResolvedStorageContext()

	var allObjects []map[string]any
	if trimmedKind := strings.TrimSpace(kind); trimmedKind != "" {
		res, err := storageProvider.List(ctx, secCtx, storageCtx, storage.ListFilter{Kind: trimmedKind})
		if err != nil {
			return errfmt.Newf("failed to list objects for graph export").Wrap(err)
		}
		if res != nil {
			allObjects = res.Objects
		}
	} else {
		registry := objects.GetGlobalFieldRegistry()
		if loadErr := registry.LoadFields(); loadErr != nil {
			logging.LogSwallowedError(loadErr)
		}
		kinds, kindsErr := registry.GetAllKinds()
		if kindsErr != nil || len(kinds) == 0 {
			kinds = []string{
				kindnames.Goal,
				kindnames.Milestone,
				kindnames.PriorityPlan,
				kindnames.Workstream,
				kindnames.BacklogItem,
				kindnames.Requirement,
				kindnames.Criteria,
				kindnames.TestCase,
				kindnames.Policy,
				kindnames.Persona,
				kindnames.PromptTemplate,
				kindnames.TechnicalDebt,
			}
		}
		slices.Sort(kinds)
		for _, k := range kinds {
			res, listErr := storageProvider.List(ctx, secCtx, storageCtx, storage.ListFilter{Kind: k})
			if listErr != nil || res == nil {
				continue
			}
			allObjects = append(allObjects, res.Objects...)
		}
	}

	db, err := databook.BuildDataBookFromObjects(allObjects, "zqk-os")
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
