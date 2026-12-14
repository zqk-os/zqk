package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestParseCommand_TableDriven(t *testing.T) {
	t.Parallel()

	oversized := "/approve " + strings.Repeat("x", MaxCommandLength)

	tests := []struct {
		name           string
		body           string
		wantIsCmd      bool
		wantErr        error
		wantCmd        CommandName
		wantTargetID   string
		wantNote       string
		wantReason     string
		wantPrivileged bool
	}{
		{
			name:      "plain text passthrough",
			body:      "please check the failing unit tests",
			wantIsCmd: false,
		},
		{
			name:      "empty string passthrough",
			body:      "   ",
			wantIsCmd: false,
		},
		{
			name:      "slash mid-message passthrough",
			body:      "run /status later",
			wantIsCmd: false,
		},
		{
			name:           "status happy path",
			body:           "  /status  ",
			wantIsCmd:      true,
			wantCmd:        CommandStatus,
			wantPrivileged: false,
		},
		{
			name:           "status uppercase normalized",
			body:           "/STATUS",
			wantIsCmd:      true,
			wantCmd:        CommandStatus,
			wantPrivileged: false,
		},
		{
			name:           "whats-next happy path",
			body:           "/whats-next",
			wantIsCmd:      true,
			wantCmd:        CommandWhatsNext,
			wantPrivileged: false,
		},
		{
			name:           "help happy path",
			body:           "/help",
			wantIsCmd:      true,
			wantCmd:        CommandHelp,
			wantPrivileged: false,
		},
		{
			name:           "approve without note",
			body:           "/approve BLI-123",
			wantIsCmd:      true,
			wantCmd:        CommandApprove,
			wantTargetID:   "BLI-123",
			wantPrivileged: true,
		},
		{
			name:           "approve with note",
			body:           "/approve BLI-123 looks solid, ship it",
			wantIsCmd:      true,
			wantCmd:        CommandApprove,
			wantTargetID:   "BLI-123",
			wantNote:       "looks solid, ship it",
			wantPrivileged: true,
		},
		{
			name:           "reject with target and reason",
			body:           "/reject BLI-456 missing negative boundary tests",
			wantIsCmd:      true,
			wantCmd:        CommandReject,
			wantTargetID:   "BLI-456",
			wantReason:     "missing negative boundary tests",
			wantPrivileged: true,
		},
		{
			name:           "pause without reason",
			body:           "/pause",
			wantIsCmd:      true,
			wantCmd:        CommandPause,
			wantPrivileged: true,
		},
		{
			name:           "pause with reason",
			body:           "/pause waiting on staging deploy",
			wantIsCmd:      true,
			wantCmd:        CommandPause,
			wantReason:     "waiting on staging deploy",
			wantPrivileged: true,
		},
		{
			name:           "resume without note",
			body:           "/resume",
			wantIsCmd:      true,
			wantCmd:        CommandResume,
			wantPrivileged: true,
		},
		{
			name:           "resume with note",
			body:           "/resume staging healthy",
			wantIsCmd:      true,
			wantCmd:        CommandResume,
			wantNote:       "staging healthy",
			wantPrivileged: true,
		},
		{
			name:      "bare slash malformed",
			body:      "/",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "unknown command",
			body:      "/reboot now",
			wantIsCmd: true,
			wantErr:   ErrCommandUnknown,
		},
		{
			name:      "status rejects unexpected args",
			body:      "/status extra",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "whats-next rejects unexpected args",
			body:      "/whats-next now",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "help rejects unexpected args",
			body:      "/help approve",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "approve missing target_id",
			body:      "/approve   ",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "approve slash-prefixed target_id",
			body:      "/approve /bad-id",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "reject missing target_id",
			body:      "/reject",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "reject slash-prefixed target_id",
			body:      "/reject /bad-id reason",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "reject missing reason",
			body:      "/reject BLI-456",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "oversized command rejected",
			body:      oversized,
			wantIsCmd: true,
			wantErr:   ErrCommandTooLong,
		},
		{
			name:      "NUL byte rejected",
			body:      "/status\x00",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "newline injection rejected",
			body:      "/approve BLI-1\n/reject BLI-2 spoofed",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "ESC control char rejected",
			body:      "/pause \x1b[31mred",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
		{
			name:      "DEL control char rejected",
			body:      "/resume ok\x7f",
			wantIsCmd: true,
			wantErr:   ErrCommandMalformed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd, isCmd, err := ParseCommand(tc.body)
			if isCmd != tc.wantIsCmd {
				t.Fatalf("isCmd = %v, want %v (err=%v)", isCmd, tc.wantIsCmd, err)
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want errors.Is(%v)", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.wantIsCmd {
				return
			}
			if cmd.Name != tc.wantCmd {
				t.Errorf("Name = %q, want %q", cmd.Name, tc.wantCmd)
			}
			if cmd.TargetID != tc.wantTargetID {
				t.Errorf("TargetID = %q, want %q", cmd.TargetID, tc.wantTargetID)
			}
			if cmd.Note != tc.wantNote {
				t.Errorf("Note = %q, want %q", cmd.Note, tc.wantNote)
			}
			if cmd.Reason != tc.wantReason {
				t.Errorf("Reason = %q, want %q", cmd.Reason, tc.wantReason)
			}
			if cmd.Privileged != tc.wantPrivileged {
				t.Errorf("Privileged = %v, want %v", cmd.Privileged, tc.wantPrivileged)
			}
		})
	}
}

