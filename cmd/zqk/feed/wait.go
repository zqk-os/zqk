package feed

import (
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// NewWaitCmd creates the zqk feed wait command group (register / list / clear).
func NewWaitCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedWaitCommandBuilder()
	cmd.AddCommand(NewWaitRegisterCmd())
	cmd.AddCommand(NewWaitListCmd())
	cmd.AddCommand(NewWaitClearCmd())
	return cmd
}

// NewWaitRegisterCmd creates zqk feed wait register.
func NewWaitRegisterCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedWaitRegisterCommandBuilder()
	cmd.RunE = runFeedWaitRegister
	return cmd
}

// NewWaitListCmd creates zqk feed wait list.
func NewWaitListCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedWaitListCommandBuilder()
	cmd.RunE = runFeedWaitList
	return cmd
}

// NewWaitClearCmd creates zqk feed wait clear.
func NewWaitClearCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedWaitClearCommandBuilder()
	cmd.RunE = runFeedWaitClear
	return cmd
}

func runFeedWaitRegister(cmd *cobra.Command, args []string) error {
	return withFeedRoot(func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
		agentID := strings.TrimSpace(flags.String(cmd, "agent-id"))
		objectID := strings.TrimSpace(flags.String(cmd, "object"))
		condKind := strings.TrimSpace(flags.String(cmd, "kind"))
		condRef := strings.TrimSpace(flags.String(cmd, "condition-ref"))
		expiresRaw := strings.TrimSpace(flags.String(cmd, "expires-at"))
		clearedBy := strings.TrimSpace(flags.String(cmd, "cleared-by"))
		reason := strings.TrimSpace(flags.String(cmd, "reason"))
		subscribers := flags.StringSlice(cmd, "subscriber")
		if err := flags.Err(); err != nil {
			return err
		}

		if agentID != "" {
			if err := validateAndAuthorizeCallerSeat(proc, agentID); err != nil {
				return err
			}
		}
		if expiresRaw == "" {
			return errfmt.Errorf("--expires-at is required (RFC3339 timestamp)")
		}
		expiresAt, err := time.Parse(time.RFC3339Nano, expiresRaw)
		if err != nil {
			return errfmt.Errorf("invalid --expires-at %q (expected RFC3339): %w", expiresRaw, err)
		}

		rec, err := agentfeed.RegisterWait(root, agentfeed.WaitInput{
			SeatID:        agentID,
			ObjectID:      objectID,
			ConditionKind: condKind,
			ConditionRef:  condRef,
			ClearedBy:     clearedBy,
			ExpiresAt:     expiresAt,
			Subscribers:   subscribers,
			WakeMessage:   reason,
		})
		if err != nil {
			return errfmt.Newf("feed wait register").Wrap(err)
		}

		logger := logging.GetLoggerFromProfile(proc.Context().Profile)
		logging.Fluent(logger).Info("feed wait registered").
			String("wait_id", rec.ID).
			AgentID(rec.SeatID).
			String("object_id", rec.ObjectID).
			String("condition_kind", rec.ConditionKind).
			String("cleared_by", rec.ClearedBy).
			Log()

		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: "success",
			objects.FieldKeyID:     rec.ID,
			"wait":                 rec,
		})
	})(cmd, args)
}

func runFeedWaitList(cmd *cobra.Command, args []string) error {
	return withFeedRoot(func(cmd *cobra.Command, _ *cli.Processor, root string, flags *clipkg.FlagBag) error {
		agentID := strings.TrimSpace(flags.String(cmd, "agent-id"))
		liveOnly := flags.Bool(cmd, "live")
		if err := flags.Err(); err != nil {
			return err
		}

		waits, err := agentfeed.ListWaits(root)
		if err != nil {
			return errfmt.Newf("feed wait list").Wrap(err)
		}

		now := time.Now().UTC()
		filtered := make([]agentfeed.WaitRecord, 0, len(waits))
		liveCount := 0
		for _, w := range waits {
			if agentID != "" && !strings.EqualFold(strings.TrimSpace(w.SeatID), agentID) {
				continue
			}
			isLive := w.IsLive(now)
			if liveOnly && !isLive {
				continue
			}
			if isLive {
				liveCount++
			}
			filtered = append(filtered, w)
		}

		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: "success",
			"count":                len(filtered),
			"live_count":           liveCount,
			"waits":                filtered,
		})
	})(cmd, args)
}

func runFeedWaitClear(cmd *cobra.Command, args []string) error {
	return withFeedRoot(func(cmd *cobra.Command, proc *cli.Processor, root string, flags *clipkg.FlagBag) error {
		flagID := strings.TrimSpace(flags.String(cmd, "id"))
		actor := strings.TrimSpace(flags.String(cmd, "actor"))
		reason := strings.TrimSpace(flags.String(cmd, "reason"))
		if err := flags.Err(); err != nil {
			return err
		}

		var argID string
		if len(args) > 0 {
			argID = strings.TrimSpace(args[0])
		}
		if argID != "" && flagID != "" && argID != flagID {
			return errfmt.Errorf("conflicting wait id: positional %q != --id %q", argID, flagID)
		}
		waitID := argID
		if waitID == "" {
			waitID = flagID
		}
		if waitID == "" {
			return errfmt.Errorf("wait id is required (pass <id> or --id)")
		}
		if actor == "" {
			if sec := proc.SecurityContext(); sec != nil {
				actor = strings.TrimSpace(sec.AccountID)
			}
		}

		res, err := agentfeed.ClearWait(root, agentfeed.ClearWaitInput{
			WaitID: waitID,
			Actor:  actor,
			Reason: reason,
		})
		if err != nil {
			return errfmt.Newf("feed wait clear").Wrap(err)
		}

		logger := logging.GetLoggerFromProfile(proc.Context().Profile)
		logging.Fluent(logger).Info("feed wait cleared").
			String("wait_id", res.Wait.ID).
			String("status", res.Wait.Status).
			Bool("already_closed", res.AlreadyClosed).
			Bool("expired", res.Expired).
			Int("emitted_events", len(res.EmittedEventIDs)).
			Log()

		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: "success",
			"wait":                 res.Wait,
			"already_closed":       res.AlreadyClosed,
			"expired":              res.Expired,
			"emitted_event_ids":    res.EmittedEventIDs,
		})
	})(cmd, args)
}
