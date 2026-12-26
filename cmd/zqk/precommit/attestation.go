package precommit

import (
	"encoding/json"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/guard"
)

// NewAttestationCmd creates the `zqk pre-commit attestation` command that runs staged change
// attestation verification and records the blocking `attestation` pre-commit category.
func NewAttestationCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewPreCommitAttestationCommandBuilder()
	cmd.RunE = runPreCommitAttestation
	return cmd
}

func runPreCommitAttestation(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolvePreCommitProjectRoot(cmd)
	if err != nil {
		return err
	}
	var flags clipkg.FlagBag
	pubKeyRef := flags.String(cmd, "pub-key-ref")
	protectedPathsRef := flags.String(cmd, "protected-paths-ref")
	jsonOut := flags.Bool(cmd, "json")
	if err := flags.Err(); err != nil {
		return err
	}

	res, verifyErr := guard.VerifyAttestation(cmd.Context(), projectRoot, guard.VerifyAttestationRequest{
		Staged:            true,
		PubKeyRef:         pubKeyRef,
		ProtectedPathsRef: protectedPathsRef,
		WritePreCommit:    true,
	})
	if jsonOut && res != nil {
		if raw, mErr := json.MarshalIndent(res, emptyValue, "  "); mErr == nil {
			cmd.Println(string(raw))
		}
		return verifyErr
	}
	if res != nil {
		if res.Valid {
			cmd.Printf("Pre-commit attestation category PASSED (%s).\n", res.AttestationID)
		} else {
			cmd.Printf("Pre-commit attestation category BLOCKED: %s\n", res.Reason)
		}
	}
	return verifyErr
}
