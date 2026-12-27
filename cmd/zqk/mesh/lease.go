package mesh

import (
	"crypto/rand"
	"fmt"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"time"
)

// NewLeaseCmd creates the mesh lease command
func NewLeaseCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMeshLeaseCommandBuilder()
	cmd.RunE = runLease
	return cmd
}

func runLease(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		resourceID := args[0]
		var flags clipkg.FlagBag
		providerRef := flags.String(cmd, "from")
		duration := flags.Duration(cmd, "duration")
		if err := flags.Err(); err != nil {
			return err
		}

		// Resolve local identity
		kernelID, err := resolveLocalKernelID(proc.ProjectRoot())
		if err != nil {
			return err
		}

		// 1. Authenticate with provider (In a real implementation, this is an MCP call)
		token, err := generateToken()
		if err != nil {
			return err
		}

		// 2. Create lease agreement
		leaseObj := map[string]any{
			objects.FieldKeyKind:              "skill_lease",
			objects.FieldKeyTitle:             fmt.Sprintf("Lease: %s from %s", resourceID, providerRef),
			objects.FieldKeyProviderKernelRef: providerRef,
			objects.FieldKeyConsumerKernelRef: kernelID,
			objects.FieldKeyResourceRef:       resourceID,
			objects.FieldKeyTokenID:           token,
			objects.FieldKeyStatus:            objects.ObjectStatusImplemented,
		}

		if duration > 0 {
			leaseObj[objects.FieldKeyExpiresAt] = time.Now().Add(duration).Format(time.RFC3339)
		}

		// Use synchronous creation for immediate visibility in the dashboard
		syncCtx := storage.WithSyncCreateForKind(proc.OperationContext(), "skill_lease")
		if err := proc.Storage().Create(syncCtx, proc.SecurityContext(), leaseObj); err != nil {
			if !meshKindSpecInstalled(proc.ProjectRoot(), "skill_lease") {
				return errfmt.Newf("%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("failed to create lease: object kind %q spec is not installed in this project (install mesh specs via 'zqk kind-pack' or 'zqk system sync-specs')", "skill_lease"))).Wrap(err)
			}
			return errfmt.Newf("failed to create lease").Wrap(err)
		}

		return cli.WriteOutput(cmd, []byte(fmt.Sprintf(strutil.GlyphSuccessEmoji+" Lease established for %s.\nAuthorization Token: %s\n", resourceID, token)))
	})(cmd, args)
}

func generateToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", errfmt.Newf("failed to generate lease token").Wrap(err)
	}
	return fmt.Sprintf("TOK-%X", b), nil
}
