package feed

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// NewBridgeIngestCmd creates zqk feed bridge-ingest.
func NewBridgeIngestCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeIngestCommandBuilder()
	cmd.RunE = runFeedBridgeIngest
	return cmd
}

func runFeedBridgeIngest(cmd *cobra.Command, args []string) error {
	return withFeedRoot(func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
		channel := flags.String(cmd, "channel")
		payloadFile := flags.String(cmd, "payload-file")
		payloadInline := flags.String(cmd, "payload")
		agentID := flags.String(cmd, "agent-id")
		toAgentID := flags.String(cmd, "to-agent-id")
		feedID := flags.String(cmd, "feed-id")
		noAck := flags.Bool(cmd, "no-ack")
		noWake := flags.Bool(cmd, "no-wake")
		signature := strings.TrimSpace(flags.String(cmd, "signature"))
		timestamp := strings.TrimSpace(flags.String(cmd, "timestamp"))
		allowUnverified := flags.Bool(cmd, "allow-unverified")
		if err := flags.Err(); err != nil {
			return err
		}

		raw, err := readBridgePayload(payloadFile, payloadInline)
		if err != nil {
			return err
		}
		msg, err := bridge.Parse(channel, raw)
		if err != nil {
			return errfmt.Newf("feed bridge-ingest parse").Wrap(err)
		}

		verified, binding, err := verifyBridgeIngestAuth(channel, raw, msg.FromUser, signature, timestamp, allowUnverified, os.Getenv)
		if err != nil {
			return err
		}

		if id := strings.TrimSpace(agentID); id != "" {
			if err := validateAndAuthorizeCallerSeat(proc, id); err != nil {
				return err
			}
			msg.AgentID = id
		} else if verified && binding.AgentID != "" {
			msg.AgentID = binding.AgentID
		}
		if err := agentfeed.ValidateExpectedFeedID(root, feedID); err != nil {
			return err
		}
		if id := strings.TrimSpace(toAgentID); id != "" {
			msg.ToAgentID = id
		}

		in, err := bridge.ToSteerInput(root, msg)
		if err != nil {
			return errfmt.Newf("feed bridge-ingest map").Wrap(err)
		}
		in.SelfACK = !noAck
		applyBridgeTrustMetadata(&in, verified, binding, &noWake)

		res, err := agentfeed.AppendEvent(in)
		if err != nil {
			return errfmt.Newf("feed bridge-ingest").Wrap(err)
		}
		if want := strings.TrimSpace(feedID); want != "" && res.FeedID != "" && want != res.FeedID {
			return errfmt.Errorf("lite feed_id %q does not match --feed-id %q (rematerialize agent_chat_channel)", res.FeedID, want)
		}

		logger := logging.GetLoggerFromProfile(proc.Context().Profile)
		logging.Fluent(logger).Info("feed bridge-ingest appended").
			Path(res.EventPath).
			String("channel", string(msg.Channel)).
			String("feed_id", res.FeedID).
			String("event_id", res.EventID).
			String("delivery_mode", res.DeliveryMode).
			Log()

		var wakePtr *agentfeed.PeerWakeResult
		if !zqkenv.IsCommunityEdition && !noWake && agentfeed.ShouldWakePeer(res.DeliveryMode) {
			wakePtr = wakeBridgePeerAndAlert(proc, root, in, res, logger)
		}

		out := feedResult(cmd, res, wakePtr)
		out["channel"] = string(msg.Channel)
		out["bridge_verified"] = verified
		if msg.ExternalID != "" {
			out["external_id"] = msg.ExternalID
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}

func applyBridgeTrustMetadata(in *agentfeed.AppendEventInput, verified bool, binding bridge.IdentityBinding, noWake *bool) {
	if verified {
		if binding.AccountID != "" {
			in.Sender = binding.AccountID
		}
		if binding.PersonaRef != "" {
			in.PersonaRef = binding.PersonaRef
		}
		in.Metadata = map[string]any{
			"bridge_verified":   true,
			"bridge_trust":      "verified",
			"bridge_account_id": binding.AccountID,
		}
		return
	}
	in.EventType = "bridge_unverified"
	in.Sender += "_unverified"
	in.Metadata = map[string]any{
		"bridge_verified":      false,
		"bridge_trust":         "unverified",
		"untrusted_cli_ingest": true,
	}
	*noWake = true
}

func wakeBridgePeerAndAlert(
	proc *cli.Processor,
	root string,
	in agentfeed.AppendEventInput,
	res agentfeed.AppendEventResult,
	logger logging.Logger,
) *agentfeed.PeerWakeResult {
	wake := agentfeed.WakePeerOpts(proc.OperationContext(), agentfeed.WakePeerOptions{
		ProjectRoot:  root,
		Message:      in.Message,
		InReplyTo:    res.EventID,
		FromAgentID:  in.AgentID,
		DeliveryMode: res.DeliveryMode,
		ToAgentID:    in.ToAgentID,
	})
	if unrepaired, reason, detail := agentfeed.IsUnrepairedWake(wake); unrepaired {
		alertMsg := agentfeed.AlertUnrepairedWakeForProject(root, res.EventID, detail, reason)
		logging.Fluent(logger).Warn("feed bridge-ingest peer wake unrepaired (event still appended; human alerted)").
			String("reason", string(reason)).
			String("detail", detail).
			String("alert", alertMsg).
			Path(wake.Script).
			Log()
	}
	return &wake
}

func verifyBridgeIngestAuth(
	channel string,
	raw []byte,
	fromUser string,
	signature string,
	timestamp string,
	allowUnverified bool,
	getenv func(string) string,
) (bool, bridge.IdentityBinding, error) {
	gate, _, err := buildBridgeSecurityWithStore(context.Background(), openDefaultBridgeSecretStore(), getenv)
	if err != nil {
		return false, bridge.IdentityBinding{}, errfmt.Newf("feed bridge-ingest auth").Wrap(err)
	}
	ch := bridge.Channel(strings.ToLower(strings.TrimSpace(channel)))
	if gate != nil {
		headers := make(http.Header)
		if signature != "" {
			switch ch {
			case bridge.ChannelSlack:
				headers.Set(bridge.HeaderSlackSignature, signature)
			case bridge.ChannelDiscord:
				headers.Set(bridge.HeaderDiscordSignature, signature)
			case bridge.ChannelSMS:
				headers.Set(bridge.HeaderTwilioSignature, signature)
			default:
				headers.Set(bridge.HeaderZQKSignature, signature)
			}
		}
		if timestamp != "" {
			switch ch {
			case bridge.ChannelSlack:
				headers.Set(bridge.HeaderSlackTimestamp, timestamp)
			case bridge.ChannelDiscord:
				headers.Set(bridge.HeaderDiscordTimestamp, timestamp)
			default:
				headers.Set(bridge.HeaderZQKTimestamp, timestamp)
			}
		}
		binding, authErr := gate.Authorize(bridge.WebhookVerifyInput{
			Channel:  ch,
			Headers:  headers,
			Body:     raw,
			SenderID: fromUser,
		})
		if authErr != nil {
			return false, bridge.IdentityBinding{}, errfmt.Newf("feed bridge-ingest auth").Wrap(authErr)
		}
		return true, binding, nil
	}
	if signature != "" || timestamp != "" {
		return false, bridge.IdentityBinding{}, errfmt.Errorf("feed bridge-ingest auth: --signature/--timestamp provided but no bridge signing secret configured for channel %q", ch)
	}
	if !allowUnverified {
		return false, bridge.IdentityBinding{}, errfmt.Errorf("feed bridge-ingest auth: bridge HMAC security not configured for channel %q (configure ZQK_BRIDGE_*_SECRET and --signature, or pass --allow-unverified)", ch)
	}
	return false, bridge.IdentityBinding{}, nil
}

const maxBridgePayloadBytes = 4 * 1024 * 1024

func readBridgePayload(payloadFile, payloadInline string) ([]byte, error) {
	file := strings.TrimSpace(payloadFile)
	inline := strings.TrimSpace(payloadInline)
	switch {
	case file != "" && inline != "":
		return nil, errfmt.Errorf("provide only one of --payload-file or --payload")
	case file != "":
		if strings.ContainsRune(file, '\x00') {
			return nil, errfmt.Errorf("invalid --payload-file: contains NUL byte")
		}
		f, err := fileutil.Open(file)
		if err != nil {
			return nil, errfmt.Newf("read --payload-file").Wrap(err)
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxBridgePayloadBytes+1))
		if err != nil {
			return nil, errfmt.Newf("read --payload-file").Wrap(err)
		}
		if len(b) > maxBridgePayloadBytes {
			return nil, errfmt.Errorf("--payload-file exceeds maximum size of %d bytes", maxBridgePayloadBytes)
		}
		return b, nil
	case inline != "":
		if len(inline) > maxBridgePayloadBytes {
			return nil, errfmt.Errorf("--payload exceeds maximum size of %d bytes", maxBridgePayloadBytes)
		}
		return []byte(inline), nil
	default:
		return nil, errfmt.Errorf("missing required parameter: --payload-file or --payload")
	}
}
