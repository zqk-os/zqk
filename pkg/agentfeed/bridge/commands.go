package bridge

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// CommandName identifies a canonical vendor-neutral bridge slash command.
type CommandName string

// DenialCode identifies a machine-readable reason why a bridge slash command was denied.
type DenialCode string

const (
	// CommandPrefix is the leading character that identifies a slash command.
	CommandPrefix = "/"

	// MaxCommandLength bounds raw slash-command input length in bytes to prevent abuse.
	MaxCommandLength = 2048

	// DefaultMaxTrackedDecisions bounds the in-memory approval replay guard capacity.
	DefaultMaxTrackedDecisions = 1024

	// DefaultAuditRingCapacity bounds the in-memory command audit ring buffer capacity.
	DefaultAuditRingCapacity = 256

	// Supported canonical vendor-neutral slash commands.
	CommandStatus    CommandName = "status"
	CommandWhatsNext CommandName = "whats-next"
	CommandApprove   CommandName = "approve"
	CommandReject    CommandName = "reject"
	CommandPause     CommandName = "pause"
	CommandResume    CommandName = "resume"
	CommandHelp      CommandName = "help"

	// Machine-readable denial reason codes.
	DenialNone           DenialCode = ""
	DenialUnverified     DenialCode = "unverified"
	DenialUnauthorized   DenialCode = "unauthorized"
	DenialUnknownCommand DenialCode = "unknown_command"
	DenialMalformed      DenialCode = "malformed"
	DenialReplay         DenialCode = "replay"
	DenialTooLong        DenialCode = "too_long"
	DenialHandlerError   DenialCode = "handler_error"

	// DefaultHelpText is the vendor-neutral usage summary returned by /help when no custom handler is set.
	DefaultHelpText = "Available commands:\n" +
		"  /status                    Show current swarm and plan status\n" +
		"  /whats-next                Show next recommended workflow action\n" +
		"  /approve <id> [note...]    Approve a gated target (approvers only)\n" +
		"  /reject <id> <reason...>   Reject a gated target with reason (approvers only)\n" +
		"  /pause [reason...]         Pause autonomous execution (approvers only)\n" +
		"  /resume [note...]          Resume autonomous execution (approvers only)\n" +
		"  /help                      Show this command reference"

	replyMetaCommand    = "command"
	replyMetaThreadID   = "thread_id"
	replyMetaDenialCode = "denial_code"
	replyEventType      = "bridge_command_reply"

	errFmtCommandTooLong            = "command length %d exceeds limit %d"
	errMsgCommandControlChar        = "command contains forbidden control character"
	errMsgEmptyCommandName          = "empty command name"
	errFmtInvalidTargetID           = "invalid target_id %q"
	errMsgApprovalGateNotConfigured = "approval gate not configured"
	errMsgDecisionRequiresTargetID  = "decision requires non-empty target_id"
	errFmtTargetAlreadyDecided      = "target %q already decided"
	errMsgDispatcherNil             = "command dispatcher is nil"

	fallbackAckForPrefix       = " acknowledged for "
	fallbackNoHandlerSuffix    = " (no handler configured)."
	fallbackAckNoHandlerSuffix = " acknowledged (no handler configured)."
	replyDeniedPrefix          = "Command denied ("
)

var (
	// ErrCommandUnverified indicates the inbound request has not passed SecurityGate verification.
	ErrCommandUnverified = errfmt.Errorf("bridge command: request is not security-verified")
	// ErrCommandUnauthorized indicates the sender is not allowlisted for the requested command.
	ErrCommandUnauthorized = errfmt.Errorf("bridge command: sender is not authorized")
	// ErrCommandUnknown indicates an unrecognized slash command name.
	ErrCommandUnknown = errfmt.Errorf("bridge command: unknown slash command")
	// ErrCommandMalformed indicates invalid syntax, missing required arguments, or forbidden control characters.
	ErrCommandMalformed = errfmt.Errorf("bridge command: malformed command syntax")
	// ErrCommandReplay indicates a duplicate approval/rejection attempt for an already-decided target.
	ErrCommandReplay = errfmt.Errorf("bridge command: duplicate approval decision replay")
	// ErrCommandTooLong indicates the slash command exceeds MaxCommandLength bytes.
	ErrCommandTooLong = errfmt.Errorf("bridge command: exceeds maximum length")
)

