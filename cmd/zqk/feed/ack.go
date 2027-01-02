package feed

import (
	"net/http"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// NewAckCmd creates zqk feed ack (peer cognitive acknowledgment).
func NewAckCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedAckCommandBuilder()
	cmd.RunE = runFeedAck
	return cmd
}

func runFeedAck(cmd *cobra.Command, args []string) error {
	return dispatchRemoteOrLocalFeed(
		cmd,
		runRemoteFeedAck,
		func() error {
			return withFeedRoot(func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
				return runLocalFeedAck(cmd, proc, root, flags)
			})(cmd, args)
		},
	)
}

type feedAckFlags struct {
	inReplyTo  string
	agentID    string
	personaRef string
	summary    string
}

func parseFeedAckFlags(cmd *cobra.Command, flags *clipkg.FlagBag) (feedAckFlags, error) {
	inReplyTo := strings.TrimSpace(flags.String(cmd, "in-reply-to"))
	agentID := strings.TrimSpace(flags.String(cmd, "agent-id"))
	personaRef := strings.TrimSpace(flags.String(cmd, "persona-ref"))
	summary := flags.String(cmd, "summary")
	if err := flags.Err(); err != nil {
		return feedAckFlags{}, err
	}
	if inReplyTo == "" {
		return feedAckFlags{}, errfmt.Errorf("--in-reply-to is required")
	}
	if agentID == "" {
		return feedAckFlags{}, errfmt.Errorf("--agent-id is required")
	}
	if personaRef == "" {
		return feedAckFlags{}, errfmt.Errorf("--persona-ref is required")
	}
	return feedAckFlags{
		inReplyTo:  inReplyTo,
		agentID:    agentID,
		personaRef: personaRef,
		summary:    summary,
	}, nil
}

func runRemoteFeedAck(cmd *cobra.Command, flags *clipkg.FlagBag, httpTarget feedHTTPClientTarget) error {
	p, err := parseFeedAckFlags(cmd, flags)
	if err != nil {
		return err
	}
	if err := agentfeed.ValidateFeedEventID(p.inReplyTo); err != nil {
		return err
	}
	resp, err := doRemoteFeedJSON(cmd.Context(), httpTarget, http.MethodPost, "/v1/feed/ack", map[string]any{
		"in_reply_to": p.inReplyTo,
		"agent_id":    p.agentID,
		"persona_ref": p.personaRef,
		"summary":     p.summary,
	})
	if err != nil {
		return errfmt.Newf("feed ack").Wrap(err)
	}
	return cli.FormatOutput(cmd, resp)
}

func runLocalFeedAck(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
	p, err := parseFeedAckFlags(cmd, flags)
	if err != nil {
		return err
	}
	inReplyTo, agentID, personaRef, summary := p.inReplyTo, p.agentID, p.personaRef, p.summary
	if err := validateAndAuthorizeCallerSeat(proc, agentID); err != nil {
		return err
	}
	if err := agentfeed.ValidateFeedEventID(inReplyTo); err != nil {
		return err
	}

	if _, err := resolveAndValidatePersona(proc, personaRef, "ack"); err != nil {
		return err
	}

	if err := agentfeed.AuthorizePeerAck(root, agentID, inReplyTo); err != nil {
		return err
	}

	res, err := agentfeed.AppendPeerAck(root, agentID, personaRef, inReplyTo, summary)
	if err != nil {
		return errfmt.Newf("feed ack").Wrap(err)
	}
	completed := res.AwaitsCompleted

	logger := logging.GetLoggerFromProfile(proc.Context().Profile)
	logging.Fluent(logger).Info("feed peer_ack appended").
		Path(res.EventPath).
		String("event_id", res.EventID).
		String("in_reply_to", inReplyTo).
		AgentID(agentID).
		PersonaRef(personaRef).
		Int("awaits_completed", len(completed)).
		Log()

	out := newPersonaFeedResult(cmd, res, personaRef, agentID)
	out["in_reply_to"] = inReplyTo
	out[objects.FieldKeyEventType] = agentfeed.FeedEventTypePeerAck
	if len(completed) > 0 {
		ids := make([]string, 0, len(completed))
		for _, a := range completed {
			ids = append(ids, a.ID)
		}
		out["awaits_completed"] = ids
	}
	return cli.FormatOutput(cmd, out)
}