func TestApprovalGate_AuthorizationAndReplayBounds(t *testing.T) {
	t.Parallel()

	gate := NewApprovalGate(CommandAuthPolicy{
		ApproverAllowlist: map[Channel][]string{
			ChannelSlack: {"U_ADMIN", "*"},
			ChannelSMS:   {"+1 (555) 123-4567"},
			"":           {"ignored"},
		},
		GlobalApprovers: []string{"GLOBAL_ADMIN", "*", "  ", "+15559998888"},
		OperatorAllowlist: map[Channel][]string{
			ChannelSlack: {"U_OPERATOR"},
		},
		GlobalOperators: []string{"GLOBAL_OP"},
	}, 3)

	approveCmd := ParsedCommand{Name: CommandApprove, TargetID: "BLI-1", Privileged: true}
	statusCmd := ParsedCommand{Name: CommandStatus, Privileged: false}

	// Unverified request fails closed even for allowlisted admin.
	if err := gate.Authorize(CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "U_ADMIN",
		Verified: false,
	}, approveCmd); !errors.Is(err, ErrCommandUnverified) {
		t.Fatalf("expected ErrCommandUnverified, got %v", err)
	}

	// Wildcard sender must never be allowed.
	if err := gate.Authorize(CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "*",
		Verified: true,
	}, approveCmd); !errors.Is(err, ErrCommandUnauthorized) {
		t.Fatalf("expected wildcard rejection ErrCommandUnauthorized, got %v", err)
	}

	// Allowlisted Slack approver succeeds.
	if err := gate.Authorize(CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "U_ADMIN",
		Verified: true,
	}, approveCmd); err != nil {
		t.Fatalf("expected Slack approver authorized, got %v", err)
	}

	// SMS phone normalization matches per-channel and global approvers.
	if err := gate.Authorize(CommandRequest{
		Channel:  ChannelSMS,
		SenderID: "+15551234567",
		Verified: true,
	}, approveCmd); err != nil {
		t.Fatalf("expected normalized SMS approver authorized, got %v", err)
	}
	if err := gate.Authorize(CommandRequest{
		Channel:  ChannelSMS,
		SenderID: "+1 (555) 999-8888",
		Verified: true,
	}, approveCmd); err != nil {
		t.Fatalf("expected global SMS approver authorized, got %v", err)
	}

	// Operator allowlist permits operators and approvers, denies unlisted senders.
	if err := gate.Authorize(CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "U_OPERATOR",
		Verified: true,
	}, statusCmd); err != nil {
		t.Fatalf("expected Slack operator authorized for /status, got %v", err)
	}
	if err := gate.Authorize(CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "U_ADMIN",
		Verified: true,
	}, statusCmd); err != nil {
		t.Fatalf("expected approver authorized for /status, got %v", err)
	}
	if err := gate.Authorize(CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "U_RANDOM",
		Verified: true,
	}, statusCmd); !errors.Is(err, ErrCommandUnauthorized) {
		t.Fatalf("expected ErrCommandUnauthorized for unlisted operator, got %v", err)
	}

	// Bounded replay guard eviction (cap = 3).
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("APR-%d", i)
		err := gate.RecordDecision(
			ParsedCommand{Name: CommandApprove, TargetID: id, Privileged: true},
			CommandRequest{Channel: ChannelSlack, SenderID: "U_ADMIN", Verified: true},
		)
		if err != nil {
			t.Fatalf("RecordDecision(%s) unexpected err: %v", id, err)
		}
	}
	if got := gate.TrackedCount(); got != 3 {
		t.Fatalf("TrackedCount() = %d, want 3", got)
	}
	if gate.CheckReplay("APR-1") {
		t.Fatalf("expected APR-1 to be evicted when capacity 3 exceeded")
	}
	if !gate.CheckReplay("APR-4") {
		t.Fatalf("expected APR-4 to be tracked")
	}

	// Duplicate decision returns ErrCommandReplay.
	if err := gate.RecordDecision(
		ParsedCommand{Name: CommandReject, TargetID: "APR-4", Privileged: true},
		CommandRequest{Channel: ChannelSlack, SenderID: "U_ADMIN", Verified: true},
	); !errors.Is(err, ErrCommandReplay) {
		t.Fatalf("expected ErrCommandReplay, got %v", err)
	}

	// ReleaseDecision removes entry cleanly.
	gate.ReleaseDecision("APR-4")
	if gate.CheckReplay("APR-4") {
		t.Fatalf("expected APR-4 to be released")
	}
	if got := gate.TrackedCount(); got != 2 {
		t.Fatalf("TrackedCount() after release = %d, want 2", got)
	}

	// Nil gate safety.
	var nilGate *ApprovalGate
	if err := nilGate.Authorize(CommandRequest{Verified: true}, statusCmd); !errors.Is(err, ErrCommandUnauthorized) {
		t.Fatalf("nil gate Authorize should fail closed, got %v", err)
	}
	if nilGate.CheckReplay("APR-2") {
		t.Fatalf("nil gate CheckReplay should return false")
	}
	if err := nilGate.RecordDecision(approveCmd, CommandRequest{}); !errors.Is(err, ErrCommandUnauthorized) {
		t.Fatalf("nil gate RecordDecision should fail closed, got %v", err)
	}
	nilGate.ReleaseDecision("APR-2")
	if nilGate.TrackedCount() != 0 {
		t.Fatalf("nil gate TrackedCount should be 0")
	}
}

