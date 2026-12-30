package feed

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// requireProjectRoot ensures the project root can be resolved, returning a standardized error otherwise.
func requireProjectRoot(proc *cli.Processor) (string, error) {
	if proc == nil {
		return "", errfmt.Errorf("processor is nil")
	}
	root := proc.ProjectRoot()
	if root == "" {
		return "", errfmt.Errorf("project root not found")
	}
	return root, nil
}

// requireAuthenticatedFeedProcessor verifies that proc carries a non-guest authenticated SecurityContext.
func requireAuthenticatedFeedProcessor(proc *cli.Processor) (*pkgctx.SecurityContext, error) {
	if proc == nil {
		return nil, agentfeed.ErrFeedUnauthenticated
	}
	sec := proc.SecurityContext()
	if sec == nil {
		return nil, agentfeed.ErrFeedUnauthenticated
	}
	if err := agentfeed.ValidateAuthenticatedFeedCaller(sec.AccountID, sec.Roles); err != nil {
		return nil, err
	}
	return sec, nil
}

// authorizeFeedSeatForProcessor enforces fail-closed authentication and seat ownership.
func authorizeFeedSeatForProcessor(proc *cli.Processor, targetAgentID string) error {
	sec, err := requireAuthenticatedFeedProcessor(proc)
	if err != nil {
		return err
	}
	return agentfeed.AuthorizeFeedSeat(sec.AccountID, sec.Roles, sec.Permissions, targetAgentID)
}

// validateAndAuthorizeCallerSeat validates agentID syntax/reserved identities and enforces seat ownership.
func validateAndAuthorizeCallerSeat(proc *cli.Processor, agentID string) error {
	if err := agentfeed.ValidateCallerAgentID(agentID); err != nil {
		return err
	}
	return authorizeFeedSeatForProcessor(proc, agentID)
}

// requireAuthorizedAgentID requires a non-empty --agent-id and enforces seat ownership.
func requireAuthorizedAgentID(proc *cli.Processor, agentID string) error {
	if strings.TrimSpace(agentID) == "" {
		return errfmt.Errorf("--agent-id is required")
	}
	return authorizeFeedSeatForProcessor(proc, agentID)
}

// authorizeFeedTailForProcessor enforces fail-closed authentication and seat-scoped tail filtering.
func authorizeFeedTailForProcessor(proc *cli.Processor, agentID, toAgentID string) error {
	sec, err := requireAuthenticatedFeedProcessor(proc)
	if err != nil {
		return err
	}
	return agentfeed.AuthorizeFeedTail(sec.AccountID, sec.Roles, sec.Permissions, agentID, toAgentID)
}

// withFeedRoot wraps cli.WithProcessor, enforces a verified authenticated identity,
// and extracts the verified project root and a fresh FlagBag.
func withFeedRoot(fn func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
			if _, err := requireAuthenticatedFeedProcessor(proc); err != nil {
				return err
			}
			root, err := requireProjectRoot(proc)
			if err != nil {
				return err
			}
			var flags clipkg.FlagBag
			return fn(cmd, proc, root, &flags)
		})(cmd, args)
	}
}

// validateSeatAndPersona verifies that agentID and personaRef are non-empty and distinct.
func validateSeatAndPersona(agentID, personaRef string) error {
	if personaRef == "" {
		return errfmt.Errorf("--persona-ref is required (kernel persona PER-*)")
	}
	if agentID == "" {
		return errfmt.Errorf("--agent-id is required (unique swarm seat; not the persona id)")
	}
	if strings.EqualFold(agentID, personaRef) {
		return errfmt.Errorf("--agent-id must differ from --persona-ref (seat vs kernel persona)")
	}
	return nil
}

// validatePersonaRef reads and verifies that the given personaRef resolves to a valid persona object.
func validatePersonaRef(proc *cli.Processor, personaRef string) (map[string]any, error) {
	return resolveAndValidatePersona(proc, personaRef, "")
}

