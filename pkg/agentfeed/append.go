package agentfeed

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentclaim"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	filelock "github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Feed sender / event_type stamps for JSONL rows (Go-only ship path).
const (
	FeedSenderIDEChat         = "ide_chat"
	FeedSenderHumanSteer      = "human_steer"
	FeedSenderChatResponder   = "chat_responder"
	FeedSenderMeshStatus      = "mesh_status"
	FeedSenderDelivery        = "delivery"
	FeedSenderPeerAck         = "peer_ack"
	FeedSenderMessagingBridge = "messaging_bridge" // Phase C enterprise ingress (optionally _slack/_teams/…)
	FeedSenderHTTPAPI         = "http_api"         // Phase D private/public HTTP surface
	FeedSenderCoordinator     = "coordinator"

	FeedEventTypeSteering         = "steering"
	FeedEventTypeChat             = "chat"
	FeedEventTypeMeshStatus       = "mesh_status"
	FeedEventTypeKernelAck        = "kernel_ack" // not peer receipt — feed write confirmation only
	FeedEventTypePeerAck          = "peer_ack"
	FeedEventTypeDeliveryReceipt  = "delivery_receipt"
	FeedEventTypeScanTests        = "scan-tests"
	FeedEventTypeCheckpoint       = "checkpoint"
	FeedEventTypePromote          = "promote"
	FeedEventTypeWake             = "wake"
	FeedEventTypeNodeHop          = "node_hop"          // intentional seated-root switch (node sovereignty)
	FeedEventTypeAwaitExpired     = "await_expired"     // deterministic expiry audit row for stale peer-ack awaits
	FeedEventTypeCommandAudit     = "command_audit"     // omnichannel bridge slash-command audit trail
	FeedEventTypeApprovalDecision = "approval_decision" // verified omnichannel approval/rejection decision
	FeedEventTypeWaitCleared      = "wait_cleared"      // emitted once when a first-class wait condition clears

	// DefaultStaleAwaitThreshold is the open peer-ack await age beyond which feed doctor flags stalled awaits.
	DefaultStaleAwaitThreshold = 10 * time.Minute
	// DefaultAutoExpireAwaitTTL is the safe TTL beyond which open peer-ack awaits are auto-expired during doctor inspection.
	DefaultAutoExpireAwaitTTL = 24 * time.Hour

	FeedKernelAgentID = "kernel"

	// JSONL / feed HTTP wire names for correspondence.
	// These are intentionally NOT objects.FieldKey* — the FieldKey literal fixer only
	// rewrites wires registered in pkg/objects/field_keys.go, so mixed maps look "half
	// fixed" unless feed code uses these JSONField* constants for the rest.
	JSONFieldEventID          = "event_id"
	JSONFieldInReplyTo        = "in_reply_to"
	JSONFieldToAgentID        = "to_agent_id"
	JSONFieldFromAgentID      = "from_agent_id"
	JSONFieldAgentID          = "agent_id"
	JSONFieldMessage          = "message"
	JSONFieldTimestamp        = "timestamp"
	JSONFieldSender           = "sender"
	JSONFieldFeedID           = "feed_id"
	JSONFieldEventPath        = "event_path"
	JSONFieldPersonaID        = "persona_id"
	JSONFieldSkipReason       = "skip_reason"
	JSONFieldInboxUnacked     = "inbox_unacked"
	JSONFieldOutboxAwait      = "outbox_awaiting_peer_ack"
	JSONFieldSchema           = "schema"
	JSONFieldSurface          = "surface"
	JSONFieldError            = "error"
	JSONFieldFields           = "fields"
	JSONFieldPeerAckAwaitID   = "peer_ack_await_id"
	JSONFieldAwaitPeerAck     = "await_peer_ack"
	JSONFieldAwaitsCompleted  = "awaits_completed"
	JSONFieldNonInterrupting  = "non_interrupting"
	JSONFieldInFlightRePrime  = "in_flight_reprime"
	JSONFieldFeedThreadID     = "feed_thread_id"
	JSONFieldThreadCreated    = "thread_created"
	JSONFieldMetadata         = "metadata"
	JSONFieldDelegationID     = "delegation_id"
	JSONFieldInstructionClass = "instruction_class"
)

// EventEmitter interface abstracts MCP notification broadcasting.
type EventEmitter interface {
	Emit(event any) int
}