// IsPrivileged reports whether the command mutates execution or approval state.
func (c CommandName) IsPrivileged() bool {
	switch c {
	case CommandApprove, CommandReject, CommandPause, CommandResume:
		return true
	default:
		return false
	}
}

// ParsedCommand is the deterministic, vendor-neutral representation of a slash command.
type ParsedCommand struct {
	Name       CommandName `json:"name"`
	Raw        string      `json:"raw"`
	TargetID   string      `json:"target_id,omitempty"`
	Note       string      `json:"note,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	Args       []string    `json:"args,omitempty"`
	Privileged bool        `json:"privileged"`
}

// ParseCommand parses a vendor-neutral message body into a ParsedCommand.
// Plain-text messages that do not start with "/" return (zero, false, nil) so normal
// steering messages pass through untouched.
func ParseCommand(body string) (ParsedCommand, bool, error) {
	trimmed := strings.TrimSpace(body)
	if !strings.HasPrefix(trimmed, CommandPrefix) {
		return ParsedCommand{}, false, nil
	}
	if len(body) > MaxCommandLength || len(trimmed) > MaxCommandLength {
		return ParsedCommand{}, true, errfmt.Newf(errFmtCommandTooLong, len(body), MaxCommandLength).Wrap(ErrCommandTooLong)
	}
	if containsControlChar(trimmed) {
		return ParsedCommand{}, true, errfmt.Newf(errMsgCommandControlChar).Wrap(ErrCommandMalformed)
	}

	token, rest := splitCommandToken(trimmed)
	cmdToken := strings.ToLower(strings.TrimPrefix(token, CommandPrefix))
	if cmdToken == "" {
		return ParsedCommand{}, true, errfmt.Newf(errMsgEmptyCommandName).Wrap(ErrCommandMalformed)
	}

	name := CommandName(cmdToken)
	cmd := ParsedCommand{
		Name:       name,
		Raw:        trimmed,
		Privileged: name.IsPrivileged(),
	}

	switch name {
	case CommandStatus, CommandWhatsNext, CommandHelp:
		if rest != "" {
			return ParsedCommand{}, true, errfmt.Newf("command /%s does not accept arguments", name).Wrap(ErrCommandMalformed)
		}
		return cmd, true, nil

	case CommandApprove:
		targetID, note := splitCommandToken(rest)
		if targetID == "" {
			return ParsedCommand{}, true, errfmt.Newf("/approve requires <target_id>").Wrap(ErrCommandMalformed)
		}
		if strings.HasPrefix(targetID, CommandPrefix) {
			return ParsedCommand{}, true, errfmt.Newf(errFmtInvalidTargetID, targetID).Wrap(ErrCommandMalformed)
		}
		cmd.TargetID = targetID
		cmd.Note = note
		cmd.Args = buildArgs(targetID, note)
		return cmd, true, nil

	case CommandReject:
		targetID, reason := splitCommandToken(rest)
		if targetID == "" {
			return ParsedCommand{}, true, errfmt.Newf("/reject requires <target_id> and <reason>").Wrap(ErrCommandMalformed)
		}
		if strings.HasPrefix(targetID, CommandPrefix) {
			return ParsedCommand{}, true, errfmt.Newf(errFmtInvalidTargetID, targetID).Wrap(ErrCommandMalformed)
		}
		if reason == "" {
			return ParsedCommand{}, true, errfmt.Newf("/reject requires a non-empty <reason>").Wrap(ErrCommandMalformed)
		}
		cmd.TargetID = targetID
		cmd.Reason = reason
		cmd.Args = buildArgs(targetID, reason)
		return cmd, true, nil

	case CommandPause:
		cmd.Reason = rest
		if rest != "" {
			cmd.Args = []string{rest}
		}
		return cmd, true, nil

	case CommandResume:
		cmd.Note = rest
		if rest != "" {
			cmd.Args = []string{rest}
		}
		return cmd, true, nil

	default:
		return ParsedCommand{Name: name, Raw: trimmed}, true, errfmt.Newf("unrecognized command /%s", cmdToken).Wrap(ErrCommandUnknown)
	}
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func splitCommandToken(s string) (string, string) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "", ""
	}
	idx := strings.IndexFunc(trimmed, unicode.IsSpace)
	if idx < 0 {
		return trimmed, ""
	}
	return trimmed[:idx], strings.TrimSpace(trimmed[idx:])
}

func buildArgs(first, rest string) []string {
	if rest == "" {
		return []string{first}
	}
	return []string{first, rest}
}

// CommandAuthPolicy defines fail-closed RBAC rules for bridge slash commands.
type CommandAuthPolicy struct {
	// ApproverAllowlist maps channel -> sender IDs allowed to execute privileged commands
	// (/approve, /reject, /pause, /resume). Wildcards ("*") are ignored fail-closed.
	ApproverAllowlist map[Channel][]string
	// GlobalApprovers lists sender IDs allowed to execute privileged commands on any channel.
	GlobalApprovers []string

	// OperatorAllowlist optionally restricts read-only commands (/status, /whats-next, /help)
	// per channel. When both OperatorAllowlist and GlobalOperators are empty, any Verified
	// sender may invoke read-only commands.
	OperatorAllowlist map[Channel][]string
	// GlobalOperators optionally lists sender IDs allowed to execute read-only commands on any channel.
	GlobalOperators []string
}

// ApprovalDecisionRecord captures a recorded approval or rejection decision for replay protection.
type ApprovalDecisionRecord struct {
	DecisionKey string      `json:"decision_key"`
	Command     CommandName `json:"command"`
	TargetID    string      `json:"target_id"`
	Channel     Channel     `json:"channel"`
	SenderID    string      `json:"sender_id"`
	RecordedAt  time.Time   `json:"recorded_at"`
}

// ApprovalGate enforces fail-closed command authorization and bounded replay/idempotency protection.
type ApprovalGate struct {
	mu                  sync.RWMutex
	approversByChannel  map[Channel]map[string]struct{}
	globalApprovers     map[string]struct{}
	operatorsByChannel  map[Channel]map[string]struct{}
	globalOperators     map[string]struct{}
	operatorRestricted  bool
	maxTrackedDecisions int
	decisions           map[string]ApprovalDecisionRecord
	order               []string
	now                 func() time.Time
}

// NewApprovalGate constructs a fail-closed ApprovalGate with bounded replay tracking.
func NewApprovalGate(policy CommandAuthPolicy, maxTrackedDecisions int) *ApprovalGate {
	if maxTrackedDecisions <= 0 {
		maxTrackedDecisions = DefaultMaxTrackedDecisions
	}
	approversByCh := buildChannelAllowSet(policy.ApproverAllowlist)
	globalApprovers := buildGlobalAllowSet(policy.GlobalApprovers)
	operatorsByCh := buildChannelAllowSet(policy.OperatorAllowlist)
	globalOperators := buildGlobalAllowSet(policy.GlobalOperators)

	operatorRestricted := len(policy.OperatorAllowlist) > 0 || len(policy.GlobalOperators) > 0

	return &ApprovalGate{
		approversByChannel:  approversByCh,
		globalApprovers:     globalApprovers,
		operatorsByChannel:  operatorsByCh,
		globalOperators:     globalOperators,
		operatorRestricted:  operatorRestricted,
		maxTrackedDecisions: maxTrackedDecisions,
		decisions:           make(map[string]ApprovalDecisionRecord),
		order:               make([]string, 0, maxTrackedDecisions),
		now:                 time.Now,
	}
}

func buildChannelAllowSet(src map[Channel][]string) map[Channel]map[string]struct{} {
	out := make(map[Channel]map[string]struct{}, len(src))
	for rawCh, senders := range src {
		ch := normalizeChannel(rawCh)
		if ch == "" {
			continue
		}
		set := make(map[string]struct{}, len(senders))
		for _, s := range senders {
			norm := NormalizeSenderID(ch, s)
			if norm == "" {
				continue
			}
			set[norm] = struct{}{}
		}
		if len(set) > 0 {
			out[ch] = set
		}
	}
	return out
}

func buildGlobalAllowSet(senders []string) map[string]struct{} {
	out := make(map[string]struct{}, len(senders))
	for _, s := range senders {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || strings.Contains(trimmed, wildcardToken) {
			continue
		}
		out[trimmed] = struct{}{}
	}
	return out
}

func matchSender(ch Channel, normSender string, byChannel map[Channel]map[string]struct{}, global map[string]struct{}) bool {
	if normSender == "" {
		return false
	}
	if set, ok := byChannel[ch]; ok {
		if _, found := set[normSender]; found {
			return true
		}
	}
	if _, found := global[normSender]; found {
		return true
	}
	if ch == ChannelSMS {
		for rawGlobal := range global {
			if NormalizeSenderID(ChannelSMS, rawGlobal) == normSender {
				return true
			}
		}
	}
	return false
}

// Authorize validates SecurityGate verification and fail-closed RBAC for the request and command.
func (g *ApprovalGate) Authorize(req CommandRequest, cmd ParsedCommand) error {
	if g == nil {
		return errfmt.Newf(errMsgApprovalGateNotConfigured).Wrap(ErrCommandUnauthorized)
	}
	if !req.Verified {
		return ErrCommandUnverified
	}
	ch := normalizeChannel(req.Channel)
	if ch == "" {
		ch = ChannelGeneric
	}
	normSender := NormalizeSenderID(ch, req.SenderID)

	g.mu.RLock()
	defer g.mu.RUnlock()

	if cmd.Privileged {
		if matchSender(ch, normSender, g.approversByChannel, g.globalApprovers) {
			return nil
		}
		return errfmt.Newf("sender %q on channel %q not in approver allowlist for /%s", req.SenderID, ch, cmd.Name).Wrap(ErrCommandUnauthorized)
	}

	if !g.operatorRestricted {
		return nil
	}
	if matchSender(ch, normSender, g.operatorsByChannel, g.globalOperators) ||
		matchSender(ch, normSender, g.approversByChannel, g.globalApprovers) {
		return nil
	}
	return errfmt.Newf("sender %q on channel %q not in operator allowlist for /%s", req.SenderID, ch, cmd.Name).Wrap(ErrCommandUnauthorized)
}

// CheckReplay reports whether an approval/rejection decision for targetID has already been recorded.
func (g *ApprovalGate) CheckReplay(targetID string) bool {
	if g == nil {
		return false
	}
	key := strings.TrimSpace(targetID)
	if key == "" {
		return false
	}
	g.mu.RLock()
	_, exists := g.decisions[key]
	g.mu.RUnlock()
	return exists
}

// RecordDecision atomically checks for replay and records a decision for cmd.TargetID.
// When the tracked decision map reaches maxTrackedDecisions, the oldest entry is evicted.
func (g *ApprovalGate) RecordDecision(cmd ParsedCommand, req CommandRequest) error {
	if g == nil {
		return errfmt.Newf(errMsgApprovalGateNotConfigured).Wrap(ErrCommandUnauthorized)
	}
	key := strings.TrimSpace(cmd.TargetID)
	if key == "" {
		return errfmt.Newf(errMsgDecisionRequiresTargetID).Wrap(ErrCommandMalformed)
	}

	ch := normalizeChannel(req.Channel)
	if ch == "" {
		ch = ChannelGeneric
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.decisions[key]; exists {
		return errfmt.Newf(errFmtTargetAlreadyDecided, key).Wrap(ErrCommandReplay)
	}

	if len(g.order) >= g.maxTrackedDecisions {
		evicted := g.order[0]
		delete(g.decisions, evicted)
		copy(g.order, g.order[1:])
		g.order[len(g.order)-1] = key
	} else {
		g.order = append(g.order, key)
	}

	nowFn := g.now
	if nowFn == nil {
		nowFn = time.Now
	}
	g.decisions[key] = ApprovalDecisionRecord{
		DecisionKey: key,
		Command:     cmd.Name,
		TargetID:    key,
		Channel:     ch,
		SenderID:    strings.TrimSpace(req.SenderID),
		RecordedAt:  nowFn().UTC(),
	}
	return nil
}

// ReleaseDecision removes a previously recorded decision key (used to roll back on handler failure).
func (g *ApprovalGate) ReleaseDecision(targetID string) {
	if g == nil {
		return
	}
	key := strings.TrimSpace(targetID)
	if key == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.decisions[key]; !exists {
		return
	}
	delete(g.decisions, key)
	for i, existing := range g.order {
		if existing == key {
			copy(g.order[i:], g.order[i+1:])
			g.order[len(g.order)-1] = ""
			g.order = g.order[:len(g.order)-1]
			break
		}
	}
}

// TrackedCount returns the number of approval decisions currently retained by the replay guard.
func (g *ApprovalGate) TrackedCount() int {
	if g == nil {
		return 0
	}
	g.mu.RLock()
	n := len(g.decisions)
	g.mu.RUnlock()
	return n
}

// CommandRequest carries a vendor-neutral, SecurityGate-annotated inbound message for command dispatch.
type CommandRequest struct {
	Channel    Channel          `json:"channel"`
	ExternalID string           `json:"external_id,omitempty"`
	ThreadID   string           `json:"thread_id,omitempty"`
	SenderID   string           `json:"sender_id"`
	Recipient  string           `json:"recipient,omitempty"`
	Body       string           `json:"body"`
	Verified   bool             `json:"verified"`
	Identity   *IdentityBinding `json:"identity,omitempty"`
	ReceivedAt time.Time        `json:"received_at,omitempty"`
}

// NewCommandRequestFromIngress constructs a CommandRequest from a normalized IngressMessage
// and SecurityGate verification outcome.
func NewCommandRequestFromIngress(msg IngressMessage, verified bool, identity *IdentityBinding) CommandRequest {
	return CommandRequest{
		Channel:    msg.Channel,
		ExternalID: msg.ExternalID,
		ThreadID:   msg.ThreadID,
		SenderID:   msg.FromUser,
		Recipient:  msg.FromUser,
		Body:       msg.Text,
		Verified:   verified,
		Identity:   identity,
	}
}

// OutboundReply is a vendor-neutral, thread-bound reply payload ready for EgressAdapter delivery.
type OutboundReply struct {
	Channel   Channel           `json:"channel"`
	ThreadID  string            `json:"thread_id,omitempty"`
	Recipient string            `json:"recipient,omitempty"`
	Text      string            `json:"text"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

// ToEgressMessage converts an OutboundReply into a normalized EgressMessage for EgressRouter delivery.
func (r OutboundReply) ToEgressMessage(eventID string) EgressMessage {
	meta := maps.Clone(r.Metadata)
	if meta == nil {
		meta = make(map[string]string)
	}
	if r.ThreadID != "" {
		meta[replyMetaThreadID] = r.ThreadID
	}
	return EgressMessage{
		EventID:   strings.TrimSpace(eventID),
		Channel:   r.Channel,
		Target:    r.ThreadID,
		Recipient: r.Recipient,
		EventType: replyEventType,
		Body:      r.Text,
		Metadata:  meta,
		Timestamp: time.Now().UTC(),
	}
}

// CommandAuditEntry is an immutable audit record emitted for every slash-command attempt.
type CommandAuditEntry struct {
	Timestamp  time.Time   `json:"timestamp"`
	Channel    Channel     `json:"channel"`
	ThreadID   string      `json:"thread_id,omitempty"`
	ExternalID string      `json:"external_id,omitempty"`
	SenderID   string      `json:"sender_id"`
	AccountID  string      `json:"account_id,omitempty"`
	Command    CommandName `json:"command,omitempty"`
	TargetID   string      `json:"target_id,omitempty"`
	Verified   bool        `json:"verified"`
	Denied     bool        `json:"denied"`
	DenialCode DenialCode  `json:"denial_code,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// CommandResult captures the full outcome of a CommandDispatcher.Dispatch invocation.
type CommandResult struct {
	IsCommand  bool              `json:"is_command"`
	Command    ParsedCommand     `json:"command,omitempty"`
	Channel    Channel           `json:"channel"`
	ThreadID   string            `json:"thread_id,omitempty"`
	Recipient  string            `json:"recipient,omitempty"`
	ReplyText  string            `json:"reply_text,omitempty"`
	Reply      OutboundReply     `json:"reply,omitempty"`
	AuditEntry CommandAuditEntry `json:"audit_entry,omitempty"`
	Denied     bool              `json:"denied"`
	DenialCode DenialCode        `json:"denial_code,omitempty"`
}

// CommandHandlerFunc executes a validated, authorized slash command and returns reply text.
type CommandHandlerFunc func(ctx context.Context, req CommandRequest, cmd ParsedCommand) (string, error)

// CommandHandlers wires pluggable callbacks for supported bridge slash commands.
type CommandHandlers struct {
	OnStatus    CommandHandlerFunc
	OnWhatsNext CommandHandlerFunc
	OnApprove   CommandHandlerFunc
	OnReject    CommandHandlerFunc
	OnPause     CommandHandlerFunc
	OnResume    CommandHandlerFunc
	OnHelp      CommandHandlerFunc
}

// CommandAuditSink receives immutable audit entries as slash commands are processed.
type CommandAuditSink func(entry CommandAuditEntry)

// CommandDispatcherConfig configures a vendor-neutral CommandDispatcher.
type CommandDispatcherConfig struct {
	Gate          *ApprovalGate
	Handlers      CommandHandlers
	AuditSink     CommandAuditSink
	AuditCapacity int
	Now           func() time.Time
}

// CommandDispatcher parses, authorizes, dispatches, and audits vendor-neutral bridge slash commands.
type CommandDispatcher struct {
	gate      *ApprovalGate
	handlers  CommandHandlers
	auditSink CommandAuditSink
	now       func() time.Time

	auditMu    sync.RWMutex
	auditRing  []CommandAuditEntry
	auditHead  int
	auditCount int
}

// NewCommandDispatcher constructs a thread-safe, fail-closed CommandDispatcher.
func NewCommandDispatcher(cfg CommandDispatcherConfig) *CommandDispatcher {
	gate := cfg.Gate
	if gate == nil {
		gate = NewApprovalGate(CommandAuthPolicy{}, DefaultMaxTrackedDecisions)
	}
	auditCap := cfg.AuditCapacity
	if auditCap <= 0 {
		auditCap = DefaultAuditRingCapacity
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &CommandDispatcher{
		gate:      gate,
		handlers:  cfg.Handlers,
		auditSink: cfg.AuditSink,
		now:       nowFn,
		auditRing: make([]CommandAuditEntry, auditCap),
	}
}

// Dispatch validates, authorizes, executes, and audits a vendor-neutral slash command.
// Non-command plain-text messages return (CommandResult{IsCommand: false, ...}, nil) with zero side effects.
func (d *CommandDispatcher) Dispatch(ctx context.Context, req CommandRequest) (CommandResult, error) {
	ch := normalizeChannel(req.Channel)
	if ch == "" {
		ch = ChannelGeneric
	}
	threadID := strings.TrimSpace(req.ThreadID)
	recipient := strings.TrimSpace(req.Recipient)
	if recipient == "" {
		recipient = strings.TrimSpace(req.SenderID)
	}

	if d == nil {
		err := errfmt.Newf(errMsgDispatcherNil).Wrap(ErrCommandMalformed)
		return CommandResult{
			IsCommand:  true,
			Channel:    ch,
			ThreadID:   threadID,
			Recipient:  recipient,
			Denied:     true,
			DenialCode: DenialMalformed,
		}, err
	}

	cmd, isCmd, parseErr := ParseCommand(req.Body)
	if !isCmd {
		return CommandResult{
			IsCommand: false,
			Channel:   ch,
			ThreadID:  threadID,
			Recipient: recipient,
		}, nil
	}

	if errors.Is(parseErr, ErrCommandTooLong) {
		return d.deny(req, ch, threadID, recipient, cmd, DenialTooLong, parseErr)
	}
	if !req.Verified {
		return d.deny(req, ch, threadID, recipient, cmd, DenialUnverified, ErrCommandUnverified)
	}
	if parseErr != nil {
		code := DenialMalformed
		if errors.Is(parseErr, ErrCommandUnknown) {
			code = DenialUnknownCommand
		}
		return d.deny(req, ch, threadID, recipient, cmd, code, parseErr)
	}

	if authErr := d.gate.Authorize(req, cmd); authErr != nil {
		code := DenialUnauthorized
		if errors.Is(authErr, ErrCommandUnverified) {
			code = DenialUnverified
		}
		return d.deny(req, ch, threadID, recipient, cmd, code, authErr)
	}

	isDecision := cmd.Name == CommandApprove || cmd.Name == CommandReject
	if isDecision {
		if replayErr := d.gate.RecordDecision(cmd, req); replayErr != nil {
			code := DenialReplay
			if !errors.Is(replayErr, ErrCommandReplay) {
				code = DenialMalformed
			}
			return d.deny(req, ch, threadID, recipient, cmd, code, replayErr)
		}
	}

	replyText, execErr := d.executeHandler(ctx, req, cmd)
	if execErr != nil {
		if isDecision {
			d.gate.ReleaseDecision(cmd.TargetID)
		}
		return d.deny(req, ch, threadID, recipient, cmd, DenialHandlerError, execErr)
	}

	entry := d.buildAuditEntry(req, ch, threadID, cmd, false, DenialNone, nil)
	d.recordAudit(entry)

	reply := OutboundReply{
		Channel:   ch,
		ThreadID:  threadID,
		Recipient: recipient,
		Text:      replyText,
		Metadata: map[string]string{
			replyMetaCommand: string(cmd.Name),
		},
	}

	return CommandResult{
		IsCommand:  true,
		Command:    cmd,
		Channel:    ch,
		ThreadID:   threadID,
		Recipient:  recipient,
		ReplyText:  replyText,
		Reply:      reply,
		AuditEntry: entry,
		Denied:     false,
		DenialCode: DenialNone,
	}, nil
}

func (d *CommandDispatcher) executeHandler(ctx context.Context, req CommandRequest, cmd ParsedCommand) (string, error) {
	var fn CommandHandlerFunc
	switch cmd.Name {
	case CommandStatus:
		fn = d.handlers.OnStatus
	case CommandWhatsNext:
		fn = d.handlers.OnWhatsNext
	case CommandApprove:
		fn = d.handlers.OnApprove
	case CommandReject:
		fn = d.handlers.OnReject
	case CommandPause:
		fn = d.handlers.OnPause
	case CommandResume:
		fn = d.handlers.OnResume
	case CommandHelp:
		fn = d.handlers.OnHelp
		if fn == nil {
			return DefaultHelpText, nil
		}
	}
	if fn == nil {
		return fallbackReplyText(cmd), nil
	}
	return fn(ctx, req, cmd)
}

func fallbackReplyText(cmd ParsedCommand) string {
	if cmd.TargetID != "" {
		return "Command /" + string(cmd.Name) + fallbackAckForPrefix + cmd.TargetID + fallbackNoHandlerSuffix
	}
	return "Command /" + string(cmd.Name) + fallbackAckNoHandlerSuffix
}

func (d *CommandDispatcher) deny(
	req CommandRequest,
	ch Channel,
	threadID string,
	recipient string,
	cmd ParsedCommand,
	code DenialCode,
	cause error,
) (CommandResult, error) {
	entry := d.buildAuditEntry(req, ch, threadID, cmd, true, code, cause)
	d.recordAudit(entry)

	replyText := replyDeniedPrefix + string(code) + "): " + cause.Error()
	reply := OutboundReply{
		Channel:   ch,
		ThreadID:  threadID,
		Recipient: recipient,
		Text:      replyText,
		Metadata: map[string]string{
			replyMetaCommand:    string(cmd.Name),
			replyMetaDenialCode: string(code),
		},
	}

	return CommandResult{
		IsCommand:  true,
		Command:    cmd,
		Channel:    ch,
		ThreadID:   threadID,
		Recipient:  recipient,
		ReplyText:  replyText,
		Reply:      reply,
		AuditEntry: entry,
		Denied:     true,
		DenialCode: code,
	}, cause
}

func (d *CommandDispatcher) buildAuditEntry(
	req CommandRequest,
	ch Channel,
	threadID string,
	cmd ParsedCommand,
	denied bool,
	code DenialCode,
	cause error,
) CommandAuditEntry {
	ts := d.now().UTC()
	accountID := ""
	if req.Identity != nil {
		accountID = strings.TrimSpace(req.Identity.AccountID)
	}
	errMsg := ""
	if cause != nil {
		errMsg = cause.Error()
	}
	return CommandAuditEntry{
		Timestamp:  ts,
		Channel:    ch,
		ThreadID:   threadID,
		ExternalID: strings.TrimSpace(req.ExternalID),
		SenderID:   strings.TrimSpace(req.SenderID),
		AccountID:  accountID,
		Command:    cmd.Name,
		TargetID:   cmd.TargetID,
		Verified:   req.Verified,
		Denied:     denied,
		DenialCode: code,
		Error:      errMsg,
	}
}

func (d *CommandDispatcher) recordAudit(entry CommandAuditEntry) {
	d.auditMu.Lock()
	if len(d.auditRing) > 0 {
		d.auditRing[d.auditHead] = entry
		d.auditHead = (d.auditHead + 1) % len(d.auditRing)
		if d.auditCount < len(d.auditRing) {
			d.auditCount++
		}
	}
	sink := d.auditSink
	d.auditMu.Unlock()

	if sink != nil {
		sink(entry)
	}
}

// RecentAudit returns up to limit most recent audit entries in chronological order.
// When limit <= 0 or exceeds the retained count, all retained entries are returned.
func (d *CommandDispatcher) RecentAudit(limit int) []CommandAuditEntry {
	if d == nil {
		return []CommandAuditEntry{}
	}
	d.auditMu.RLock()
	defer d.auditMu.RUnlock()

	if d.auditCount == 0 {
		return []CommandAuditEntry{}
	}
	n := d.auditCount
	if limit > 0 && limit < n {
		n = limit
	}
	out := make([]CommandAuditEntry, n)
	capLen := len(d.auditRing)
	start := (d.auditHead - n + capLen) % capLen
	for i := 0; i < n; i++ {
		out[i] = d.auditRing[(start+i)%capLen]
	}
	return out
}