// resolveAndValidatePersona reads and verifies that the given personaRef resolves to a valid persona object.
// If opName is non-empty, error messages are formatted as "feed <opName>: resolve persona <ref>".
func resolveAndValidatePersona(proc *cli.Processor, personaRef, opName string) (map[string]any, error) {
	if proc == nil {
		return nil, errfmt.Errorf("processor is nil")
	}
	persona, err := proc.Storage().Read(proc.OperationContext(), proc.SecurityContext(), personaRef)
	if err != nil {
		if opName != "" {
			return nil, errfmt.Newf("feed %s: resolve persona %s", opName, personaRef).Wrap(err)
		}
		return nil, errfmt.Newf("resolve persona %s", personaRef).Wrap(err)
	}
	kind, _ := persona[objects.FieldKeyKind].(string)
	if !strings.EqualFold(strings.TrimSpace(kind), "persona") {
		return nil, errfmt.Errorf("--persona-ref %q is kind %q (want persona)", personaRef, kind)
	}
	return persona, nil
}

// validateUsablePersonaStatus verifies the persona status is active/approved/implemented and not archived/error/rejected/deprecated.
func validateUsablePersonaStatus(persona map[string]any, personaRef string) error {
	status, _ := persona[objects.FieldKeyStatus].(string)
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "approved", "implemented", "active":
		return nil
	case "archived", "error", "rejected", "deprecated":
		return errfmt.Errorf("persona %s has status %q (not usable for mesh stamp)", personaRef, status)
	default:
		if strings.TrimSpace(status) == "" {
			return errfmt.Errorf("persona %s has empty status", personaRef)
		}
		return nil
	}
}

// newPersonaFeedResult initializes a feed result populated with persona and agent IDs.
func newPersonaFeedResult(cmd *cobra.Command, res agentfeed.AppendEventResult, personaRef, agentID string) map[string]any {
	out := feedResult(cmd, res, nil)
	out[objects.FieldKeyPersonaRef] = personaRef
	out[objects.FieldKeyAgentID] = agentID
	return out
}

// dispatchPeerWake performs the shared MCP IPC probe and peer wake dispatch.
func dispatchPeerWake(
	ctx context.Context,
	logger logging.Logger,
	root string,
	message string,
	res agentfeed.AppendEventResult,
	agentID string,
	toAgentID string,
	noWake bool,
	opName string,
) (*agentfeed.PeerWakeResult, int) {
	wakePtr, mcpSubscribers, err := dispatchPeerWakeWithTarget(ctx, logger, root, message, res, agentID, toAgentID, noWake, opName, feedMCPClientTarget{})
	if err != nil {
		logging.Fluent(logger).Warn("feed "+opName+" peer wake dispatch failed").
			WithError(err).
			String("event_id", res.EventID).
			Log()
	}
	return wakePtr, mcpSubscribers
}

func probePeerWakeMCP(
	ctx context.Context,
	logger logging.Logger,
	root string,
	message string,
	res agentfeed.AppendEventResult,
	agentID string,
	opName string,
	mcpTarget feedMCPClientTarget,
) (mcp.FeedSteerMCPWakeResult, error) {
	probe := mcp.ProbeFeedSteerMCPWakeWithTLS(ctx, mcpTarget.tcpAddr, mcpTarget.tlsOpts, root, message, agentID, res.EventID, logger)
	if probe.PublishErr == nil {
		logging.Fluent(logger).Info("feed "+opName+" MCP daemon IPC wake delivered").
			String("event_id", res.EventID).
			Log()
	} else {
		logging.Fluent(logger).Warn("feed "+opName+" MCP daemon IPC publish failed").
			String("error", probe.PublishErr.Error()).
			Log()
	}
	if probe.QueryErr != nil {
		logging.Fluent(logger).Warn("feed "+opName+" MCP subscriber count query failed").
			String("error", probe.QueryErr.Error()).
			Log()
	} else if probe.SubscribersProbed {
		logging.Fluent(logger).Info("feed "+opName+" MCP subscriber count").
			Int("subscriber_count", probe.SubscriberCount).
			Log()
	}
	if mcpTarget.explicit {
		if probe.PublishErr != nil {
			return probe, errfmt.Newf("feed %s: MCP wake publish to %s failed", opName, mcpTarget.tcpAddr).Wrap(probe.PublishErr)
		}
		if probe.QueryErr != nil {
			return probe, errfmt.Newf("feed %s: MCP subscriber query on %s failed", opName, mcpTarget.tcpAddr).Wrap(probe.QueryErr)
		}
	}
	return probe, nil
}