// AppendEventInput is the shared write path for MCP chat_send and zqk feed steer.
type AppendEventInput struct {
	ProjectRoot string
	Message     string
	AgentID     string
	// PersonaRef is a kernel persona id (PER-*). Prefer this over inventing role enums.
	PersonaRef string
	// Role is optional and should be copied from the persona object when known
	// (persona.role field), not an ad-hoc CLI vocabulary.
	Role string
	// ToAgentID optionally addresses this event to a peer swarm seat (inbox routing).
	ToAgentID string
	SessionID string
	Sender    string
	EventType string
	// InReplyTo correlates peer_ack / delivery_receipt / kernel_ack to a parent event_id.
	InReplyTo string
	// EventID overrides generated id (tests). Empty → NewEventID().
	EventID string
	// SelfACK appends a kernel_ack row (feed write confirmation — NOT peer receipt).
	SelfACK    bool
	ACKMessage string
	// SkipEnabledCheck allows privileged callers to append even when lite enabled=false (tests / recovery).
	SkipEnabledCheck bool
	// EventEmitter optionally broadcasts EventTypeActionRequired to live MCP subscribers.
	EventEmitter EventEmitter
	// NonInterrupting marks steering guidance as non-interrupting to running processes.
	NonInterrupting bool
	// InFlightRePrime marks steering guidance to be incorporated into in-flight agent context.
	InFlightRePrime bool
	// FeedThreadID optionally correlates this event with a canonical bridge/feed thread.
	FeedThreadID string
	// DelegationID optionally attaches a signed delegation grant (DGR-...) authorizing this message.
	DelegationID string
	// InstructionClass optionally specifies the instruction class for delegation verification.
	InstructionClass string
	// Metadata optionally attaches structured vendor-neutral attributes to the event.
	Metadata map[string]any
}

// AppendEventResult describes a successful append.
type AppendEventResult struct {
	EventPath       string
	StartSize       int64
	Event           map[string]any
	ACK             map[string]any
	Enabled         bool
	DeliveryMode    string
	FeedID          string
	EventID         string
	NonInterrupting bool
	InFlightRePrime bool
	AwaitsCompleted []PeerAckAwait
}

// NewEventID returns a stable feed event id (AFE-<nano>-<hex>).
func NewEventID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		logging.LogSwallowedError(err)
	}
	return fmt.Sprintf("AFE-%d-%s", time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]))
}

func resolveAppendRoot(projectRoot string) (string, error) {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return "", errfmt.Errorf("failed to get working directory: %w", err)
		}
		root = cwd
	}
	if paths.IsAgentWorktreePath(root) {
		if seated := paths.LoadBrandSettingsProjectRoot(root); seated != "" && !paths.IsAgentWorktreePath(seated) {
			return seated, nil
		}
		return "", errfmt.Errorf("refusing to append event to unbonded agent worktree: %s", root)
	}
	return root, nil
}

func buildAppendEvent(
	in AppendEventInput,
	cfg datacell.AgentChatChannelConfig,
	msg, agentID, sender, eventID string,
	timestamp time.Time,
) map[string]any {
	event := map[string]any{
		JSONFieldTimestamp:        timestamp.Format(time.RFC3339),
		JSONFieldSender:           sender,
		JSONFieldAgentID:          agentID,
		objects.FieldKeySessionID: in.SessionID,
		JSONFieldMessage:          msg,
		JSONFieldEventID:          eventID,
	}
	optionalFields := []struct {
		key string
		val string
	}{
		{objects.FieldKeyPersonaRef, in.PersonaRef},
		{objects.FieldKeyRole, in.Role},
		{objects.FieldKeyEventType, in.EventType},
		{JSONFieldToAgentID, in.ToAgentID},
		{JSONFieldInReplyTo, in.InReplyTo},
		{objects.FieldKeyContractSchemaVersion, cfg.ContractSchemaVersion},
		{JSONFieldFeedID, cfg.FeedID},
		{JSONFieldFeedThreadID, in.FeedThreadID},
		{JSONFieldDelegationID, in.DelegationID},
		{JSONFieldInstructionClass, in.InstructionClass},
	}
	for _, field := range optionalFields {
		if trimmed := strings.TrimSpace(field.val); trimmed != "" {
			event[field.key] = trimmed
		}
	}
	if in.NonInterrupting {
		event[JSONFieldNonInterrupting] = true
	}
	if in.InFlightRePrime {
		event[JSONFieldInFlightRePrime] = true
	}
	if len(in.Metadata) > 0 {
		metaCopy := make(map[string]any, len(in.Metadata))
		for k, v := range in.Metadata {
			metaCopy[k] = v
		}
		event[JSONFieldMetadata] = metaCopy
	}
	return event
}

