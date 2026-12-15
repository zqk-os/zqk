package feed

import (
	"errors"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

const (
	tailFlagLimit     = "limit"
	tailFlagSince     = "since"
	tailFlagEventType = "event-type"
	tailFlagAgentID   = "agent-id"
	tailFlagToAgentID = "to-agent-id"

	tailErrPrefix = "feed tail"

	tailFieldFeedPath   = "feed_path"
	tailFieldFeedExists = "feed_exists"
	tailFieldSince      = "since"
	tailFieldCutoff     = "cutoff"
	tailFieldLimit      = "limit"
	tailFieldScanned    = "scanned"
	tailFieldMatched    = "matched"
	tailFieldReturned   = "returned"
	tailFieldTruncated  = "truncated"
	tailFieldCorrupt    = "corrupt_lines"
	tailFieldOversize   = "oversize_lines"
	tailFieldUntimed    = "untimed_skipped"
	tailFieldEventTypes = "event_types"
	tailFieldAgentID    = "agent_id"
	tailFieldToAgentID  = "to_agent_id"
	tailFieldEvents     = "events"
)

// NewTailCmd creates zqk feed tail (bounded, read-only view of agent_feed events).
func NewTailCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedTailCommandBuilder()
	cmd.RunE = runFeedTail
	return cmd
}

func runFeedTail(cmd *cobra.Command, args []string) error {
	return withFeedRoot(func(cmd *cobra.Command, _ *cli.Processor, root string, flags *clipkg.FlagBag) error {
		filter := agentfeed.TailFilter{
			Limit:      flags.Int(cmd, tailFlagLimit),
			Since:      flags.Duration(cmd, tailFlagSince),
			EventTypes: flags.StringArray(cmd, tailFlagEventType),
			AgentID:    flags.String(cmd, tailFlagAgentID),
			ToAgentID:  flags.String(cmd, tailFlagToAgentID),
		}
		if err := flags.Err(); err != nil {
			return tailUsageError(err)
		}
		norm, err := filter.Normalize()
		if err != nil {
			return tailUsageError(err)
		}

		res, err := agentfeed.TailEvents(root, norm)
		if err != nil {
			if errors.Is(err, agentfeed.ErrTailFilter) {
				return tailUsageError(err)
			}
			return errfmt.Newf(tailErrPrefix).Wrap(err)
		}
		return cli.FormatOutput(cmd, tailOutput(norm, res))
	})(cmd, args)
}

// tailUsageError fails closed with the canonical help invocation for operators.
func tailUsageError(err error) error {
	return errfmt.Errorf("%s: %w (usage: %s)", tailErrPrefix, err, paths.CLIUsage("feed", "tail", "--help"))
}

// tailOutput builds the single wire shape shared by table, json, and yaml renderers.
func tailOutput(f agentfeed.TailFilter, res agentfeed.TailResult) map[string]any {
	events := make([]map[string]any, 0, len(res.Events))
	for _, e := range res.Events {
		events = append(events, map[string]any{
			agentfeed.JSONFieldEventID:   e.EventID,
			agentfeed.JSONFieldTimestamp: e.Timestamp,
			objects.FieldKeyEventType:    e.EventType,
			agentfeed.JSONFieldAgentID:   e.AgentID,
			agentfeed.JSONFieldToAgentID: e.ToAgentID,
			agentfeed.JSONFieldInReplyTo: e.InReplyTo,
			objects.FieldKeyPersonaRef:   e.PersonaRef,
			agentfeed.JSONFieldMessage:   e.Message,
		})
	}
	eventTypes := f.EventTypes
	if eventTypes == nil {
		eventTypes = []string{}
	}
	return map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusSuccess,
		tailFieldFeedPath:      res.FeedPath,
		tailFieldFeedExists:    res.FeedExists,
		tailFieldSince:         f.Since.String(),
		tailFieldCutoff:        res.Cutoff.UTC().Format(time.RFC3339),
		tailFieldLimit:         res.Limit,
		tailFieldEventTypes:    eventTypes,
		tailFieldAgentID:       f.AgentID,
		tailFieldToAgentID:     f.ToAgentID,
		tailFieldScanned:       res.Scanned,
		tailFieldMatched:       res.Matched,
		tailFieldReturned:      len(res.Events),
		tailFieldTruncated:     res.Truncated(),
		tailFieldCorrupt:       res.CorruptLines,
		tailFieldOversize:      res.OversizeLine,
		tailFieldUntimed:       res.Untimed,
		tailFieldEvents:        events,
	}
}