func dispatchPeerWakeWithTarget(
	ctx context.Context,
	logger logging.Logger,
	root string,
	message string,
	res agentfeed.AppendEventResult,
	agentID string,
	toAgentID string,
	noWake bool,
	opName string,
	mcpTarget feedMCPClientTarget,
) (*agentfeed.PeerWakeResult, int, error) {
	var wake agentfeed.PeerWakeResult
	var wakePtr *agentfeed.PeerWakeResult
	mcpSubscribers := -1
	mcpSubscribersProbed := false
	mcpIPCDelivered := false

	if res.NonInterrupting {
		wake = agentfeed.WakePeerOpts(ctx, agentfeed.WakePeerOptions{
			ProjectRoot:     root,
			Message:         message,
			InReplyTo:       res.EventID,
			FromAgentID:     agentID,
			DeliveryMode:    res.DeliveryMode,
			ToAgentID:       toAgentID,
			NonInterrupting: true,
			InFlightRePrime: res.InFlightRePrime,
		})
		wakePtr = &wake
		logging.Fluent(logger).Info("feed "+opName+" non-interrupting steering delivered in-flight").
			String("event_id", res.EventID).
			String("transport", wake.Transport).
			Bool("delivery_receipt", wake.DeliveryReceipt).
			Log()
		return wakePtr, mcpSubscribers, nil
	}

	shouldNotifyMCP := !noWake && agentfeed.ShouldWakePeer(res.DeliveryMode) && res.DeliveryMode == datacell.DeliveryModeNotify && (!zqkenv.IsCommunityEdition || mcpTarget.explicit)
	if shouldNotifyMCP {
		probe, probeErr := probePeerWakeMCP(ctx, logger, root, message, res, agentID, opName, mcpTarget)
		mcpIPCDelivered = probe.IPCDelivered
		mcpSubscribersProbed = probe.SubscribersProbed
		mcpSubscribers = probe.SubscriberCount
		if probeErr != nil {
			return nil, mcpSubscribers, probeErr
		}
	}

	if !zqkenv.IsCommunityEdition && !noWake && agentfeed.ShouldWakePeer(res.DeliveryMode) {
		wake = agentfeed.WakePeerOpts(ctx, agentfeed.WakePeerOptions{
			ProjectRoot:          root,
			Message:              message,
			InReplyTo:            res.EventID,
			FromAgentID:          agentID,
			DeliveryMode:         res.DeliveryMode,
			ToAgentID:            toAgentID,
			MCPIPCDelivered:      mcpIPCDelivered,
			MCPSubscribersProbed: mcpSubscribersProbed,
			MCPSubscriberCount:   mcpSubscribers,
			NonInterrupting:      res.NonInterrupting,
			InFlightRePrime:      res.InFlightRePrime,
		})
		wakePtr = &wake
		if unrepaired, reason, detail := agentfeed.IsUnrepairedWake(wake); unrepaired {
			alertMsg := agentfeed.AlertUnrepairedWakeForProject(root, res.EventID, detail, reason)
			logging.Fluent(logger).Warn("feed "+opName+" peer wake unrepaired (event still appended; human alerted)").
				String("reason", string(reason)).
				String("detail", detail).
				String("alert", alertMsg).
				String("transport", wake.Transport).
				Path(wake.Script).
				Log()
		} else if wake.Attempted {
			logging.Fluent(logger).Info("feed "+opName+" peer wake attempted").
				Path(wake.Script).
				String("transport", wake.Transport).
				String("delivery_receipt", fmt.Sprintf("%v", wake.DeliveryReceipt)).
				Bool("live", wake.Live).
				Log()
		}
	} else if zqkenv.IsCommunityEdition && !noWake && agentfeed.ShouldWakePeer(res.DeliveryMode) {
		logging.Fluent(logger).Info("feed "+opName+": community edition skips Studio mesh wake membrane").
			String("delivery_mode", res.DeliveryMode).
			Log()
	}

	return wakePtr, mcpSubscribers, nil
}

