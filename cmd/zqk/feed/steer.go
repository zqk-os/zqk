package feed

import (
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

const feedHumanAgentID = "human"

// NewSteerCmd creates zqk feed steer.
func NewSteerCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedSteerCommandBuilder()
	cmd.RunE = runFeedSteer
	return cmd
}

func runFeedSteer(cmd *cobra.Command, _ []string) error {
	var preFlags clipkg.FlagBag
	httpTarget, err := resolveFeedHTTPClientTarget(cmd, &preFlags)
	if err != nil {
		return err
	}
	if httpTarget.explicit {
		return runRemoteFeedSteer(cmd, &preFlags, httpTarget)
	}
	return withFeedRoot(func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
		return runLocalFeedSteer(cmd, proc, root, flags)
	})(cmd, nil)
}

func runRemoteFeedSteer(cmd *cobra.Command, flags *clipkg.FlagBag, httpTarget feedHTTPClientTarget) error {
	p, err := parsePeerEventFlags(cmd, flags)
	if err != nil {
		return err
	}
	if strings.TrimSpace(p.message) == "" {
		return errfmt.Errorf("missing required parameter: message")
	}
	if strings.TrimSpace(p.agentID) == "" {
		return errfmt.Errorf("--agent-id is required for remote feed steer")
	}
	resp, err := doRemoteFeedJSON(cmd.Context(), httpTarget, http.MethodPost, "/v1/feed/steer", map[string]any{
		"message":        p.message,
		"agent_id":       strings.TrimSpace(p.agentID),
		"feed_id":        strings.TrimSpace(p.feedID),
		"to_agent_id":    strings.TrimSpace(p.toAgentID),
		"no_ack":         p.noAck,
		"await_peer_ack": p.awaitPeerAck,
	})
	if err != nil {
		return errfmt.Newf("feed steer").Wrap(err)
	}
	return cli.FormatOutput(cmd, resp)
}

func runLocalFeedSteer(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
	p, err := parsePeerEventFlags(cmd, flags)
	if err != nil {
		return err
	}
	delegationID := flags.String(cmd, "delegation-id")
	instructionClass := flags.String(cmd, "instruction-class")
	if err := flags.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(p.message) == "" {
		return errfmt.Errorf("missing required parameter: message")
	}

	agentID, err := resolveSteerAgentID(proc, p.agentID)
	if err != nil {
		return err
	}
	p.agentID = agentID

	// Reject reserved caller identities (kernel, operator) and enforce --feed-id before appending (#1965).
	if err := validateAndAuthorizeCallerSeat(proc, p.agentID); err != nil {
		return err
	}
	if err := agentfeed.ValidateExpectedFeedID(root, p.feedID); err != nil {
		return err
	}

	// POL-AGENT-PLANNER-DOER-001: directed peer steer is planner-lane only.
	if err := authcred.DenyPeerSteerIfDoer(proc.SecurityContext(), p.toAgentID); err != nil {
		return err
	}

	res, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot:      root,
		Message:          p.message,
		AgentID:          p.agentID,
		ToAgentID:        p.toAgentID,
		Sender:           agentfeed.FeedSenderHumanSteer,
		EventType:        agentfeed.FeedEventTypeSteering,
		SelfACK:          !p.noAck,
		NonInterrupting:  p.nonInterrupting,
		InFlightRePrime:  p.reprime,
		DelegationID:     delegationID,
		InstructionClass: instructionClass,
	})
	if err != nil {
		return errfmt.Newf("feed steer").Wrap(err)
	}
	if err := validateLiteFeedID(res.FeedID, p.feedID); err != nil {
		return err
	}

	logger := logging.GetLoggerFromProfile(proc.Context().Profile)
	logging.Fluent(logger).Info("feed steer appended").
		Path(res.EventPath).
		String("feed_id", res.FeedID).
		String("event_id", res.EventID).
		String("delivery_mode", res.DeliveryMode).
		Log()

	var awaitID string
	if p.awaitPeerAck {
		awaitID, err = registerPeerAckAwaitHelper(logger, root, res, p.agentID, p.toAgentID, agentfeed.AwaitActionWake, "steer")
		if err != nil {
			return err
		}
	}

	wakePtr, mcpSubscribers := dispatchPeerWake(
		cmd.Context(),
		logger,
		root,
		p.message,
		res,
		p.agentID,
		p.toAgentID,
		p.noWake,
		"steer",
	)
	return formatPeerWakeOutput(cmd, res, wakePtr, awaitID, mcpSubscribers)
}

func resolveSteerAgentID(proc *cli.Processor, rawAgentID string) (string, error) {
	agentID := strings.TrimSpace(rawAgentID)
	var sec *pkgctx.SecurityContext
	if proc != nil {
		sec = proc.SecurityContext()
	}
	if agentID == "" {
		if isHumanOperatorContext(sec) {
			return feedHumanAgentID, nil
		}
		return "", errfmt.Errorf("--agent-id is required when feed steer is invoked by an agent or non-interactive seat")
	}
	if strings.EqualFold(agentID, feedHumanAgentID) && isAgentSeatCaller(sec) {
		acct := ""
		if sec != nil {
			acct = sec.AccountID
		}
		return "", errfmt.Newf("agent seat %q cannot spoof agent_id %q", acct, feedHumanAgentID).Wrap(agentfeed.ErrFeedSeatUnauthorized)
	}
	return agentID, nil
}

func isAgentSeatCaller(sec *pkgctx.SecurityContext) bool {
	if sec == nil {
		return true
	}
	if strings.TrimSpace(os.Getenv("ZQK_AGENT_SEAT")) != "" {
		return true
	}
	acct := strings.ToUpper(strings.TrimSpace(sec.AccountID))
	if strings.HasPrefix(acct, "ACC-AGENT-") || acct == authcred.DefaultSwarmWorkerAccount {
		return true
	}
	return slices.ContainsFunc(sec.Roles, func(r string) bool {
		rl := strings.ToLower(strings.TrimSpace(r))
		return strings.HasPrefix(rl, "agent") || strings.Contains(rl, "worker") || strings.Contains(rl, "orchestrator") || rl == "tpm"
	})
}

func isHumanOperatorContext(sec *pkgctx.SecurityContext) bool {
	if sec == nil || isAgentSeatCaller(sec) {
		return false
	}
	if pkgctx.IsSystemAccount(sec.AccountID) || sec.AccountID == pkgctx.TestHarnessAccountID {
		return false
	}
	acct := strings.ToUpper(strings.TrimSpace(sec.AccountID))
	if acct == pkgctx.FounderAccountID || acct == "ACC-DEFAULT-OPERATOR" {
		return true
	}
	return slices.ContainsFunc(sec.Roles, func(r string) bool {
		rl := strings.ToLower(strings.TrimSpace(r))
		return rl == "operator" || rl == "founder" || rl == "human" || rl == "admin"
	})
}