func TestCommandDispatcher_AllCommandsHappyPath(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)
	var sinkEntries []CommandAuditEntry
	var sinkMu sync.Mutex

	gate := NewApprovalGate(CommandAuthPolicy{
		ApproverAllowlist: map[Channel][]string{
			ChannelSlack: {"U_APPROVER"},
		},
	}, DefaultMaxTrackedDecisions)

	dispatcher := NewCommandDispatcher(CommandDispatcherConfig{
		Gate: gate,
		Handlers: CommandHandlers{
			OnStatus: func(_ context.Context, _ CommandRequest, _ ParsedCommand) (string, error) {
				return "swarm: healthy", nil
			},
			OnWhatsNext: func(_ context.Context, _ CommandRequest, _ ParsedCommand) (string, error) {
				return "next: PRI-021", nil
			},
			OnApprove: func(_ context.Context, _ CommandRequest, cmd ParsedCommand) (string, error) {
				return "approved " + cmd.TargetID + " (" + cmd.Note + ")", nil
			},
			OnReject: func(_ context.Context, _ CommandRequest, cmd ParsedCommand) (string, error) {
				return "rejected " + cmd.TargetID + ": " + cmd.Reason, nil
			},
			OnPause: func(_ context.Context, _ CommandRequest, cmd ParsedCommand) (string, error) {
				return "paused: " + cmd.Reason, nil
			},
			OnResume: func(_ context.Context, _ CommandRequest, cmd ParsedCommand) (string, error) {
				return "resumed: " + cmd.Note, nil
			},
		},
		AuditSink: func(entry CommandAuditEntry) {
			sinkMu.Lock()
			sinkEntries = append(sinkEntries, entry)
			sinkMu.Unlock()
		},
		AuditCapacity: 16,
		Now:           func() time.Time { return fixedNow },
	})

	cases := []struct {
		body      string
		sender    string
		wantReply string
		wantCmd   CommandName
	}{
		{body: "/status", sender: "U_VIEWER", wantReply: "swarm: healthy", wantCmd: CommandStatus},
		{body: "/whats-next", sender: "U_VIEWER", wantReply: "next: PRI-021", wantCmd: CommandWhatsNext},
		{body: "/help", sender: "U_VIEWER", wantReply: DefaultHelpText, wantCmd: CommandHelp},
		{body: "/approve BLI-100 lgtm", sender: "U_APPROVER", wantReply: "approved BLI-100 (lgtm)", wantCmd: CommandApprove},
		{body: "/reject BLI-101 race detected", sender: "U_APPROVER", wantReply: "rejected BLI-101: race detected", wantCmd: CommandReject},
		{body: "/pause deploy freeze", sender: "U_APPROVER", wantReply: "paused: deploy freeze", wantCmd: CommandPause},
		{body: "/resume green light", sender: "U_APPROVER", wantReply: "resumed: green light", wantCmd: CommandResume},
	}

	for i, tc := range cases {
		req := NewCommandRequestFromIngress(IngressMessage{
			Channel:    ChannelSlack,
			ExternalID: fmt.Sprintf("evt-%d", i),
			ThreadID:   "thread-99",
			FromUser:   tc.sender,
			Text:       tc.body,
		}, true, &IdentityBinding{AccountID: "ACC-100"})

		res, err := dispatcher.Dispatch(context.Background(), req)
		if err != nil {
			t.Fatalf("Dispatch(%q) unexpected err: %v", tc.body, err)
		}
		if !res.IsCommand {
			t.Fatalf("Dispatch(%q) IsCommand = false, want true", tc.body)
		}
		if res.Denied || res.DenialCode != DenialNone {
			t.Fatalf("Dispatch(%q) unexpectedly denied: %+v", tc.body, res)
		}
		if res.Command.Name != tc.wantCmd {
			t.Errorf("Dispatch(%q) cmd = %q, want %q", tc.body, res.Command.Name, tc.wantCmd)
		}
		if res.ReplyText != tc.wantReply {
			t.Errorf("Dispatch(%q) ReplyText = %q, want %q", tc.body, res.ReplyText, tc.wantReply)
		}
		if res.Channel != ChannelSlack || res.ThreadID != "thread-99" || res.Recipient != tc.sender {
			t.Errorf("Dispatch(%q) reply routing mismatch: %+v", tc.body, res)
		}
		if res.AuditEntry.AccountID != "ACC-100" || !res.AuditEntry.Timestamp.Equal(fixedNow) {
			t.Errorf("Dispatch(%q) audit metadata mismatch: %+v", tc.body, res.AuditEntry)
		}
		egress := res.Reply.ToEgressMessage("evt-reply")
		if egress.Channel != ChannelSlack || egress.Target != "thread-99" || egress.Body != tc.wantReply {
			t.Errorf("ToEgressMessage mismatch: %+v", egress)
		}
	}

	// Plain-text passthrough should not trigger audit entries.
	passRes, err := dispatcher.Dispatch(context.Background(), CommandRequest{
		Channel:  ChannelSlack,
		ThreadID: "thread-99",
		SenderID: "U_VIEWER",
		Body:     "normal steering text",
		Verified: true,
	})
	if err != nil {
		t.Fatalf("passthrough unexpected err: %v", err)
	}
	if passRes.IsCommand {
		t.Fatalf("expected IsCommand = false for plain text")
	}

	recent := dispatcher.RecentAudit(0)
	if len(recent) != len(cases) {
		t.Fatalf("RecentAudit(0) len = %d, want %d", len(recent), len(cases))
	}
	sinkMu.Lock()
	sinkCount := len(sinkEntries)
	sinkMu.Unlock()
	if sinkCount != len(cases) {
		t.Fatalf("AuditSink count = %d, want %d", sinkCount, len(cases))
	}
}

