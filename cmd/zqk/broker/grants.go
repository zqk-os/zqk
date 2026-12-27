package broker

import (
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	capabilityGrantIDPrefix = "CGR-"
	writeGrantIDPrefix      = "GRT-"
	statusSpentAlias        = "spent"
)

// GrantListItem is one signed capability grant with its computed lifecycle status.
// The signature is intentionally omitted from inventory output.
type GrantListItem struct {
	ID          string         `json:"id"`
	Status      string         `json:"status"`
	Capability  string         `json:"capability"`
	Principal   string         `json:"principal,omitempty"`
	PersonaRef  string         `json:"persona_ref,omitempty"`
	Role        string         `json:"role,omitempty"`
	Lifetime    string         `json:"lifetime"`
	Constraints map[string]any `json:"constraints,omitempty"`
	Reason      string         `json:"reason,omitempty"`
	IssuedBy    string         `json:"issued_by"`
	IssuedAt    time.Time      `json:"issued_at"`
	ExpiresAt   *time.Time     `json:"expires_at,omitempty"`
	KeyID       string         `json:"key_id"`
}

// GrantsListReport is the structured output of `zqk broker grants list`.
type GrantsListReport struct {
	ProjectRoot string          `json:"project_root"`
	Count       int             `json:"count"`
	StatusCount map[string]int  `json:"status_counts"`
	Grants      []GrantListItem `json:"grants"`
}

// GrantRevokeReport is the structured output of `zqk broker grants revoke`.
type GrantRevokeReport struct {
	GrantID        string    `json:"grant_id"`
	Capability     string    `json:"capability"`
	PreviousStatus string    `json:"previous_status"`
	Status         string    `json:"status"`
	RevokedBy      string    `json:"revoked_by"`
	RevokedAt      time.Time `json:"revoked_at"`
	Reason         string    `json:"reason"`
}

func newGrantsCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerGrantsCommandBuilder()
	cmd.AddCommand(newGrantsIssueCmd(), newGrantsListCmd(), newGrantsShowCmd(), newGrantsRevokeCmd())
	return cmd
}

func newGrantsListCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerGrantsListCommandBuilder()
	cmd.RunE = executeGrantsListCmd
	return cmd
}

func newGrantsRevokeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerGrantsRevokeCommandBuilder()
	cmd.RunE = executeGrantsRevokeCmd
	return cmd
}

// normalizeGrantStatusFilter validates a --status value and resolves aliases.
func normalizeGrantStatusFilter(raw string) (guard.CapabilityGrantStatus, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case emptyValue:
		return emptyValue, nil
	case statusSpentAlias:
		return guard.CapabilityStatusConsumed, nil
	case string(guard.CapabilityStatusActive), string(guard.CapabilityStatusConsumed),
		string(guard.CapabilityStatusExpired), string(guard.CapabilityStatusRevoked):
		return guard.CapabilityGrantStatus(s), nil
	default:
		return emptyValue, errfmt.Errorf("invalid --status %q (want active, consumed, expired, or revoked); example: %s",
			raw, paths.CLIUsage("broker", "grants", "list", "--status", "active"))
	}
}

func executeGrantsListCmd(cmd *cobra.Command, _ []string) error {
	return withBrokerProjectRoot(cmd, func(projectRoot string) error {
		statusRaw, err := cmd.Flags().GetString("status")
		if err != nil {
			return err
		}
		capFilter, err := cmd.Flags().GetString("capability")
		if err != nil {
			return err
		}
		principal, err := cmd.Flags().GetString("principal")
		if err != nil {
			return err
		}
		statusFilter, err := normalizeGrantStatusFilter(statusRaw)
		if err != nil {
			return err
		}
		report, err := BuildGrantsListReport(projectRoot, statusFilter, strings.TrimSpace(capFilter), strings.TrimSpace(principal), time.Now().UTC())
		if err != nil {
			return err
		}
		return emitBrokerReport(cmd, report, func() { printGrantsListHuman(cmd, report) })
	})
}