func writeAppendEventAndACK(
	eventPath string,
	in AppendEventInput,
	event map[string]any,
	msg, eventID string,
	timestamp time.Time,
) (map[string]any, error) {
	f, err := fileutil.OpenAppend(eventPath)
	if err != nil {
		return nil, errfmt.Errorf("failed to open chat events file: %w", err)
	}
	defer f.Close()

	b, err := json.Marshal(event)
	if err != nil {
		return nil, errfmt.Errorf("failed to marshal event: %w", err)
	}
	payload := append(b, '\n')

	var ack map[string]any
	if in.SelfACK {
		ackMsg := strings.TrimSpace(in.ACKMessage)
		if ackMsg == "" {
			ackMsg = "ZQK_KERNEL_ACK — message received by kernel. Processing: " + msg
		}
		ack = map[string]any{
			JSONFieldTimestamp:        timestamp.Add(time.Millisecond).Format(time.RFC3339Nano),
			JSONFieldSender:           FeedSenderChatResponder,
			JSONFieldAgentID:          FeedKernelAgentID,
			objects.FieldKeySessionID: in.SessionID,
			JSONFieldMessage:          ackMsg,
			JSONFieldEventID:          NewEventID(),
			JSONFieldInReplyTo:        eventID,
			objects.FieldKeyEventType: FeedEventTypeKernelAck,
		}
		ab, err := json.Marshal(ack)
		if err != nil {
			return nil, errfmt.Errorf("failed to marshal ack: %w", err)
		}
		payload = append(payload, append(ab, '\n')...)
	}
	if _, err := f.Write(payload); err != nil {
		return nil, errfmt.Errorf("failed to write event: %w", err)
	}
	return ack, nil
}

// AppendEvent appends one JSONL event (and optional kernel_ack) to the agent chat channel.
// Respects lite config enabled flag unless SkipEnabledCheck is set.
func AppendEvent(in AppendEventInput) (AppendEventResult, error) {
	msg := strings.TrimSpace(in.Message)
	if msg == "" {
		return AppendEventResult{}, errfmt.Errorf("missing required parameter: message")
	}
	root, err := resolveAppendRoot(in.ProjectRoot)
	if err != nil {
		return AppendEventResult{}, err
	}

	cfg, err := datacell.ReadAgentChatChannelConfig(root)
	if err != nil {
		return AppendEventResult{}, errfmt.Errorf("read agent chat channel config: %w", err)
	}
	if !in.SkipEnabledCheck && !cfg.Enabled {
		return AppendEventResult{}, errfmt.Errorf("agent chat feed disabled (enabled=false in agent_chat_channel lite file)")
	}
	if !in.SkipEnabledCheck && strings.TrimSpace(cfg.DeliveryMode) == datacell.DeliveryModeOff {
		return AppendEventResult{}, errfmt.Errorf("agent chat feed delivery_mode=off")
	}

	eventPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(root, cfg)
	if err := fileutil.EnsureDir(filepath.Dir(eventPath)); err != nil {
		return AppendEventResult{}, errfmt.Errorf("failed to create agent chat directory: %w", err)
	}

	var startSize int64
	if size, ok := fileutil.FileSize(eventPath); ok {
		startSize = size
	}

	agentID := strings.TrimSpace(in.AgentID)
	if agentID == "" {
		agentID = "unknown"
	}
	sender := strings.TrimSpace(in.Sender)
	if sender == "" {
		sender = FeedSenderIDEChat
	}
	eventID := strings.TrimSpace(in.EventID)
	if eventID == "" {
		eventID = NewEventID()
	}

	timestamp := time.Now().UTC()
	if strings.TrimSpace(in.DelegationID) != "" {
		if _, delErr := ValidateFeedDelegation(root, in.DelegationID, agentID, in.PersonaRef, effectiveFeedInstructionClass(in)); delErr != nil {
			return AppendEventResult{}, errfmt.Newf("verify delegation %s for feed append", in.DelegationID).Wrap(delErr)
		}
	}
	event := buildAppendEvent(in, cfg, msg, agentID, sender, eventID, timestamp)
	ack, err := writeAppendEventAndACK(eventPath, in, event, msg, eventID, timestamp)
	if err != nil {
		return AppendEventResult{}, err
	}

	if in.EventEmitter != nil {
		in.EventEmitter.Emit(map[string]any{
			objects.FieldKeyType:     "action.required",
			JSONFieldTimestamp:       timestamp.Format(time.RFC3339),
			JSONFieldMessage:         fmt.Sprintf("Feed event from %s: %s", agentID, msg),
			objects.FieldKeySeverity: "info",
			objects.FieldKeyPriority: "high",
			JSONFieldFields:          event,
		})
	}

	// Seat progress stamp: renew CAP seat hourglass when armed (absent = no-op).
	// Kernel/ack authors must not renew a human seat's window.
	if agentID != "" && agentID != "unknown" && agentID != FeedKernelAgentID && sender != FeedSenderChatResponder {
		if hbErr := agentclaim.RenewSeatHeartbeat(root, agentID); hbErr != nil {
			logging.LogSwallowedError(hbErr)
		}
	}

	return AppendEventResult{
		EventPath:       eventPath,
		StartSize:       startSize,
		Event:           event,
		ACK:             ack,
		Enabled:         cfg.Enabled,
		DeliveryMode:    cfg.DeliveryMode,
		FeedID:          cfg.FeedID,
		EventID:         eventID,
		NonInterrupting: in.NonInterrupting,
		InFlightRePrime: in.InFlightRePrime,
	}, nil
}

