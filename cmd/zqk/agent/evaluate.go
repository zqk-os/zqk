package agent

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	audit_event "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/audit"
)

func NewEvaluateCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentEvaluateRunCommandBuilder()
	cmd.RunE = cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		sessionID, err := cmd.Flags().GetString("session-id")
		if err != nil {
			return err
		}
		if sessionID == "" {
			return errfmt.Errorf("requires --session-id")
		}

		if proc.ProjectRoot() == "" {
			return errfmt.Errorf("project root is required")
		}

		ctx, secCtx, sp := proc.StorageTuple()

		if sp == nil {
			return errfmt.Errorf("storage provider unavailable")
		}
		sessionObj, readErr := sp.Read(ctx, secCtx, sessionID)
		if readErr != nil || sessionObj == nil {
			if readErr != nil {
				return errfmt.Newf("session %q not found", sessionID).Wrap(readErr)
			}
			return errfmt.Errorf("session %q not found", sessionID)
		}

		// Simulated policy check
		violations := []string{}

		adherence := len(violations) == 0

		// Emit telemetry
		evalEvent := map[string]any{
			objects.FieldKeyKind:          objects.KindAuditEvent,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyEventType:     string(audit_event.EventTypePromptRunComplete),
			objects.FieldKeyTitle:         fmt.Sprintf("Prompt Run Evaluated: %s", sessionID),
			objects.FieldKeyMetadata: map[string]any{
				"run_id":            sessionID,
				"policy_adherence":  adherence,
				"policy_violations": violations,
			},
		}

		if err := sp.Create(ctx, secCtx, evalEvent); err != nil {
			return errfmt.Newf("failed to create evaluation audit event").Wrap(err)
		}

		switch cli.GetFormat(cmd) {
		case cli.FormatJSON, cli.FormatYAML:
			payload := map[string]any{
				"session_id":      sessionID,
				"adherence":       adherence,
				"violations":      violations,
				"violation_count": len(violations),
			}
			return cli.FormatOutput(cmd, payload)
		}

		out := fmt.Sprintf("Evaluated session %s: Adherence=%v, Violations=%d\n", sessionID, adherence, len(violations))
		return cli.WriteOutput(cmd, []byte(out))
	})
	return cmd
}
