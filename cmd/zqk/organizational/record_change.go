package organizational

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// NewRecordChangeCmd creates the record-change command from the generated builder.
func NewRecordChangeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewOrganizationalRecordChangeCommandBuilder()
	cmd.Flags().String("id", "", "ID of the organizational change (OCHG-*)")
	cmd.Flags().String("change-type", "", "Type of change (restructure, split, merge, etc.)")
	cmd.Flags().String("title", "", "Title of the change")
	cmd.Flags().String("description", "", "Description of the change")
	cmd.Flags().String("affected-objects", "", "Path to YAML/JSON file defining affected objects")
	cmd.Flags().String("change-date", "", "Date/time of the change (RFC3339)")
	cmd.Flags().Bool("dry-run", false, "Simulate recording without writing to storage")
	cli.BindAsyncProgress(cmd, runRecordChange)
	return cmd
}

func runRecordChange(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		id := flags.String(cmd, "id")
		changeType := flags.String(cmd, "change-type")
		title := flags.String(cmd, "title")
		description := flags.String(cmd, "description")
		affectedObjectsPath := flags.String(cmd, "affected-objects")
		changeDateStr := flags.String(cmd, "change-date")
		dryRun := flags.Bool(cmd, "dry-run")
		if err := flags.Err(); err != nil {
			return err
		}

		if id == emptyValue || changeType == emptyValue {
			return errfmt.Errorf("--id and --change-type are required")
		}

		if title == emptyValue {
			title = changeType
		}
		if description == emptyValue {
			description = title
		}

		obj := map[string]any{
			objects.FieldKeyID:                id,
			objects.FieldKeyKind:              objects.KindOrganizationalChange,
			objects.FieldKeySchemaVersion:     objects.DefaultSchemaVersion,
			objects.FieldKeyTitle:             title,
			objects.FieldKeyDescription:       description,
			objects.FieldKeyStatus:            objects.ObjectStatusProposed,
			objects.FieldKeyChangeType:        changeType,
			objects.FieldKeyChangeDescription: description,
			objects.FieldKeyAffectedObjects:   map[string]any{},
		}

		if changeDateStr != emptyValue {
			obj[objects.FieldKeyChangeDate] = changeDateStr
		} else {
			obj[objects.FieldKeyChangeDate] = zqktime.NowRFC3339UTC()
		}

		if affectedObjectsPath != emptyValue {
			data, err := fileutil.ReadFile(affectedObjectsPath)
			if err != nil {
				logging.FluentEvent(proc.Logger()).Error("Failed to read affected-objects file", err).File(affectedObjectsPath).Log()
				return errfmt.Newf("failed to read affected-objects file").Wrap(err)
			}
			var m map[string]any
			if err := yaml.Unmarshal(data, &m); err != nil {
				if err := json.Unmarshal(data, &m); err != nil {
					return errfmt.Newf("affected-objects file must be YAML or JSON map").Wrap(err)
				}
			}
			if m != nil {
				obj[objects.FieldKeyAffectedObjects] = m
			}
		}

		if dryRun {
			logging.FluentEvent(proc.Logger()).Info("Record-change dry-run: would create organizational_change").
				ObjectID(id).
				String("change_type", changeType).
				String("title", title).
				Log()
			return nil
		}

		opCtx := pkgctx.WithCacheUpdate(proc.OperationContext(), id, objects.KindOrganizationalChange, "")
		if err := proc.Storage().Create(opCtx, proc.SecurityContext(), obj); err != nil {
			logging.FluentEvent(proc.Logger()).Error("Failed to create organizational_change", err).ObjectID(id).Log()
			return errfmt.Newf("failed to create organizational_change").Wrap(err)
		}

		logging.FluentEvent(proc.Logger()).Info("Organizational change recorded").
			ObjectID(id).
			String("change_type", changeType).
			Log()
		msg := paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
			"Organizational change recorded in draft plane (status: %s): %s\n"+
				"Note: draft-plane objects are excluded from 'zqk object list' and 'zqk object count' until promoted.\n"+
				"Run 'zqk object promote %s' to promote it into CAS.\n"+
				"Run 'zqk organizational analyze-impact --change %s' to analyze impact.\n",
			objects.ObjectStatusProposed, id, id, id,
		))
		return cli.WriteOutput(cmd, []byte(msg))
	})(cmd, args)
}