// AppendPeerAck records cognitive peer acknowledgment of a prior event.
// Directed steers (to_agent_id set) may only be peer_acked by that seat
// (or a documented alias). Cross-seat impersonation is denied.
func AppendPeerAck(projectRoot, agentID, personaRef, inReplyTo, summary string) (AppendEventResult, error) {
	return AppendPeerAckWithSession(projectRoot, agentID, personaRef, "", inReplyTo, summary)
}

// AppendPeerAckWithSession records a peer_ack stamped with the authoring zqk_session.
// provenance via session_id, not seat-name heuristics.
func AppendPeerAckWithSession(projectRoot, agentID, personaRef, sessionID, inReplyTo, summary string) (AppendEventResult, error) {
	msg := strings.TrimSpace(summary)
	if msg == "" {
		msg = "PEER_ACK — received " + strings.TrimSpace(inReplyTo)
	}
	if strings.TrimSpace(inReplyTo) == "" {
		return AppendEventResult{}, errfmt.Errorf("in_reply_to is required for peer_ack")
	}
	if err := AuthorizePeerAck(projectRoot, agentID, inReplyTo); err != nil {
		return AppendEventResult{}, err
	}
	lockPath := filepath.Join(projectRoot, paths.ProjectDataDir, "state", "peer_ack_append.lock")
	handle, lockErr := filelock.NewAutoCleanupStrategy().AcquireLock(lockPath, 30*time.Second)
	if lockErr != nil {
		return AppendEventResult{}, errfmt.Errorf("lock peer_ack append: %w", lockErr)
	}
	defer func() {
		if relErr := handle.Release(); relErr != nil {
			logging.LogSwallowedError(relErr)
		}
	}()
	// Idempotency (#1965): repeated peer_ack by the same seat for the same parent
	// returns the existing event_id without appending duplicate rows.
	existingID, exists, existErr := HasExistingPeerAck(projectRoot, agentID, inReplyTo)
	if existErr != nil {
		logging.LogSwallowedError(existErr)
	}
	if exists {
		cfg, cfgErr := datacell.ReadAgentChatChannelConfig(projectRoot)
		if cfgErr != nil {
			logging.LogSwallowedError(cfgErr)
		}
		eventPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(projectRoot, cfg)
		completed, compErr := CompletePeerAckAwaits(projectRoot, inReplyTo, agentID)
		if compErr != nil {
			logging.LogSwallowedError(compErr)
		}
		return AppendEventResult{
			EventPath:       eventPath,
			Enabled:         cfg.Enabled,
			DeliveryMode:    cfg.DeliveryMode,
			FeedID:          cfg.FeedID,
			EventID:         existingID,
			AwaitsCompleted: completed,
		}, nil
	}
	res, err := AppendEvent(AppendEventInput{
		ProjectRoot: projectRoot,
		Message:     msg,
		AgentID:     agentID,
		PersonaRef:  personaRef,
		SessionID:   strings.TrimSpace(sessionID),
		Sender:      FeedSenderPeerAck,
		EventType:   FeedEventTypePeerAck,
		InReplyTo:   inReplyTo,
		SelfACK:     false,
	})
	if err != nil {
		return res, err
	}
	// Seat-worker and HTTP/CLI all go through here. Completing here is the
	// hourglass close — POL-AGENT-ORCH-HOURGLASS-001. Do not leave this to
	// zqk feed ack alone (that path is unused by seat-worker).
	completed, cerr := CompletePeerAckAwaits(projectRoot, inReplyTo, agentID)
	res.AwaitsCompleted = completed
	if cerr != nil {
		return res, errfmt.Newf("peer_ack appended but await complete failed for %s", inReplyTo).Wrap(cerr)
	}
	return res, nil
}

// AppendDeliveryReceipt records transport delivery success for a prior event.
func AppendDeliveryReceipt(projectRoot, fromAgentID, inReplyTo, summary string) (AppendEventResult, error) {
	msg := strings.TrimSpace(summary)
	if msg == "" {
		msg = "DELIVERY_RECEIPT — wake/notify succeeded for " + strings.TrimSpace(inReplyTo)
	}
	if strings.TrimSpace(inReplyTo) == "" {
		return AppendEventResult{}, errfmt.Errorf("in_reply_to is required for delivery_receipt")
	}
	return AppendEvent(AppendEventInput{
		ProjectRoot:      projectRoot,
		Message:          msg,
		AgentID:          fromAgentID,
		Sender:           FeedSenderDelivery,
		EventType:        FeedEventTypeDeliveryReceipt,
		InReplyTo:        inReplyTo,
		SelfACK:          false,
		SkipEnabledCheck: false,
	})
}