// BuildGrantsListReport loads the capability grant inventory and computes lifecycle status.
// Fails closed (returns an error) if the grant store or any grant file is unreadable.
func BuildGrantsListReport(projectRoot string, statusFilter guard.CapabilityGrantStatus, capability, principal string, now time.Time) (GrantsListReport, error) {
	store, err := guard.NewCapabilityGrantStore(projectRoot, nil)
	if err != nil {
		return GrantsListReport{}, errfmt.Newf("open capability grant store; run '%s' to inspect broker health", paths.CLIUsage("broker", "doctor")).Wrap(err)
	}
	grants, err := store.ListCapabilityGrants(guard.CapabilityGrantFilter{
		Capability:      capability,
		Principal:       principal,
		IncludeRevoked:  true,
		IncludeExpired:  true,
		IncludeConsumed: true,
		Now:             now,
	})
	if err != nil {
		return GrantsListReport{}, errfmt.Newf("list capability grants; run '%s' to inspect broker health", paths.CLIUsage("broker", "doctor")).Wrap(err)
	}

	report := GrantsListReport{
		ProjectRoot: projectRoot,
		StatusCount: map[string]int{},
		Grants:      make([]GrantListItem, 0, len(grants)),
	}
	for _, g := range grants {
		st := store.CapabilityGrantStatusOf(g, now)
		if statusFilter != emptyValue && st != statusFilter {
			continue
		}
		report.StatusCount[string(st)]++
		report.Grants = append(report.Grants, GrantListItem{
			ID:          g.ID,
			Status:      string(st),
			Capability:  g.Capability,
			Principal:   g.Principal,
			PersonaRef:  g.PersonaRef,
			Role:        g.Role,
			Lifetime:    string(g.Lifetime),
			Constraints: g.Constraints,
			Reason:      g.Reason,
			IssuedBy:    g.IssuedBy,
			IssuedAt:    g.IssuedAt,
			ExpiresAt:   g.ExpiresAt,
			KeyID:       g.KeyID,
		})
	}
	report.Count = len(report.Grants)
	return report, nil
}

func printGrantsListHuman(cmd *cobra.Command, r GrantsListReport) {
	if r.Count == 0 {
		cmd.Println("No capability grants found.")
		return
	}
	for _, g := range r.Grants {
		line := g.ID + "  [" + g.Status + "]  capability=" + g.Capability + " lifetime=" + g.Lifetime
		if target := formatGrantTarget(g); target != emptyValue {
			line += " " + target
		}
		if g.ExpiresAt != nil {
			line += " expires_at=" + g.ExpiresAt.UTC().Format(time.RFC3339)
		}
		cmd.Println(line)
	}
	cmd.Printf("%d grant(s)\n", r.Count)
}

func formatGrantTarget(g GrantListItem) string {
	parts := make([]string, 0, 3)
	if g.Principal != emptyValue {
		parts = append(parts, "account="+g.Principal)
	}
	if g.PersonaRef != emptyValue {
		parts = append(parts, "persona="+g.PersonaRef)
	}
	if g.Role != emptyValue {
		parts = append(parts, "role="+g.Role)
	}
	return strings.Join(parts, " ")
}

func executeGrantsRevokeCmd(cmd *cobra.Command, args []string) error {
	return withBrokerProjectRoot(cmd, func(projectRoot string) error {
		reason, err := cmd.Flags().GetString("reason")
		if err != nil {
			return err
		}
		report, err := RevokeCapabilityGrant(projectRoot, args[0], resolveRevokeActor(), reason, time.Now().UTC())
		if err != nil {
			return err
		}
		return emitBrokerReport(cmd, report, func() {
			cmd.Printf("Capability grant revoked: %s (capability=%s revoked_by=%s)\n", report.GrantID, report.Capability, report.RevokedBy)
		})
	})
}

func withBrokerProjectRoot(cmd *cobra.Command, run func(projectRoot string) error) error {
	projectRoot, err := resolveProjectRoot(cmd)
	if err != nil {
		return err
	}
	return run(projectRoot)
}