// formatPeerWakeOutput formats the final CLI output map for steer/wake results.
func formatPeerWakeOutput(
	cmd *cobra.Command,
	res agentfeed.AppendEventResult,
	wakePtr *agentfeed.PeerWakeResult,
	awaitID string,
	mcpSubscribers int,
) error {
	out := feedResult(cmd, res, wakePtr)
	if awaitID != "" {
		out["peer_ack_await_id"] = awaitID
		out["await_peer_ack"] = true
	}
	if mcpSubscribers >= 0 {
		out["mcp_subscribers"] = mcpSubscribers
	}
	if wakePtr != nil && wakePtr.Transport != "" {
		out["peer_wake_transport"] = wakePtr.Transport
	}
	if wakePtr != nil && wakePtr.NonInterrupting {
		out["non_interrupting"] = true
	}
	if res.InFlightRePrime {
		out["in_flight_reprime"] = true
	}
	return cli.FormatOutput(cmd, out)
}

type peerEventFlags struct {
	message         string
	agentID         string
	feedID          string
	noAck           bool
	noWake          bool
	requireDelivery bool
	toAgentID       string
	awaitPeerAck    bool
	nonInterrupting bool
	reprime         bool
	mcpTarget       feedMCPClientTarget
}

func parsePeerEventFlags(cmd *cobra.Command, flags *clipkg.FlagBag) (peerEventFlags, error) {
	p := peerEventFlags{
		message:      flags.String(cmd, "message"),
		agentID:      flags.String(cmd, "agent-id"),
		feedID:       flags.String(cmd, "feed-id"),
		noAck:        flags.Bool(cmd, "no-ack"),
		noWake:       flags.Bool(cmd, "no-wake"),
		toAgentID:    flags.String(cmd, "to-agent-id"),
		awaitPeerAck: flags.Bool(cmd, "await-peer-ack"),
	}
	if cmd.Flags().Lookup("require-delivery") != nil {
		p.requireDelivery = flags.Bool(cmd, "require-delivery")
	}
	if cmd.Flags().Lookup("non-interrupting") != nil {
		p.nonInterrupting = flags.Bool(cmd, "non-interrupting")
	}
	if cmd.Flags().Lookup("reprime") != nil {
		p.reprime = flags.Bool(cmd, "reprime")
	}
	if err := flags.Err(); err != nil {
		return p, err
	}
	target, targetErr := resolveFeedMCPClientTarget(cmd, flags)
	if targetErr != nil {
		return p, targetErr
	}
	p.mcpTarget = target
	if err := agentfeed.EnforceDirectedHourglass(p.toAgentID, p.awaitPeerAck); err != nil {
		return p, err
	}
	return p, nil
}

func validateLiteFeedID(resFeedID, feedID string) error {
	if want := strings.TrimSpace(feedID); want != "" && resFeedID != "" && want != resFeedID {
		return errfmt.Errorf("lite feed_id %q does not match --feed-id %q (rematerialize agent_chat_channel)", resFeedID, want)
	}
	return nil
}

func registerPeerAckAwaitHelper(logger logging.Logger, root string, res agentfeed.AppendEventResult, agentID, toAgentID, action, opName string) (string, error) {
	aw, aerr := agentfeed.RegisterPeerAckAwait(root, agentfeed.PeerAckAwaitInput{
		EventID:     res.EventID,
		FromAgentID: agentID,
		ToAgentID:   toAgentID,
		Action:      action,
		WakeMessage: agentfeed.PeerAckPasteStub(res.EventID),
	})
	if aerr != nil {
		return "", errfmt.Newf("feed %s: register peer-ack await", opName).Wrap(aerr)
	}
	logging.Fluent(logger).Info("peer-ack await registered").
		String("await_id", aw.ID).
		String("event_id", res.EventID).
		Log()
	return aw.ID, nil
}

type personaEventFlags struct {
	personaRef string
	agentID    string
	summary    string
	noAck      bool
}

func parsePersonaEventFlags(cmd *cobra.Command, flags *clipkg.FlagBag) (personaEventFlags, error) {
	p := personaEventFlags{
		personaRef: strings.TrimSpace(flags.String(cmd, "persona-ref")),
		agentID:    strings.TrimSpace(flags.String(cmd, "agent-id")),
		summary:    flags.String(cmd, "summary"),
		noAck:      flags.Bool(cmd, "no-ack"),
	}
	if err := flags.Err(); err != nil {
		return p, err
	}
	if err := validateSeatAndPersona(p.agentID, p.personaRef); err != nil {
		return p, err
	}
	return p, nil
}
