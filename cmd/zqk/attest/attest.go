// Package attest implements the `zqk attest` command group for change attestation,
// verification, and disparity override requests.
package attest

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

const emptyValue = ""

// NewAttestCmd creates the top-level `zqk attest` command group.
func NewAttestCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAttestCommandBuilder()
	cmd.AddCommand(newRecordCmd())
	cmd.AddCommand(newVerifyCmd())
	cmd.AddCommand(newDisparityCmd())
	return cmd
}

func resolveProjectRoot(cmd *cobra.Command) (string, error) {
	return cli.ResolveContextProjectRoot(cmd)
}

func resolveIdentity(cmd *cobra.Command, projectRoot string) guard.IdentityRecord {
	// Same effective-account resolution as auth whoami / pre-edit hook (#2813/#2881):
	// ZQK_API_KEY keystore match, ZQK_ACCOUNT_ID, then ZQK_AGENT_ID seat mapping.
	acct := emptyValue
	if envAcct, ok := authcred.ResolveActiveAccountFromEnv(projectRoot); ok {
		acct = envAcct
	} else if sec := pkgctx.GetSecurityContext(cmd.Context()); sec != nil && strings.TrimSpace(sec.AccountID) != emptyValue {
		acct = strings.TrimSpace(sec.AccountID)
	}
	if acct == emptyValue {
		acct = pkgctx.GuestAccountID
	}
	sess := strings.TrimSpace(zqksession.GetCurrentID(projectRoot))
	if sess == emptyValue {
		sess = pkgctx.GetSessionID(cmd.Context())
	}
	return guard.IdentityRecord{
		AccountID:  acct,
		SessionID:  sess,
		AgentID:    strings.TrimSpace(zqkenv.AgentID().Get()),
		PersonaRef: strings.TrimSpace(zqkenv.Persona().Get()),
	}
}

func newRecordCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAttestRecordCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		var flags clipkg.FlagBag
		files := flags.StringSlice(cmd, "files")
		reason := flags.String(cmd, "reason")
		jsonOut := flags.Bool(cmd, "json")
		if err := flags.Err(); err != nil {
			return err
		}

		proc, projectRoot, err := cli.ProcessorWithProjectRoot(cmd, resolveProjectRoot)
		if err != nil {
			return err
		}
		if err := authcred.VerifyPresentedCredential(projectRoot); err != nil {
			return err
		}

		att, err := guard.RecordAttestation(proc.OperationContext(), proc.Storage(), projectRoot, guard.RecordAttestationRequest{
			Files:    files,
			Reason:   reason,
			Identity: resolveIdentity(cmd, projectRoot),
		})
		if err != nil {
			return err
		}

		if jsonOut {
			return printJSON(cmd, att)
		}
		cmd.Printf("Attestation recorded: %s\n", att.ID)
		cmd.Printf("  Account: %s\n", att.Identity.AccountID)
		cmd.Printf("  Session: %s\n", att.Identity.SessionID)
		cmd.Printf("  Files:   %s\n", strings.Join(att.Files, ", "))
		if att.EvidenceHash != emptyValue {
			cmd.Printf("  Evidence Hash: %s\n", att.EvidenceHash)
		}
		return nil
	}
	return cmd
}

func newVerifyCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAttestVerifyCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		staged, commitRange, attestID := cli.AttestationSelectionFlags(cmd)
		var flags clipkg.FlagBag
		overridePath := flags.String(cmd, "override")
		pubKeyRef := flags.String(cmd, "pub-key-ref")
		protectedPathsRef := flags.String(cmd, "protected-paths-ref")
		writePreCommit := flags.Bool(cmd, "write-precommit")
		if err := flags.Err(); err != nil {
			return err
		}
		jsonOut, projectRoot, err := cli.JSONOutputAndProjectRoot(cmd, resolveProjectRoot)
		if err != nil {
			return err
		}

		res, verifyErr := guard.VerifyAttestation(cmd.Context(), projectRoot, guard.VerifyAttestationRequest{
			AttestationID:     attestID,
			Staged:            staged,
			Range:             commitRange,
			PubKeyRef:         pubKeyRef,
			ProtectedPathsRef: protectedPathsRef,
			OverridePath:      overridePath,
			WritePreCommit:    writePreCommit,
		})
		if jsonOut && res != nil {
			if err := printJSON(cmd, res); err != nil && verifyErr == nil {
				return err
			}
			return verifyErr
		}
		if res != nil {
			if res.Valid {
				cmd.Printf("Attestation verification PASSED (%s): %s\n", res.AttestationID, res.Reason)
			} else {
				cmd.Printf("Attestation verification FAILED: %s\n", res.Reason)
				if len(res.UnattestedFiles) > 0 {
					cmd.Printf("  Unattested files in change: %s\n", strings.Join(res.UnattestedFiles, ", "))
				}
				if len(res.MissingFiles) > 0 {
					cmd.Printf("  Attested files missing from change: %s\n", strings.Join(res.MissingFiles, ", "))
				}
				for _, step := range res.Remediation {
					cmd.Printf("  Remediation: %s\n", step)
				}
			}
		}
		return verifyErr
	}
	return cmd
}

func newDisparityCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAttestDisparityCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		staged, commitRange, attestID := cli.AttestationSelectionFlags(cmd)
		var flags clipkg.FlagBag
		reason := flags.String(cmd, "reason")
		expiresInStr := flags.String(cmd, "expires-in")
		jsonOut := flags.Bool(cmd, "json")
		if err := flags.Err(); err != nil {
			return err
		}

		return cli.WithExpiresInDuration(expiresInStr, func(expiresIn time.Duration) error {
			projectRoot, err := resolveProjectRoot(cmd)
			if err != nil {
				return err
			}

			disp, err := guard.CreateDisparityRequest(cmd.Context(), projectRoot, guard.CreateDisparityInput{
				AttestationID: attestID,
				Staged:        staged,
				Range:         commitRange,
				Reason:        reason,
				ExpiresIn:     expiresIn,
			})
			if err != nil {
				return err
			}
			if jsonOut {
				return printJSON(cmd, disp)
			}
			cmd.Printf("Disparity request created: %s\n", disp.ID)
			cmd.Printf("  Attestation:  %s\n", disp.AttestationID)
			cmd.Printf("  Journal Head: %s\n", disp.JournalHead)
			cmd.Printf("  Expires At:   %s\n", disp.ExpiresAt)
			if len(disp.AddedFiles) > 0 {
				cmd.Printf("  Added Files:  %s\n", strings.Join(disp.AddedFiles, ", "))
			}
			if len(disp.MissingFiles) > 0 {
				cmd.Printf("  Missing Files: %s\n", strings.Join(disp.MissingFiles, ", "))
			}
			cmd.Printf("  Approve with: zqk gate approve %s --key <external-approver-key>\n", disp.ID)
			return nil
		})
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