func TestCommandDispatcher_AdversarialBoundariesAndRollback(t *testing.T) {
	t.Parallel()

	var handlerCalls atomic.Int32
	var failApprove atomic.Bool

	gate := NewApprovalGate(CommandAuthPolicy{
		ApproverAllowlist: map[Channel][]string{
			ChannelSlack: {"U_ADMIN"},
		},
	}, DefaultMaxTrackedDecisions)

	dispatcher := NewCommandDispatcher(CommandDispatcherConfig{
		Gate: gate,
		Handlers: CommandHandlers{
			OnStatus: func(_ context.Context, _ CommandRequest, _ ParsedCommand) (string, error) {
				handlerCalls.Add(1)
				return "ok", nil
			},
			OnApprove: func(_ context.Context, _ CommandRequest, cmd ParsedCommand) (string, error) {
				handlerCalls.Add(1)
				if failApprove.Load() {
					return "", errors.New("storage unavailable")
				}
				return "approved " + cmd.TargetID, nil
			},
			OnReject: func(_ context.Context, _ CommandRequest, _ ParsedCommand) (string, error) {
				handlerCalls.Add(1)
				return "rejected", nil
			},
			OnPause: func(_ context.Context, _ CommandRequest, _ ParsedCommand) (string, error) {
				handlerCalls.Add(1)
				return "paused", nil
			},
			OnResume: func(_ context.Context, _ CommandRequest, _ ParsedCommand) (string, error) {
				handlerCalls.Add(1)
				return "resumed", nil
			},
		},
	})

	negatives := []struct {
		name     string
		req      CommandRequest
		wantErr  error
		wantCode DenialCode
	}{
		{
			name: "unverified status",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_ADMIN",
				Body:     "/status",
				Verified: false,
			},
			wantErr:  ErrCommandUnverified,
			wantCode: DenialUnverified,
		},
		{
			name: "unallowlisted sender on /approve",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_INTRUDER",
				Body:     "/approve BLI-1",
				Verified: true,
			},
			wantErr:  ErrCommandUnauthorized,
			wantCode: DenialUnauthorized,
		},
		{
			name: "unallowlisted sender on /reject",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_INTRUDER",
				Body:     "/reject BLI-1 bad",
				Verified: true,
			},
			wantErr:  ErrCommandUnauthorized,
			wantCode: DenialUnauthorized,
		},
		{
			name: "unallowlisted sender on /pause",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_INTRUDER",
				Body:     "/pause",
				Verified: true,
			},
			wantErr:  ErrCommandUnauthorized,
			wantCode: DenialUnauthorized,
		},
		{
			name: "unallowlisted sender on /resume",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_INTRUDER",
				Body:     "/resume",
				Verified: true,
			},
			wantErr:  ErrCommandUnauthorized,
			wantCode: DenialUnauthorized,
		},
		{
			name: "missing target_id on /approve",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_ADMIN",
				Body:     "/approve",
				Verified: true,
			},
			wantErr:  ErrCommandMalformed,
			wantCode: DenialMalformed,
		},
		{
			name: "missing reason on /reject",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_ADMIN",
				Body:     "/reject BLI-1",
				Verified: true,
			},
			wantErr:  ErrCommandMalformed,
			wantCode: DenialMalformed,
		},
		{
			name: "unknown slash command",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_ADMIN",
				Body:     "/nuke",
				Verified: true,
			},
			wantErr:  ErrCommandUnknown,
			wantCode: DenialUnknownCommand,
		},
		{
			name: "oversized command",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_ADMIN",
				Body:     "/pause " + strings.Repeat("a", MaxCommandLength),
				Verified: true,
			},
			wantErr:  ErrCommandTooLong,
			wantCode: DenialTooLong,
		},
		{
			name: "control character injection",
			req: CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_ADMIN",
				Body:     "/approve BLI-1\x00evil",
				Verified: true,
			},
			wantErr:  ErrCommandMalformed,
			wantCode: DenialMalformed,
		},
	}

	for _, tc := range negatives {
		res, err := dispatcher.Dispatch(context.Background(), tc.req)
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
		}
		if !res.Denied || res.DenialCode != tc.wantCode {
			t.Fatalf("%s: denied=%v code=%q, want denied=true code=%q", tc.name, res.Denied, res.DenialCode, tc.wantCode)
		}
	}
	if calls := handlerCalls.Load(); calls != 0 {
		t.Fatalf("expected 0 handler invocations on denied requests, got %d", calls)
	}
	if gate.TrackedCount() != 0 {
		t.Fatalf("expected 0 tracked decisions after denied requests, got %d", gate.TrackedCount())
	}

	// Handler error rolls back replay reservation so retry succeeds.
	failApprove.Store(true)
	res, err := dispatcher.Dispatch(context.Background(), CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "U_ADMIN",
		Body:     "/approve BLI-99",
		Verified: true,
	})
	if err == nil || !res.Denied || res.DenialCode != DenialHandlerError {
		t.Fatalf("expected handler error denial, got res=%+v err=%v", res, err)
	}
	if gate.CheckReplay("BLI-99") {
		t.Fatalf("expected BLI-99 decision to be rolled back on handler error")
	}

	// Retry succeeds, then duplicate replay is rejected.
	failApprove.Store(false)
	res, err = dispatcher.Dispatch(context.Background(), CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "U_ADMIN",
		Body:     "/approve BLI-99",
		Verified: true,
	})
	if err != nil || res.Denied {
		t.Fatalf("expected retry of BLI-99 to succeed, got res=%+v err=%v", res, err)
	}

	replayRes, replayErr := dispatcher.Dispatch(context.Background(), CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "U_ADMIN",
		Body:     "/approve BLI-99",
		Verified: true,
	})
	if !errors.Is(replayErr, ErrCommandReplay) || !replayRes.Denied || replayRes.DenialCode != DenialReplay {
		t.Fatalf("expected ErrCommandReplay on duplicate /approve, got res=%+v err=%v", replayRes, replayErr)
	}
}

