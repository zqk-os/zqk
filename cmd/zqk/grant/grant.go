// Package grant implements the `zqk grant` command group for signed protected-path write grants.
package grant

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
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
	return cmd
}

func resolveProjectRoot(cmd *cobra.Command) (string, error) {
	if ctx := cli.GetContext(cmd); ctx != nil && strings.TrimSpace(ctx.ProjectRoot) != emptyValue {
		return strings.TrimSpace(ctx.ProjectRoot), nil
	}
	root := cli.ResolveProjectRoot(".")
	if strings.TrimSpace(root) == emptyValue {
		return emptyValue, errfmt.Errorf("project root not found; run inside a ZQK project")
	}
	return root, nil
}

func newIssueCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantIssueCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		pathsSlice, _ := cmd.Flags().GetStringSlice("paths")
		toAccount, _ := cmd.Flags().GetString("to-account")
		toSession, _ := cmd.Flags().GetString("to-session")
		oneTime, _ := cmd.Flags().GetBool("one-time")
		expiresInStr, _ := cmd.Flags().GetString("expires-in")
		reason, _ := cmd.Flags().GetString("reason")
		requiresSlice, _ := cmd.Flags().GetStringSlice("requires")
		keyPath, _ := cmd.Flags().GetString("key")
		jsonOut, _ := cmd.Flags().GetBool("json")

		var expiresIn time.Duration
		if strings.TrimSpace(expiresInStr) != emptyValue {
			d, err := time.ParseDuration(strings.TrimSpace(expiresInStr))
			if err != nil || d <= 0 {
				return errfmt.Errorf("invalid --expires-in duration %q", expiresInStr)
			}
			expiresIn = d
		}

		proc, err := cli.NewProcessor(cmd)
		if err != nil {
			return errfmt.Newf("initialize processor").Wrap(err)
		}
		projectRoot := proc.ProjectRoot()
		if strings.TrimSpace(projectRoot) == emptyValue {
			projectRoot, err = resolveProjectRoot(cmd)
			if err != nil {
				return err
			}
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
		if err != nil {
			return err
		}

		if jsonOut {
			return printJSON(cmd, g)
		}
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
		return nil
	}
	return cmd
}

func newListCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantListCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		statusFilter, _ := cmd.Flags().GetString("status")
		listCap, _ := cmd.Flags().GetBool("capability")
		capFilter, _ := cmd.Flags().GetString("capability-filter")
		jsonOut, _ := cmd.Flags().GetBool("json")

		projectRoot, err := resolveProjectRoot(cmd)
		if err != nil {
			return err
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
			return printJSON(cmd, filtered)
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
	return cmd
}

func newRevokeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGrantRevokeCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		reason, _ := cmd.Flags().GetString("reason")
		jsonOut, _ := cmd.Flags().GetBool("json")

		projectRoot, err := resolveProjectRoot(cmd)
		if err != nil {
			return err
		}
		actor := resolveGrantActor()
		if strings.HasPrefix(strings.TrimSpace(args[0]), capabilityGrantIDPrefix) {
			return runRevokeCapabilityGrant(cmd, projectRoot, args[0], actor, reason, jsonOut)
		}
		g, err := guard.RevokeGrant(projectRoot, args[0], actor, reason)
		if err != nil {
			return err
		}
		if jsonOut {
			return printJSON(cmd, g)
		}
		cmd.Printf("Write grant revoked: %s (status=%s)\n", g.ID, g.Status)
		return nil
	}
	return cmd
}

func printJSON(cmd *cobra.Command, v any) error {
	out, err := json.MarshalIndent(v, emptyValue, "  ")
	if err != nil {
		return errfmt.Newf("marshal json").Wrap(err)
	}
	cmd.Println(string(out))
	return nil
}
