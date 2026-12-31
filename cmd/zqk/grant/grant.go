// Package grant implements the `zqk grant` command group for signed protected-path write grants.
package grant

import (
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/guard"
)

const emptyValue = ""

// NewGrantCmd creates the top-level `zqk grant` command group.
func NewGrantCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantCommandBuilder()
	cmd.AddCommand(newIssueCmd())
	cmd.AddCommand(newRequestCmd())
	cmd.AddCommand(newApproveCmd())
	cmd.AddCommand(newListCmd())
	cmd.AddCommand(newRevokeCmd())
	cmd.AddCommand(newDelegateCmd())
	cmd.AddCommand(newVerifyCmd())
	cmd.AddCommand(newExportCmd())
	cmd.AddCommand(newImportCmd())
	cmd.AddCommand(newTrustAnchorCmd())
	return cmd
}

func resolveProjectRoot(cmd *cobra.Command) (string, error) {
	return cli.ResolveContextProjectRoot(cmd)
}

func newIssueCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantIssueCommandBuilder()
	cmd.RunE = runIssueGrantCmd
	return cmd
}

func runIssueGrantCmd(cmd *cobra.Command, _ []string) error {
	var flags clipkg.FlagBag
	pathsSlice := flags.StringSlice(cmd, "paths")
	toAccount := flags.String(cmd, "to-account")
	toSession := flags.String(cmd, "to-session")
	oneTime := flags.Bool(cmd, "one-time")
	expiresInStr := flags.String(cmd, "expires-in")
	reason := flags.String(cmd, "reason")
	requiresSlice := flags.StringSlice(cmd, "requires")
	keyPath := flags.String(cmd, "key")
	jsonOut := flags.Bool(cmd, "json")
	if err := flags.Err(); err != nil {
		return err
	}

	return cli.WithExpiresInDuration(expiresInStr, func(expiresIn time.Duration) error {
		proc, projectRoot, err := cli.ProcessorWithProjectRoot(cmd, resolveProjectRoot)
		if err != nil {
			return err
		}

		g, err := guard.IssueGrant(proc.OperationContext(), proc.Storage(), projectRoot, guard.IssueGrantRequest{
			Paths:     pathsSlice,
			AccountID: toAccount,
			SessionID: toSession,
			OneTime:   oneTime,
			ExpiresIn: expiresIn,
			Reason:    reason,
			Requires:  requiresSlice,
			KeyPath:   keyPath,
		})
		return writeGrantMutationOutput(cmd, g, err, jsonOut, func() {
			printIssuedWriteGrant(cmd, g)
		})
	})
}

func printIssuedWriteGrant(cmd *cobra.Command, g *guard.WriteGrant) {
	cmd.Printf("Write grant issued: %s\n", g.ID)
	cmd.Printf("  Account:    %s\n", g.AccountID)
	cmd.Printf("  Session:    %s\n", g.SessionID)
	cmd.Printf("  Paths:      %s\n", strings.Join(g.Paths, ", "))
	cmd.Printf("  One-Time:   %v\n", g.OneTime)
	if g.ExpiresAt != emptyValue {
		cmd.Printf("  Expires At: %s\n", g.ExpiresAt)
	}
	if len(g.Requires) > 0 {
		cmd.Printf("  Requires:   %s\n", strings.Join(g.Requires, ", "))
	}
	cmd.Printf("  Issued By:  %s\n", g.IssuedBy)
}

func newListCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantListCommandBuilder()
	cmd.RunE = runListGrantCmd
	return cmd
}

func runListGrantCmd(cmd *cobra.Command, _ []string) error {
	var flags clipkg.FlagBag
	statusFilter := flags.String(cmd, "status")
	listCap := flags.Bool(cmd, "capability")
	capFilter := flags.String(cmd, "capability-filter")
	listDelegation := flags.Bool(cmd, "delegation")
	seatFilter := flags.String(cmd, "seat")
	jsonOut, projectRoot, err := cli.JSONOutputAndProjectRootAfterFlags(cmd, flags.Err(), resolveProjectRoot)
	if err != nil {
		return err
	}
	if listDelegation || strings.TrimSpace(seatFilter) != emptyValue {
		return runListDelegationGrants(cmd, projectRoot, seatFilter, statusFilter, jsonOut)
	}
	if listCap || strings.TrimSpace(capFilter) != emptyValue {
		return runListCapabilityGrants(cmd, projectRoot, capFilter, statusFilter, jsonOut)
	}
	grants, err := guard.ListGrants(projectRoot)
	if err != nil {
		return err
	}

	filtered := make([]*guard.WriteGrant, 0, len(grants))
	for _, g := range grants {
		if statusFilter != emptyValue && !strings.EqualFold(g.Status, statusFilter) {
			continue
		}
		filtered = append(filtered, g)
	}

	if jsonOut {
		return cli.PrintJSON(cmd, filtered)
	}
	if len(filtered) == 0 {
		cmd.Println("No write grants found.")
		return nil
	}
	for _, g := range filtered {
		cmd.Printf("%s  [%s]  account=%s session=%s paths=%s\n", g.ID, g.Status, g.AccountID, g.SessionID, strings.Join(g.Paths, ","))
	}
	return nil
}

func newRevokeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantRevokeCommandBuilder()
	cmd.RunE = runRevokeGrantCmd
	return cmd
}

func runRevokeGrantCmd(cmd *cobra.Command, args []string) error {
	reason, err := cmd.Flags().GetString("reason")
	if err != nil {
		return err
	}
	jsonOut, projectRoot, err := cli.JSONOutputAndProjectRoot(cmd, resolveProjectRoot)
	if err != nil {
		return err
	}
	actor := resolveGrantActor()
	if strings.HasPrefix(strings.TrimSpace(args[0]), delegationGrantIDPrefix) {
		return runRevokeDelegationGrant(cmd, projectRoot, args[0], actor, reason, jsonOut)
	}
	if strings.HasPrefix(strings.TrimSpace(args[0]), capabilityGrantIDPrefix) {
		return runRevokeCapabilityGrant(cmd, projectRoot, args[0], actor, reason, jsonOut)
	}
	g, err := guard.RevokeGrant(projectRoot, args[0], actor, reason)
	return writeGrantMutationOutput(cmd, g, err, jsonOut, func() {
		cmd.Printf("Write grant revoked: %s (status=%s)\n", g.ID, g.Status)
	})
}

func writeGrantMutationOutput(cmd *cobra.Command, value any, opErr error, jsonOut bool, writeText func()) error {
	if opErr != nil {
		return opErr
	}
	if jsonOut {
		return cli.PrintJSON(cmd, value)
	}
	writeText()
	return nil
}

func withGrantProjectRoot(cmd *cobra.Command, fn func(projectRoot string) error) error {
	projectRoot, err := resolveProjectRoot(cmd)
	if err != nil {
		return err
	}
	return fn(projectRoot)
}
