// Package attest implements the `zqk attest` command group for change attestation,
// verification, and disparity override requests.
package attest

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/authcred"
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
	if ctx := cli.GetContext(cmd); ctx != nil && strings.TrimSpace(ctx.ProjectRoot) != emptyValue {
		return strings.TrimSpace(ctx.ProjectRoot), nil
	}
	root := cli.ResolveProjectRoot(".")
	if strings.TrimSpace(root) == emptyValue {
		return emptyValue, errfmt.Errorf("project root not found; run inside a ZQK project")
	}
	return root, nil
}

func resolveIdentity(cmd *cobra.Command, projectRoot string) guard.IdentityRecord {
	acct := strings.TrimSpace(zqkenv.AccountID().Get())
	if acct == emptyValue {
		if sec := pkgctx.GetSecurityContext(cmd.Context()); sec != nil && strings.TrimSpace(sec.AccountID) != emptyValue {
			secAcct := strings.TrimSpace(sec.AccountID)
			if secAcct != pkgctx.SystemAccountID {
				acct = secAcct
			} else if seatAcct, ok := authcred.ResolveSeatAccountFromAgentEnv(projectRoot); ok {
				acct = seatAcct
			} else {
				acct = secAcct
			}
		} else if seatAcct, ok := authcred.ResolveSeatAccountFromAgentEnv(projectRoot); ok {
			acct = seatAcct
		}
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
		files, _ := cmd.Flags().GetStringSlice("files")
		reason, _ := cmd.Flags().GetString("reason")
		jsonOut, _ := cmd.Flags().GetBool("json")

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
		staged, _ := cmd.Flags().GetBool("staged")
		commitRange, _ := cmd.Flags().GetString("range")
		attestID, _ := cmd.Flags().GetString("attestation")
		overridePath, _ := cmd.Flags().GetString("override")
		pubKeyRef, _ := cmd.Flags().GetString("pub-key-ref")
		protectedPathsRef, _ := cmd.Flags().GetString("protected-paths-ref")
		writePreCommit, _ := cmd.Flags().GetBool("write-precommit")
		jsonOut, _ := cmd.Flags().GetBool("json")

		projectRoot, err := resolveProjectRoot(cmd)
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
			_ = printJSON(cmd, res)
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
		staged, _ := cmd.Flags().GetBool("staged")
		commitRange, _ := cmd.Flags().GetString("range")
		attestID, _ := cmd.Flags().GetString("attestation")
		reason, _ := cmd.Flags().GetString("reason")
		expiresInStr, _ := cmd.Flags().GetString("expires-in")
		jsonOut, _ := cmd.Flags().GetBool("json")

		var expiresIn time.Duration
		if strings.TrimSpace(expiresInStr) != emptyValue {
			d, err := time.ParseDuration(strings.TrimSpace(expiresInStr))
			if err != nil || d <= 0 {
				return errfmt.Errorf("invalid --expires-in duration %q", expiresInStr)
			}
			expiresIn = d
		}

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
