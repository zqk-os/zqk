package feed

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// NewWakeCmd creates zqk feed wake.
func NewWakeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedWakeCommandBuilder()
	cmd.RunE = runFeedWake
	return cmd
}

func runFeedWake(cmd *cobra.Command, _ []string) error {
	var preFlags clipkg.FlagBag
	httpTarget, err := resolveFeedHTTPClientTarget(cmd, &preFlags)
	if err != nil {
		return err
	}
	if httpTarget.explicit {
		return runRemoteFeedWake(cmd, &preFlags, httpTarget)
	}
	return runLocalFeedWake(cmd)
}

func runRemoteFeedWake(cmd *cobra.Command, flags *clipkg.FlagBag, httpTarget feedHTTPClientTarget) error {
	p, err := parsePeerEventFlags(cmd, flags)
	if err != nil {
		return err
	}
	if strings.TrimSpace(p.message) == "" {
		return errfmt.Errorf("missing required parameter: message")
	}
	resp, err := doRemoteFeedJSON(cmd.Context(), httpTarget, http.MethodPost, "/v1/feed/wake", map[string]any{
		"message":     p.message,
		"agent_id":    strings.TrimSpace(p.agentID),
		"to_agent_id": strings.TrimSpace(p.toAgentID),
	})
	if err != nil {
		return errfmt.Newf("feed wake").Wrap(err)
	}
	return cli.FormatOutput(cmd, resp)
}

func runLocalFeedWake(cmd *cobra.Command) error {
	root, profile, err := resolveFeedWakeRootAndProfile(cmd)
	if err != nil {
		return err
	}
	if err := verifyExplicitFeedWakeAPIKey(root); err != nil {
		return err
	}

	var flags clipkg.FlagBag
	p, err := parsePeerEventFlags(cmd, &flags)
	if err != nil {
		return err
	}
	if !p.noWake && p.mcpTarget.explicit {
		if err := mcp.ValidateClientDialConfig(p.mcpTarget.tcpAddr, p.mcpTarget.tlsOpts); err != nil {
			return errfmt.Newf("feed wake").Wrap(err)
		}
	}

	// By policy, "wake" is doer-safe (notify-only). We do NOT check DenyPeerSteerIfDoer here.

	res, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: root,
		Message:     p.message,
		AgentID:     p.agentID,
		ToAgentID:   p.toAgentID,
		Sender:      agentfeed.FeedSenderHumanSteer, // Re-use the existing sender or similar
		EventType:   agentfeed.FeedEventTypeWake,
		SelfACK:     !p.noAck,
	})
	if err != nil {
		return errfmt.Newf("feed wake").Wrap(err)
	}
	if err := validateLiteFeedID(res.FeedID, p.feedID); err != nil {
		return err
	}

	logger := logging.GetLoggerFromProfile(profile)
	logging.Fluent(logger).Info("feed wake appended").
		Path(res.EventPath).
		String("feed_id", res.FeedID).
		String("event_id", res.EventID).
		String("delivery_mode", res.DeliveryMode).
		Log()

	var awaitID string
	if p.awaitPeerAck {
		awaitID, err = registerPeerAckAwaitHelper(logger, root, res, p.agentID, p.toAgentID, agentfeed.AwaitActionWake, "wake")
		if err != nil {
			return err
		}
	}

	wakePtr, mcpSubscribers, wakeErr := dispatchPeerWakeWithTarget(
		cmd.Context(),
		logger,
		root,
		p.message,
		res,
		p.agentID,
		p.toAgentID,
		p.noWake,
		"wake",
		p.mcpTarget,
	)
	if wakeErr != nil {
		return wakeErr
	}
	if reason := resolveWakeLogOnlyReason(p, res, wakePtr, mcpSubscribers); reason != "" {
		if p.requireDelivery || (p.mcpTarget.explicit && (res.DeliveryMode == datacell.DeliveryModeLog || res.DeliveryMode == datacell.DeliveryModeOff)) {
			return errfmt.Errorf("%s", reason)
		}
		if f, fmtErr := cmd.Flags().GetString("format"); fmtErr != nil || (f != "json" && f != "yaml") {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s\n", reason)
		}
	}
	return formatPeerWakeOutput(cmd, res, wakePtr, awaitID, mcpSubscribers)
}

func resolveWakeLogOnlyReason(p peerEventFlags, res agentfeed.AppendEventResult, wakePtr *agentfeed.PeerWakeResult, mcpSubscribers int) string {
	if p.noWake {
		return ""
	}
	if res.DeliveryMode == datacell.DeliveryModeOff || res.DeliveryMode == datacell.DeliveryModeLog {
		return fmt.Sprintf("feed wake appended to log only (delivery_mode=%s; set delivery_mode=notify or pass --no-wake for append-only)", res.DeliveryMode)
	}
	if wakePtr != nil && wakePtr.Live {
		return ""
	}
	if mcpSubscribers > 0 {
		return ""
	}
	if mcpSubscribers == 0 {
		return fmt.Sprintf("feed wake appended to log only (0 active MCP subscribers on %s)", p.mcpTarget.tcpAddr)
	}
	return "feed wake appended to log only (no live peer wake transport available)"
}

// resolveFeedWakeRootAndProfile resolves project root and logging profile without
// initializing CAS object storage so append-only feed wake stays storage-free.
func resolveFeedWakeRootAndProfile(cmd *cobra.Command) (string, string, error) {
	profile := string(pkgctx.ProfileHuman)
	var explicit string
	if cliCtx := cli.GetContext(cmd); cliCtx != nil {
		if p := strings.TrimSpace(cliCtx.Profile); p != "" {
			profile = p
		}
		if cliCtx.Context != nil {
			explicit = strings.TrimSpace(cliCtx.ProjectRoot)
		}
	}
	root := explicit
	if explicit == "" || explicit == "." {
		initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, ".")
		root = strings.TrimSpace(initCtx.GetProjectRoot())
	} else if abs, err := filepath.Abs(explicit); err == nil {
		root = abs
	}
	if root == "" {
		return "", "", errfmt.Errorf("project root not found")
	}
	return root, profile, nil
}

// verifyExplicitFeedWakeAPIKey enforces fail-closed validation whenever a caller
// explicitly supplies ZQK_API_KEY on the otherwise session-optional feed wake path.
func verifyExplicitFeedWakeAPIKey(root string) error {
	raw := zqkenv.APIKey().Get()
	if raw == "" {
		return nil
	}
	if strings.TrimSpace(raw) == "" {
		return errfmt.Errorf("unauthorized: invalid API key (blank %s)", zqkenv.APIKey().Name())
	}
	return authcred.VerifyPresentedCredential(root)
}
