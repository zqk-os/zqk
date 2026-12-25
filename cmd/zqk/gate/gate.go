package gate

import (
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"gopkg.in/yaml.v3"
)

// NewGateCmd creates the 'zqk gate' command group for cryptographic human-in-the-loop mutation approval gates.
func NewGateCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Mutation approval gate with payload digest verification",
		"Stage, review, approve, and reject mutation requests with SHA-256 payload digest tamper verification and audit ledger attribution.",
		"",
		"Verifies that the staged payload matches its recorded SHA-256 digest before approval and records --reviewer attribution in the audit ledger.",
		"Note: --reviewer records reviewer attribution only and does not perform cryptographic human-identity authentication.",
	).
		AddExample("Stage an approval request", paths.CLIUsage("gate", "stage", "--type", "mutation", "--target", "system", "--payload", "changes.json")).
		AddExample("Review a staged approval request", paths.CLIUsage("gate", "review", "APR-1730000000-abcd1234")).
		AddExample("Approve a staged mutation", paths.CLIUsage("gate", "approve", "APR-1730000000-abcd1234", "--reviewer", "operator-alice")).
		AddExample("Reject an approval request", paths.CLIUsage("gate", "reject", "APR-1730000000-abcd1234", "--reviewer", "operator-alice", "--reason", "Security concern"))

	cmd := &cobra.Command{
		Use:   "gate",
		Short: "Mutation approval gate with payload digest verification",
		Long:  "Stage, review, approve, and reject mutation requests with SHA-256 payload digest tamper verification and reviewer attribution.",
	}

	helpBuilder.ApplyToCommand(cmd)

	cmd.AddCommand(NewStageCmd())
	cmd.AddCommand(NewReviewCmd())
	cmd.AddCommand(NewApproveCmd())
	cmd.AddCommand(NewRejectCmd())
	cmd.AddCommand(NewListCmd())

	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, true)

	return cmd
}

func openGateStore(cmd *cobra.Command) (*cli.Processor, storage.ObjectStorageProvider, error) {
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return nil, nil, errfmt.Newf("failed to initialize processor: %v", err)
	}
	store := proc.Storage()
	if store == nil {
		return nil, nil, errfmt.Errorf("storage provider unavailable")
	}
	return proc, store, nil
}

type gateContext struct {
	proc       *cli.Processor
	store      storage.ObjectStorageProvider
	jsonOutput bool
}

func openGateContext(cmd *cobra.Command, flagsBag *clipkg.FlagBag) (gateContext, error) {
	jsonOutput := flagsBag.Bool(cmd, "json")
	if flagsBag.Err() != nil {
		return gateContext{}, flagsBag.Err()
	}
	proc, store, err := openGateStore(cmd)
	if err != nil {
		return gateContext{}, err
	}
	return gateContext{
		proc:       proc,
		store:      store,
		jsonOutput: jsonOutput,
	}, nil
}

func parseReviewerFlags(cmd *cobra.Command, flagsBag *clipkg.FlagBag) (string, bool, error) {
	reviewer := flagsBag.String(cmd, "reviewer")
	jsonOutput := flagsBag.Bool(cmd, "json")
	if flagsBag.Err() != nil {
		return "", false, flagsBag.Err()
	}
	if reviewer == "" {
		return "", false, errfmt.Errorf("--reviewer is required")
	}
	return reviewer, jsonOutput, nil
}

func resolveGateFormat(cmd *cobra.Command, jsonFlag bool) string {
	if jsonFlag {
		return "json"
	}
	if formatFlag := cmd.Flags().Lookup("format"); formatFlag != nil {
		return strings.ToLower(strings.TrimSpace(formatFlag.Value.String()))
	}
	return ""
}

func printGateJSON(cmd *cobra.Command, v any) error {
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return errfmt.Newf("failed to format json: %v", err)
	}
	cmd.Println(string(out))
	return nil
}

func markRequiredFlags(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		if err := cmd.MarkFlagRequired(name); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

func printGateYAML(cmd *cobra.Command, v any) error {
	out, err := yaml.Marshal(v)
	if err != nil {
		return errfmt.Newf("failed to format yaml: %v", err)
	}
	cmd.Print(string(out))
	return nil
}
