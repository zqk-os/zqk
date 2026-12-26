package feed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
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
	tailFlagLimit       = "limit"
	tailFlagSince       = "since"
	tailFlagEventType   = "event-type"
	tailFlagAgentID     = "agent-id"
	tailFlagToAgentID   = "to-agent-id"
	tailFlagFollow      = "follow"
	tailFlagIncludeAcks = "include-acks"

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

type feedFollowReadyKey struct{}

func withFeedFollowReady(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, feedFollowReadyKey{}, fn)
}

func feedFollowReadyFromContext(ctx context.Context) func() {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(feedFollowReadyKey{}).(func())
	return fn
}

// NewTailCmd creates zqk feed tail (bounded or live-following read-only view of agent_feed events).
func NewTailCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedTailCommandBuilder()
	cmd.RunE = runFeedTail
	return cmd
}

func runFeedTail(cmd *cobra.Command, args []string) error {
	return withFeedRoot(func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
		filter := agentfeed.TailFilter{
			Limit:      flags.Int(cmd, tailFlagLimit),
			Since:      flags.Duration(cmd, tailFlagSince),
			EventTypes: flags.StringArray(cmd, tailFlagEventType),
			AgentID:    flags.String(cmd, tailFlagAgentID),
			ToAgentID:  flags.String(cmd, tailFlagToAgentID),
		}
		follow := flags.Bool(cmd, tailFlagFollow)
		includeAcks := flags.Bool(cmd, tailFlagIncludeAcks)
		if err := flags.Err(); err != nil {
			return tailUsageError(err)
		}
		if err := authorizeFeedTailForProcessor(proc, filter.AgentID, filter.ToAgentID); err != nil {
			return err
		}

		if follow {
			return runFeedTailFollow(cmd, proc, root, agentfeed.FollowFilter{
				Limit:       filter.Limit,
				Since:       filter.Since,
				EventTypes:  filter.EventTypes,
				AgentID:     filter.AgentID,
				ToAgentID:   filter.ToAgentID,
				IncludeAcks: includeAcks,
			})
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

func feedSignalContext(cmd *cobra.Command, proc *cli.Processor) (context.Context, context.Context, context.CancelFunc) {
	var baseCtx context.Context
	if proc != nil {
		baseCtx = proc.OperationContext()
	}
	if baseCtx == nil && cmd != nil {
		baseCtx = cmd.Context()
	}
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	sigCtx, stop := signal.NotifyContext(baseCtx, os.Interrupt, syscall.SIGTERM)
	return baseCtx, sigCtx, stop
}

func runFeedTailFollow(cmd *cobra.Command, proc *cli.Processor, root string, filter agentfeed.FollowFilter) error {
	format := cli.GetFormat(cmd)
	if err := validateFollowFormat(format); err != nil {
		return tailUsageError(err)
	}
	norm, err := filter.Normalize()
	if err != nil {
		return tailUsageError(err)
	}

	baseCtx, sigCtx, stopSignals := feedSignalContext(cmd, proc)
	defer stopSignals()
	norm.OnReady = feedFollowReadyFromContext(baseCtx)

	writer := cli.CommandOutputWriter(cmd, baseCtx)
	err = agentfeed.FollowEvents(sigCtx, root, norm, func(ev agentfeed.TailEvent) error {
		return writeFollowEvent(writer, format, ev)
	})
	if err != nil {
		if errors.Is(err, agentfeed.ErrTailFilter) {
			return tailUsageError(err)
		}
		return errfmt.Newf(tailErrPrefix).Wrap(err)
	}
	return nil
}

func validateFollowFormat(format cli.OutputFormat) error {
	switch format {
	case "", cli.FormatTable, cli.FormatRaw, cli.FormatJSONL:
		return nil
	default:
		return errfmt.Errorf("%w: format %q is not supported with --follow (supported: table, raw, jsonl)", agentfeed.ErrTailFilter, format)
	}
}

func writeFollowEvent(writer io.Writer, format cli.OutputFormat, ev agentfeed.TailEvent) error {
	var data []byte
	if format == cli.FormatJSONL {
		b, err := json.Marshal(ev)
		if err != nil {
			return errfmt.Newf("marshal follow event").Wrap(err)
		}
		data = append(b, '\n')
	} else {
		route := ev.AgentID
		if ev.ToAgentID != "" {
			route = ev.AgentID + " -> " + ev.ToAgentID
		}
		data = []byte(fmt.Sprintf("%s [%s] %s (%s): %s\n", ev.Timestamp, ev.EventType, route, ev.EventID, ev.Message))
	}
	if _, err := writer.Write(data); err != nil {
		return errfmt.Newf("write follow event").Wrap(err)
	}
	if flusher, ok := writer.(interface{ Flush() error }); ok {
		if err := flusher.Flush(); err != nil {
			return errfmt.Newf("flush follow event").Wrap(err)
		}
	}
	return nil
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