func TestCommandDispatcher_NilHandlerFallbackAndAuditRing(t *testing.T) {
	t.Parallel()

	gate := NewApprovalGate(CommandAuthPolicy{
		GlobalApprovers: []string{"OP1"},
	}, 0)

	// No handlers wired at all; small audit ring capacity = 3.
	dispatcher := NewCommandDispatcher(CommandDispatcherConfig{
		Gate:          gate,
		AuditCapacity: 3,
	})

	cmds := []string{
		"/status",
		"/whats-next",
		"/approve BLI-777",
		"/pause",
		"/resume",
		"/help",
	}
	for _, body := range cmds {
		res, err := dispatcher.Dispatch(context.Background(), CommandRequest{
			Channel:  ChannelGeneric,
			SenderID: "OP1",
			Body:     body,
			Verified: true,
		})
		if err != nil {
			t.Fatalf("nil-handler fallback for %q failed: %v", body, err)
		}
		if res.ReplyText == "" {
			t.Fatalf("expected non-empty fallback reply for %q", body)
		}
	}

	recentAll := dispatcher.RecentAudit(0)
	if len(recentAll) != 3 {
		t.Fatalf("RecentAudit(0) len = %d, want 3 (bounded capacity)", len(recentAll))
	}
	if recentAll[0].Command != CommandPause || recentAll[1].Command != CommandResume || recentAll[2].Command != CommandHelp {
		t.Fatalf("unexpected ring order: %+v", recentAll)
	}

	recentTwo := dispatcher.RecentAudit(2)
	if len(recentTwo) != 2 || recentTwo[0].Command != CommandResume || recentTwo[1].Command != CommandHelp {
		t.Fatalf("RecentAudit(2) mismatch: %+v", recentTwo)
	}

	// Default zero-config dispatcher fails closed for privileged commands.
	defaultDispatcher := NewCommandDispatcher(CommandDispatcherConfig{})
	if _, err := defaultDispatcher.Dispatch(context.Background(), CommandRequest{
		Channel:  ChannelSlack,
		SenderID: "ANYONE",
		Body:     "/pause",
		Verified: true,
	}); !errors.Is(err, ErrCommandUnauthorized) {
		t.Fatalf("expected default dispatcher to fail closed on /pause, got %v", err)
	}

	// Nil dispatcher fails closed cleanly.
	var nilDispatcher *CommandDispatcher
	if _, err := nilDispatcher.Dispatch(context.Background(), CommandRequest{Body: "/status", Verified: true}); !errors.Is(err, ErrCommandMalformed) {
		t.Fatalf("expected nil dispatcher to return ErrCommandMalformed, got %v", err)
	}
	if got := nilDispatcher.RecentAudit(5); len(got) != 0 {
		t.Fatalf("expected empty audit from nil dispatcher, got %d", len(got))
	}
}