func emitBrokerReport(cmd *cobra.Command, report any, human func()) error {
	jsonOut, err := cmd.Flags().GetBool("json")
	if err != nil {
		return err
	}
	if jsonOut {
		return cli.PrintJSON(cmd, report)
	}
	human()
	return nil
}

// RevokeCapabilityGrant revokes a signed capability grant fail-closed: the ID must be a
// CGR- grant that exists and is not already revoked, and a reason is mandatory.
func RevokeCapabilityGrant(projectRoot, rawID, actor, reason string, now time.Time) (GrantRevokeReport, error) {
	listHint := paths.CLIUsage("broker", "grants", "list")
	grantID := strings.TrimSpace(rawID)
	reason = strings.TrimSpace(reason)

	switch {
	case grantID == emptyValue:
		return GrantRevokeReport{}, errfmt.Errorf("grant id is required; usage: %s", paths.CLIUsage("broker", "grants", "revoke", "<CGR-id>", "--reason", `"<why>"`))
	case strings.HasPrefix(grantID, writeGrantIDPrefix):
		return GrantRevokeReport{}, errfmt.Errorf("%q is a protected-path write grant, not a capability grant; use '%s'", grantID, paths.CLIUsage("grant", "revoke", grantID, "--reason", `"<why>"`))
	case !strings.HasPrefix(grantID, capabilityGrantIDPrefix):
		return GrantRevokeReport{}, errfmt.Errorf("invalid capability grant id %q (expected %s...); list ids with '%s'", grantID, capabilityGrantIDPrefix, listHint)
	case reason == emptyValue:
		return GrantRevokeReport{}, errfmt.Errorf("--reason is required to revoke %s (recorded in the guard journal); usage: %s", grantID, paths.CLIUsage("broker", "grants", "revoke", grantID, "--reason", `"<why>"`))
	}

	store, err := guard.NewCapabilityGrantStore(projectRoot, nil)
	if err != nil {
		return GrantRevokeReport{}, errfmt.Newf("open capability grant store; run '%s' to inspect broker health", paths.CLIUsage("broker", "doctor")).Wrap(err)
	}
	grants, err := store.ListCapabilityGrants(guard.CapabilityGrantFilter{
		IncludeRevoked:  true,
		IncludeExpired:  true,
		IncludeConsumed: true,
		Now:             now,
	})
	if err != nil {
		return GrantRevokeReport{}, errfmt.Newf("list capability grants; run '%s' to inspect broker health", paths.CLIUsage("broker", "doctor")).Wrap(err)
	}

	var target *guard.CapabilityGrant
	for _, g := range grants {
		if g.ID == grantID {
			target = g
			break
		}
	}
	if target == nil {
		return GrantRevokeReport{}, errfmt.Errorf("capability grant %s not found; list ids with '%s'", grantID, listHint)
	}
	previous := store.CapabilityGrantStatusOf(target, now)
	if previous == guard.CapabilityStatusRevoked {
		return GrantRevokeReport{}, errfmt.Errorf("capability grant %s is already revoked; the original revocation record is preserved (inspect with '%s')",
			grantID, paths.CLIUsage("broker", "grants", "list", "--status", "revoked"))
	}

	rev, err := store.RevokeCapabilityGrant(grantID, actor, reason)
	if err != nil {
		return GrantRevokeReport{}, errfmt.Newf("revoke capability grant %s", grantID).Wrap(err)
	}
	return GrantRevokeReport{
		GrantID:        rev.GrantID,
		Capability:     target.Capability,
		PreviousStatus: string(previous),
		Status:         string(guard.CapabilityStatusRevoked),
		RevokedBy:      rev.RevokedBy,
		RevokedAt:      rev.RevokedAt,
		Reason:         rev.Reason,
	}, nil
}

func resolveRevokeActor() string {
	if actor := strings.TrimSpace(zqkenv.AccountID().Get()); actor != emptyValue {
		return actor
	}
	return pkgctx.SystemAccountID
}
