package broker

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

func newAuditCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewBrokerAuditCommandBuilder()
	cmd.RunE = executeAuditCmd
	cmd.AddCommand(newAuditTailCmd())
	return cmd
}

func executeAuditCmd(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveProjectRoot(cmd)
	if err != nil {
		return err
	}
	verify, jsonOut, err := readAuditFlags(cmd)
	if err != nil {
		return err
	}
	if !verify {
		return errfmt.Errorf("nothing to do: pass --verify to check the audit hash chain; usage: %s", paths.CLIUsage("broker", "audit", "--verify"))
	}

	report, err := VerifyAuditChain(projectRoot)
	if err != nil {
		return err
	}
	if jsonOut {
		if err := cli.PrintJSON(cmd, report); err != nil {
			return err
		}
	} else {
		printAuditVerifyHuman(cmd, report)
	}

	if !report.OK {
		return errfmt.Errorf("broker audit verification failed (%d error(s)); first: %s; run '%s' for full diagnostics",
			report.ErrorCount, firstErrorDetail(report), paths.CLIUsage("broker", "audit", "--verify", "--json"))
	}
	return nil
}

// VerifyAuditChain verifies the broker audit hash chain and journal cross-check for projectRoot.
// Secrets in diagnostics are redacted before being returned.
func VerifyAuditChain(projectRoot string) (pkgbroker.AuditVerifyReport, error) {
	auditLog, err := pkgbroker.NewAuditLog(projectRoot)
	if err != nil {
		return pkgbroker.AuditVerifyReport{}, errfmt.Newf("audit log initialization failed").Wrap(err)
	}
	report := auditLog.VerifyReport()
	for i := range report.Findings {
		report.Findings[i].Detail = pkgbroker.RedactCredentials(report.Findings[i].Detail, nil)
	}
	return report, nil
}

func firstErrorDetail(r pkgbroker.AuditVerifyReport) string {
	for _, f := range r.Findings {
		if f.Severity == pkgbroker.AuditSeverityError {
			return f.Detail
		}
	}
	return "unknown"
}

func printAuditVerifyHuman(cmd *cobra.Command, r pkgbroker.AuditVerifyReport) {
	state := "VERIFIED"
	if !r.OK {
		state = "FAILED"
	}
	cmd.Printf("Broker Audit Verify: %s\n", state)
	cmd.Printf("  Log Path:        %s\n", r.Path)
	cmd.Printf("  Entries:         %d (journal-mirrored: %d)\n", r.EntryCount, r.JournalMirrored)
	cmd.Printf("  Head Hash:       %s\n", r.HeadHash)
	cmd.Printf("  Errors/Warnings: %d/%d\n", r.ErrorCount, r.WarningCount)
	for _, f := range r.Findings {
		cmd.Printf("  %s [%s] %s\n", strings.ToUpper(f.Severity), f.Kind, locationLabel(f))
		cmd.Printf("    %s\n", f.Detail)
		if f.Remediation != "" {
			cmd.Printf("    fix: %s\n", f.Remediation)
		}
	}
	if r.Truncated {
		cmd.Printf("  (additional findings omitted; showing first %d)\n", pkgbroker.MaxAuditVerifyFindings)
	}
}

func locationLabel(f pkgbroker.AuditVerifyFinding) string {
	parts := make([]string, 0, 3)
	if f.Index >= 0 {
		parts = append(parts, fmt.Sprintf("index=%d", f.Index))
	}
	if f.Line > 0 {
		parts = append(parts, fmt.Sprintf("line=%d", f.Line))
	}
	if f.RequestID != "" {
		parts = append(parts, "request_id="+f.RequestID)
	}
	if len(parts) == 0 {
		return "log"
	}
	return strings.Join(parts, " ")
}

func readAuditFlags(cmd *cobra.Command) (verify, jsonOut bool, err error) {
	verify, err = cli.CheckedBoolFlag(cmd, "verify")
	if err != nil {
		return false, false, err
	}
	jsonOut, err = cli.CheckedBoolFlag(cmd, "json")
	return verify, jsonOut, err
}