func TestCommandDispatcher_ConcurrentDispatchAndAuditRace(t *testing.T) {
	t.Parallel()

	gate := NewApprovalGate(CommandAuthPolicy{
		ApproverAllowlist: map[Channel][]string{
			ChannelSlack: {"U_ADMIN"},
		},
	}, 64)

	var approveWins atomic.Int32
	dispatcher := NewCommandDispatcher(CommandDispatcherConfig{
		Gate:          gate,
		AuditCapacity: 32,
		Handlers: CommandHandlers{
			OnStatus: func(_ context.Context, _ CommandRequest, _ ParsedCommand) (string, error) {
				return "ok", nil
			},
			OnApprove: func(_ context.Context, _ CommandRequest, cmd ParsedCommand) (string, error) {
				approveWins.Add(1)
				return "approved " + cmd.TargetID, nil
			},
		},
	})

	const workers = 24
	var wg sync.WaitGroup
	var replayCount atomic.Int32

	// Concurrent identical /approve on the same target ID: exactly 1 must win, rest get ErrCommandReplay.
	for i := 0; i < workers; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("bridge-command-concurrent-test", "exercise concurrent command dispatch and audit reads").StartSimple(func() {
			defer wg.Done()
			_, err := dispatcher.Dispatch(context.Background(), CommandRequest{
				Channel:  ChannelSlack,
				ThreadID: "t-race",
				SenderID: "U_ADMIN",
				Body:     "/approve BLI-RACE-1",
				Verified: true,
			})
			if errors.Is(err, ErrCommandReplay) {
				replayCount.Add(1)
			} else if err != nil {
				t.Errorf("worker %d unexpected err: %v", idx, err)
			}

			// Interleave /status and RecentAudit reads concurrently.
			_, _ = dispatcher.Dispatch(context.Background(), CommandRequest{
				Channel:  ChannelSlack,
				SenderID: "U_VIEWER",
				Body:     "/status",
				Verified: true,
			})
			_ = dispatcher.RecentAudit(10)
		})
	}
	wg.Wait()

	if got := approveWins.Load(); got != 1 {
		t.Fatalf("expected exactly 1 concurrent approval win, got %d", got)
	}
	if got := replayCount.Load(); got != workers-1 {
		t.Fatalf("expected %d replay rejections, got %d", workers-1, got)
	}
	if len(dispatcher.RecentAudit(0)) == 0 {
		t.Fatalf("expected non-empty audit ring after concurrent dispatch")
	}
}
