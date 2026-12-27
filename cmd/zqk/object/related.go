package object

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// NewRelatedCmd creates a new related command
// Generated from command spec - DO NOT EDIT MANUALLY (use spec file as source of truth)
func NewRelatedCmd() *cobra.Command {
	// Use generated builder from spec
	cmd := bldr_cli_cmd_v1.NewObjectRelatedCommandBuilder()
	// Add RunE implementation
	cli.BindAsyncProgress(cmd, runRelated)
	return cmd
}

func runRelated(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		id := args[0]

		// Get flags
		depth, err := cmd.Flags().GetInt("depth")
		if err != nil {
			depth = 1 // Default depth
		}
		if depth < 1 {
			depth = 1
		}

		var relationshipType string
		if cmd.Flags().Lookup("relationship") != nil {
			var flagBag clipkg.FlagBag
			relationshipType = flagBag.String(cmd, "relationship")
			if err := flagBag.Err(); err != nil {
				return err
			}
		}

		logging.FluentEvent(proc.Logger()).Debug("Finding related objects").
			ObjectID(id).
			Int("depth", depth).
			String("relationship", relationshipType).
			Log()

		// Get related objects
		related, err := proc.Storage().GetRelated(
			proc.OperationContext(),
			proc.SecurityContext(),
			id,
			relationshipType,
			depth,
		)
		if err != nil {
			logging.FluentEvent(proc.Logger()).Error("Failed to find related objects", err).
				ObjectID(id).
				Log()
			return cli.Guard(cmd).Err(err).Wrapf("failed to find related objects: %w").Return()
		}

		logging.FluentEvent(proc.Logger()).Debug("Found related objects").
			ObjectID(id).
			Int("count", len(related)).
			Log()

		// Output based on format
		format := proc.Format()
		switch format {
		case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
			// Use FormatOutput for structured data (JSON/YAML)
			return cli.FormatOutput(cmd, related)
		case cli.FormatTable:
			// Use custom table formatting for better readability
			return outputTableArray(cmd, related)
		default:
			// Default to FormatOutput (will use YAML)
			return cli.FormatOutput(cmd, related)
		}
	})(cmd, args)
}

func outputTableArray(cmd *cobra.Command, objs []map[string]any) error {
	var buf strings.Builder

	if len(objs) == 0 {
		buf.WriteString("No related objects found.\n")
		return cli.WriteOutput(cmd, []byte(buf.String()))
	}

	rows := make([][]string, len(objs))
	for i, obj := range objs {
		rows[i] = objectTableCells(obj)
	}
	buf.WriteString(strutil.Table{
		Headers:         relatedTableHeaders,
		HeaderRule:      "-",
		HeaderRuleWidth: relatedTableRuleWidth,
		Rows:            rows,
		Widths:          relatedTableWidths,
		Separator:       strutil.NarrowColumnSeparator,
	}.String())

	fmt.Fprintf(&buf, "\nTotal: %d object(s)\n", len(objs))
	return cli.WriteOutput(cmd, []byte(buf.String()))
}

const (
	objectTableTitleMaxRunes = 57
	relatedTableRuleWidth    = 95
)

var (
	relatedTableHeaders = []string{"ID", "Kind", "Title"}
	relatedTableWidths  = []int{15, 20, 60}
)

// objectTableCells returns the ID, kind and rune-truncated title cells of obj.
func objectTableCells(obj map[string]any) []string {
	return []string{
		objects.GetString(obj, objects.FieldKeyID),
		objects.GetString(obj, objects.FieldKeyKind),
		strutil.TruncateRunes(objects.GetString(obj, objects.FieldKeyTitle), objectTableTitleMaxRunes),
	}
}
