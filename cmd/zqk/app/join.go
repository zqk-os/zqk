package app

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
)

var joinIdentityManagerProvider = federation.NewIdentityManager

func NewJoinCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewGraphJoinCommandBuilder()
	cmd.Use = "join <peer-url>"
	cmd.Args = cobra.ExactArgs(1)
	cmd.Flags().String("alias", "", "peer alias")
	cmd.Flags().Bool("interactive", false, "prompt for confirmation")
	cli.BindAsyncProgress(cmd, runJoin)
	return cmd
}

func runJoin(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		peerURL := args[0]
		var flags clipkg.FlagBag
		alias := flags.String(cmd, "alias")
		interactive := flags.Bool(cmd, "interactive")
		if err := flags.Err(); err != nil {
			return err
		}

		cyan, green, yellow := cli.StandardColorPrinters()

		resp, err := handshakeJoinPeer(cmd, proc, peerURL, cyan)
		if err != nil {
			return err
		}

		printJoinDiscovery(cmd, resp, cyan, green, yellow)
		alias = resolveJoinAlias(alias, resp.KernelID)

		if interactive {
			confirmed, confirmErr := confirmJoinInteractive(cmd, alias, cyan)
			if confirmErr != nil {
				return confirmErr
			}
			if !confirmed {
				return nil
			}
		}

		fmt.Fprintf(cmd.OutOrStdout(), "%s Registering %s in local kernel...\n", cyan("➤"), cyan(resp.KernelID))
		if err := registerJoinedPeer(proc, peerURL, alias, resp); err != nil {
			return err
		}

		fmt.Fprintf(cmd.OutOrStdout(), "%s Success! Welcome to the Sovereign Mesh.\n", green("✔"))
		logging.FluentEvent(proc.Logger()).Info("Joined Sovereign Mesh").
			String("peer_url", peerURL).
			String("peer_id", resp.KernelID).
			String("alias", alias).
			Log()

		return nil
	})(cmd, args)
}

func handshakeJoinPeer(
	cmd *cobra.Command,
	proc *cli.Processor,
	peerURL string,
	cyan func(a ...any) string,
) (*federation.HandshakeResponse, error) {
	fmt.Fprintf(cmd.OutOrStdout(), "%s Initializing Sovereign Identity...\n", cyan("➤"))
	idManager := joinIdentityManagerProvider(proc.ProjectRoot())
	kernelID, err := idManager.GetKernelID()
	if err != nil {
		return nil, errfmt.Newf("failed to resolve kernel identity").Wrap(err)
	}
	publicKey, err := idManager.GetPublicKey()
	if err != nil {
		return nil, errfmt.Newf("failed to resolve kernel public key").Wrap(err)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "%s Connecting to %s...\n", cyan("➤"), peerURL)
	beatTimer := time.NewTimer(500 * time.Millisecond)
	select {
	case <-proc.OperationContext().Done():
		beatTimer.Stop()
		return nil, proc.OperationContext().Err()
	case <-beatTimer.C:
	}

	caps := []federation.Capability{
		{Kind: "skill", ID: "storage", Name: "Object Storage"},
		{Kind: "skill", ID: "compute", Name: "Goroutine Pool"},
	}

	handshaker := federation.NewMCPHandshaker(kernelID, publicKey, nil)
	req := federation.HandshakeRequest{
		ProtocolVersion: "1.0.0",
		Capabilities:    caps,
		Timestamp:       time.Now(),
	}

	resp, err := handshaker.Initiate(proc.OperationContext(), peerURL, req)
	if err != nil {
		return nil, errfmt.Newf("failed to join peer").Wrap(err)
	}
	if !resp.Accepted {
		return nil, errfmt.Errorf("peer declined handshake: %s", resp.Message)
	}
	return resp, nil
}

func printJoinDiscovery(
	cmd *cobra.Command,
	resp *federation.HandshakeResponse,
	cyan, green, yellow func(a ...any) string,
) {
	fmt.Fprintf(cmd.OutOrStdout(), "%s Peer identified: %s\n", green("✔"), cyan(resp.KernelID))
	fmt.Fprintf(cmd.OutOrStdout(), "%s Trust Level: %s\n", yellow(strutil.GlyphInfoText), cyan("Verified (FHP v1.0)"))
	fmt.Fprintf(cmd.OutOrStdout(), "\n%s Advertised Capabilities:\n", yellow("✦"))
	for _, c := range resp.Capabilities {
		fmt.Fprintf(cmd.OutOrStdout(), "  - %s (%s): %s\n", cyan(c.ID), yellow(c.Kind), c.Name)
	}
}

func resolveJoinAlias(alias, kernelID string) string {
	if alias != EmptyValue {
		return alias
	}
	derived := strings.ToLower(kernelID)
	derived = strings.TrimPrefix(derived, "rem-")
	derived = strings.TrimPrefix(derived, "ker-")
	parts := strings.Split(derived, "-")
	if len(parts) > 1 {
		return parts[len(parts)-1]
	}
	return derived
}

func confirmJoinInteractive(cmd *cobra.Command, alias string, cyan func(a ...any) string) (bool, error) {
	fmt.Fprintf(cmd.OutOrStdout(), "\nJoin this peer as %s? [Y/n]: ", cyan(alias))
	var input string
	if _, err := fmt.Scanln(&input); err != nil && !errors.Is(err, io.EOF) && !strings.Contains(err.Error(), "unexpected newline") {
		return false, errfmt.Newf("read join confirmation").Wrap(err)
	}
	if input != EmptyValue && !strings.EqualFold(input, "y") && !strings.EqualFold(input, "yes") {
		fmt.Fprintln(cmd.OutOrStdout(), "Aborted.")
		return false, nil
	}
	return true, nil
}

func registerJoinedPeer(proc *cli.Processor, peerURL, alias string, resp *federation.HandshakeResponse) error {
	remoteState := &federation.RemoteKernelState{
		ID:            resp.KernelID,
		Endpoint:      peerURL,
		PublicKey:     resp.PublicKey,
		Capabilities:  resp.Capabilities,
		LastHandshake: time.Now(),
	}

	peerObj := remoteState.ToMap()
	if alias != EmptyValue {
		peerObj[objects.FieldKeyTitle] = fmt.Sprintf("Peer: %s (%s)", resp.KernelID, alias)
	}

	syncCtx := storage.WithSyncCreateForKind(proc.OperationContext(), objects.KindRemoteKernel)
	peerID := objects.GetString(peerObj, objects.FieldKeyID)
	if err := proc.Storage().Create(syncCtx, proc.SecurityContext(), peerObj); err != nil {
		if updateErr := proc.Storage().Update(syncCtx, proc.SecurityContext(), peerID, peerObj); updateErr != nil {
			return errfmt.Newf("failed to update registered peer").Wrap(updateErr)
		}
	}
	return nil
}
