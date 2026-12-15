package bridge

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// ActionKind identifies the vendor-neutral semantic intent of an interactive callback action.
type ActionKind string

// ActionStatus identifies the outcome of routing an InteractiveAction.
type ActionStatus string

const (
	// ActionApprove approves a pending gated target.
	ActionApprove ActionKind = "approve"
	// ActionReject rejects a pending gated target.
	ActionReject ActionKind = "reject"
	// ActionCustom represents a vendor-neutral custom interactive callback action.
	ActionCustom ActionKind = "custom"

	// ActionStatusResolved indicates the action newly resolved the target decision.
	ActionStatusResolved ActionStatus = "resolved"
	// ActionStatusAlreadyResolved indicates an idempotent duplicate callback for an already-resolved decision.
	ActionStatusAlreadyResolved ActionStatus = "already_resolved"
	// ActionStatusRejected indicates the action failed validation, authorization, conflict, or handler checks.
	ActionStatusRejected ActionStatus = "rejected"
	// ActionStatusNotFound indicates the target approval ID does not exist or has expired.
	ActionStatusNotFound ActionStatus = "not_found"

	// DefaultActionIdempotencyCapacity bounds the in-memory interactive action idempotency cache.
	DefaultActionIdempotencyCapacity = 1024

	// MaxActionIDLength caps InteractiveAction.ActionID in bytes.
	MaxActionIDLength = 256
	// MaxApprovalIDLength caps InteractiveAction.ApprovalID in bytes.
	MaxApprovalIDLength = 256
	// MaxActionActorIDLength caps InteractiveAction.ActorID in bytes.
	MaxActionActorIDLength = 256

	actionCachePrefixID        = "act:"
	actionCachePrefixComposite = "apr:"
	actionCacheKeySeparator    = ":"

	msgActionResolvedPrefix   = "action "
	msgActionResolvedSuffix   = " resolved"
	msgActionAlreadyResolved  = "action already resolved (idempotent replay)"
	msgActionConflict         = "conflicting decision for already-resolved approval"
	msgActionNotFound         = "approval target not found or expired"
	msgActionCustomResolved   = "custom action resolved"
	errMsgActionRouterNil     = "action router is nil"
	errMsgActionChannelEmpty  = "missing channel"
	errMsgActionIDEmpty       = "missing action_id"
	errMsgActionIDTooLong     = "action_id exceeds maximum length %d"
	errMsgApprovalIDEmpty     = "missing approval_id"
	errMsgApprovalIDTooLong   = "approval_id exceeds maximum length %d"
	errMsgActorIDEmpty        = "missing actor_id"
	errMsgActorIDTooLong      = "actor_id exceeds maximum length %d"
	errMsgActionControlChar   = "action field contains forbidden control character"
	errFmtActionUnknownKind   = "unsupported action decision %q"
	errFmtActorNotAuthorized  = "actor %q on channel %q is not authorized for action %q"
	errMsgNoApproversConfig   = "no authorized actors configured (fail closed)"
	errFmtApprovalNotFound    = "approval %q not found or expired"
	errFmtActionConflict      = "approval %q already resolved as %q; cannot apply %q"
	errMsgParserChannelEmpty  = "parser channel cannot be empty"
	errMsgParserNil           = "action parser cannot be nil"
	errMsgRawPayloadEmpty     = "interactive action payload is empty"
	errFmtRawPayloadTooLarge  = "interactive action payload length %d exceeds limit %d"
	errFmtParserNotRegistered = "no interactive action parser registered for channel %q"
	errMsgParseFailed         = "failed to parse interactive action payload"
)

var (
	// ErrInvalidAction indicates a malformed, empty, oversized, or unsupported interactive action payload.
	ErrInvalidAction = errfmt.Errorf("bridge action: invalid interactive action")
	// ErrUnauthorizedActionActor indicates the actor is not allowlisted to execute the interactive action.
	ErrUnauthorizedActionActor = errfmt.Errorf("bridge action: actor is not authorized")
	// ErrActionApprovalNotFound indicates the referenced approval ID is unknown or expired.
	ErrActionApprovalNotFound = errfmt.Errorf("bridge action: approval target not found or expired")
	// ErrActionConflict indicates a conflicting decision was submitted for an already-resolved approval.
	ErrActionConflict = errfmt.Errorf("bridge action: conflicting decision for already-resolved approval")
)

// IsValid reports whether the ActionKind is a supported vendor-neutral action kind.
func (k ActionKind) IsValid() bool {
	switch k {
	case ActionApprove, ActionReject, ActionCustom:
		return true
	default:
		return false
	}
}

func (k ActionKind) toCommandName() (CommandName, bool) {
	switch k {
	case ActionApprove:
		return CommandApprove, true
	case ActionReject:
		return CommandReject, true
	default:
		return "", false
	}
}

func commandToActionKind(cmd CommandName) (ActionKind, bool) {
	switch cmd {
	case CommandApprove:
		return ActionApprove, true
	case CommandReject:
		return ActionReject, true
	default:
		return "", false
	}
}

// InteractiveAction is the vendor-neutral representation of a chat button/card callback.
type InteractiveAction struct {
	Channel    Channel           `json:"channel"`
	ActionID   string            `json:"action_id"`
	ApprovalID string            `json:"approval_id"`
	Decision   ActionKind        `json:"decision"`
	ActorID    string            `json:"actor_id"`
	TriggerID  string            `json:"trigger_id,omitempty"`
	MessageRef string            `json:"message_ref,omitempty"`
	ThreadID   string            `json:"thread_id,omitempty"`
	ReceivedAt time.Time         `json:"received_at,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
}

// ActionResult captures the deterministic outcome of routing an InteractiveAction.
type ActionResult struct {
	Status           ActionStatus `json:"status"`
	ApprovalID       string       `json:"approval_id,omitempty"`
	Decision         ActionKind   `json:"decision,omitempty"`
	IdempotentReplay bool         `json:"idempotent_replay"`
	Message          string       `json:"message,omitempty"`
	UpdatedAt        time.Time    `json:"updated_at,omitempty"`
}

// ActionEvent is an immutable event emitted to an optional ActionEventSink on every routed action.
type ActionEvent struct {
	Timestamp time.Time         `json:"timestamp"`
	Action    InteractiveAction `json:"action"`
	Result    ActionResult      `json:"result"`
	Error     string            `json:"error,omitempty"`
}

// ActionParser parses and verifies a vendor-specific interactive callback payload into an InteractiveAction.
type ActionParser interface {
	ParseAction(ctx context.Context, headers map[string]string, body []byte) (InteractiveAction, error)
}

// ActionEventSink receives immutable events emitted by ActionRouter for feed or audit integration.
type ActionEventSink func(ctx context.Context, event ActionEvent)

// ApprovalLookupFunc verifies that an approval ID exists and has not expired before state mutation.
type ApprovalLookupFunc func(ctx context.Context, approvalID string) error

// ActionResolveFunc executes the domain side effect for a validated, authorized InteractiveAction.
type ActionResolveFunc func(ctx context.Context, action InteractiveAction) (string, error)

// ActionRouterConfig configures a thread-safe, fail-closed ActionRouter.
type ActionRouterConfig struct {
	Gate                *ApprovalGate
	ActorAllowlist      map[Channel][]string
	GlobalActors        []string
	ApprovalLookup      ApprovalLookupFunc
	OnResolve           ActionResolveFunc
	EventSink           ActionEventSink
	Parsers             map[Channel]ActionParser
	IdempotencyCapacity int
	Now                 func() time.Time
}

type cachedActionDecision struct {
	approvalID string
	decision   ActionKind
	message    string
	updatedAt  time.Time
}

// ActionRouter validates, authorizes, deduplicates, and routes vendor-neutral InteractiveActions.
type ActionRouter struct {
	gate            *ApprovalGate
	actorsByChannel map[Channel]map[string]struct{}
	globalActors    map[string]struct{}
	actorRestricted bool
	approvalLookup  ApprovalLookupFunc
	onResolve       ActionResolveFunc
	eventSink       ActionEventSink
	now             func() time.Time

	mu           sync.RWMutex
	parsers      map[Channel]ActionParser
	maxCacheSize int
	cache        map[string]cachedActionDecision
	cacheOrder   []string
}

// LookupDecision returns the recorded decision for targetID if present in the ApprovalGate.
func (g *ApprovalGate) LookupDecision(targetID string) (ApprovalDecisionRecord, bool) {
	if g == nil {
		return ApprovalDecisionRecord{}, false
	}
	key := strings.TrimSpace(targetID)
	if key == "" {
		return ApprovalDecisionRecord{}, false
	}
	g.mu.RLock()
	rec, ok := g.decisions[key]
	g.mu.RUnlock()
	return rec, ok
}

func (g *ApprovalGate) hasApprovers() bool {
	if g == nil {
		return false
	}
	g.mu.RLock()
	has := len(g.approversByChannel) > 0 || len(g.globalApprovers) > 0
	g.mu.RUnlock()
	return has
}

// NewActionRouter constructs a thread-safe, fail-closed ActionRouter with bounded idempotency tracking.
func NewActionRouter(cfg ActionRouterConfig) *ActionRouter {
	gate := cfg.Gate
	if gate == nil {
		gate = NewApprovalGate(CommandAuthPolicy{}, DefaultMaxTrackedDecisions)
	}
	capSize := cfg.IdempotencyCapacity
	if capSize <= 0 {
		capSize = DefaultActionIdempotencyCapacity
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	actorsByCh := buildChannelAllowSet(cfg.ActorAllowlist)
	globalActors := buildGlobalAllowSet(cfg.GlobalActors)
	actorRestricted := len(cfg.ActorAllowlist) > 0 || len(cfg.GlobalActors) > 0

	parsers := make(map[Channel]ActionParser, len(cfg.Parsers))
	for rawCh, p := range cfg.Parsers {
		ch := normalizeChannel(rawCh)
		if ch != "" && p != nil {
			parsers[ch] = p
		}
	}

	return &ActionRouter{
		gate:            gate,
		actorsByChannel: actorsByCh,
		globalActors:    globalActors,
		actorRestricted: actorRestricted,
		approvalLookup:  cfg.ApprovalLookup,
		onResolve:       cfg.OnResolve,
		eventSink:       cfg.EventSink,
		now:             nowFn,
		parsers:         parsers,
		maxCacheSize:    capSize,
		cache:           make(map[string]cachedActionDecision),
		cacheOrder:      make([]string, 0, capSize),
	}
}

// RegisterParser registers a channel-specific ActionParser on the router.
func (r *ActionRouter) RegisterParser(channel Channel, parser ActionParser) error {
	if r == nil {
		return errfmt.Newf(errMsgActionRouterNil).Wrap(ErrInvalidAction)
	}
	ch := normalizeChannel(channel)
	if ch == "" {
		return errfmt.Newf(errMsgParserChannelEmpty).Wrap(ErrInvalidAction)
	}
	if parser == nil {
		return errfmt.Newf(errMsgParserNil).Wrap(ErrInvalidAction)
	}
	r.mu.Lock()
	r.parsers[ch] = parser
	r.mu.Unlock()
	return nil
}

// IdempotencyCacheLen returns the number of keys currently retained in the bounded idempotency cache.
func (r *ActionRouter) IdempotencyCacheLen() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	n := len(r.cache)
	r.mu.RUnlock()
	return n
}

func (r *ActionRouter) preflightCheck(ctx context.Context) (time.Time, ActionResult, error) {
	now := time.Now().UTC()
	if r == nil {
		err := errfmt.Newf(errMsgActionRouterNil).Wrap(ErrInvalidAction)
		return now, ActionResult{Status: ActionStatusRejected, UpdatedAt: now}, err
	}
	now = r.now().UTC()
	if ctx != nil && ctx.Err() != nil {
		return now, ActionResult{Status: ActionStatusRejected, UpdatedAt: now}, ctx.Err()
	}
	return now, ActionResult{}, nil
}

// RouteRaw parses a vendor-specific callback payload via the registered ActionParser and routes it.
// Forged signatures, oversized payloads, or malformed payloads fail closed without mutating ApprovalGate.
func (r *ActionRouter) RouteRaw(ctx context.Context, channel Channel, headers map[string]string, body []byte) (ActionResult, error) {
	now, failRes, preErr := r.preflightCheck(ctx)
	if preErr != nil {
		return failRes, preErr
	}
	ch := normalizeChannel(channel)
	if ch == "" {
		err := errfmt.Newf(errMsgActionChannelEmpty).Wrap(ErrInvalidAction)
		res := ActionResult{Status: ActionStatusRejected, UpdatedAt: now}
		r.emitEvent(ctx, InteractiveAction{}, res, err)
		return res, err
	}
	if len(body) == 0 {
		err := errfmt.Newf(errMsgRawPayloadEmpty).Wrap(ErrInvalidAction)
		res := ActionResult{Status: ActionStatusRejected, UpdatedAt: now}
		r.emitEvent(ctx, InteractiveAction{Channel: ch}, res, err)
		return res, err
	}
	if len(body) > maxBridgePayloadBytes {
		err := errfmt.Newf(errFmtRawPayloadTooLarge, len(body), maxBridgePayloadBytes).Wrap(ErrInvalidAction)
		res := ActionResult{Status: ActionStatusRejected, UpdatedAt: now}
		r.emitEvent(ctx, InteractiveAction{Channel: ch}, res, err)
		return res, err
	}

	r.mu.RLock()
	parser := r.parsers[ch]
	r.mu.RUnlock()
	if parser == nil {
		err := errfmt.Newf(errFmtParserNotRegistered, ch).Wrap(ErrInvalidAction)
		res := ActionResult{Status: ActionStatusRejected, UpdatedAt: now}
		r.emitEvent(ctx, InteractiveAction{Channel: ch}, res, err)
		return res, err
	}

	action, parseErr := parser.ParseAction(ctx, headers, body)
	if parseErr != nil {
		res := ActionResult{Status: ActionStatusRejected, Message: errMsgParseFailed, UpdatedAt: now}
		r.emitEvent(ctx, InteractiveAction{Channel: ch}, res, parseErr)
		return res, parseErr
	}
	if normalizeChannel(action.Channel) == "" {
		action.Channel = ch
	}
	return r.Route(ctx, action)
}

// Route validates, authorizes, deduplicates, and executes a vendor-neutral InteractiveAction.
func (r *ActionRouter) Route(ctx context.Context, action InteractiveAction) (ActionResult, error) {
	now, failRes, preErr := r.preflightCheck(ctx)
	if preErr != nil {
		return failRes, preErr
	}

	norm, valErr := normalizeAndValidateAction(action)
	if valErr != nil {
		res := ActionResult{
			Status:     ActionStatusRejected,
			ApprovalID: strings.TrimSpace(action.ApprovalID),
			Decision:   action.Decision,
			UpdatedAt:  now,
		}
		r.emitEvent(ctx, norm, res, valErr)
		return res, valErr
	}

	normActor := NormalizeSenderID(norm.Channel, norm.ActorID)
	if authErr := r.authorizeActor(norm, normActor); authErr != nil {
		res := ActionResult{
			Status:     ActionStatusRejected,
			ApprovalID: norm.ApprovalID,
			Decision:   norm.Decision,
			UpdatedAt:  now,
		}
		r.emitEvent(ctx, norm, res, authErr)
		return res, authErr
	}

	actionKey, compositeKey := buildActionCacheKeys(norm.ActionID, norm.ApprovalID, normActor)
	if cached, found := r.lookupCache(actionKey, compositeKey); found {
		return r.handleCachedDecision(ctx, norm, cached, now)
	}

	cmdName, isApprovalDecision := norm.Decision.toCommandName()
	if isApprovalDecision {
		return r.routeApprovalDecision(ctx, norm, cmdName, actionKey, compositeKey, now)
	}
	return r.routeCustomAction(ctx, norm, actionKey, compositeKey, now)
}

func (r *ActionRouter) verifyApprovalExists(ctx context.Context, norm InteractiveAction, now time.Time) (ActionResult, error) {
	if r.approvalLookup == nil || norm.ApprovalID == "" {
		return ActionResult{}, nil
	}
	if lookupErr := r.approvalLookup(ctx, norm.ApprovalID); lookupErr != nil {
		err := lookupErr
		if !errors.Is(err, ErrActionApprovalNotFound) {
			err = errfmt.Newf(errFmtApprovalNotFound, norm.ApprovalID).Wrap(ErrActionApprovalNotFound)
		}
		res := ActionResult{
			Status:     ActionStatusNotFound,
			ApprovalID: norm.ApprovalID,
			Decision:   norm.Decision,
			Message:    msgActionNotFound,
			UpdatedAt:  now,
		}
		r.emitEvent(ctx, norm, res, err)
		return res, err
	}
	return ActionResult{}, nil
}

func (r *ActionRouter) routeApprovalDecision(
	ctx context.Context,
	norm InteractiveAction,
	cmdName CommandName,
	actionKey string,
	compositeKey string,
	now time.Time,
) (ActionResult, error) {
	if existing, ok := r.gate.LookupDecision(norm.ApprovalID); ok {
		return r.handleExistingGateDecision(ctx, norm, existing, actionKey, compositeKey, now)
	}

	if res, lookupErr := r.verifyApprovalExists(ctx, norm, now); lookupErr != nil {
		return res, lookupErr
	}

	parsedCmd := ParsedCommand{
		Name:       cmdName,
		TargetID:   norm.ApprovalID,
		Privileged: true,
	}
	cmdReq := CommandRequest{
		Channel:    norm.Channel,
		ExternalID: norm.ActionID,
		ThreadID:   norm.ThreadID,
		SenderID:   norm.ActorID,
		Verified:   true,
		ReceivedAt: norm.ReceivedAt,
	}

	if recordErr := r.gate.RecordDecision(parsedCmd, cmdReq); recordErr != nil {
		if errors.Is(recordErr, ErrCommandReplay) {
			if existing, ok := r.gate.LookupDecision(norm.ApprovalID); ok {
				return r.handleExistingGateDecision(ctx, norm, existing, actionKey, compositeKey, now)
			}
		}
		res := ActionResult{
			Status:     ActionStatusRejected,
			ApprovalID: norm.ApprovalID,
			Decision:   norm.Decision,
			UpdatedAt:  now,
		}
		r.emitEvent(ctx, norm, res, recordErr)
		return res, recordErr
	}

	msg := msgActionResolvedPrefix + string(norm.Decision) + msgActionResolvedSuffix
	return r.executeAndCacheResolution(ctx, norm, actionKey, compositeKey, msg, true, now)
}

func (r *ActionRouter) routeCustomAction(
	ctx context.Context,
	norm InteractiveAction,
	actionKey string,
	compositeKey string,
	now time.Time,
) (ActionResult, error) {
	if res, lookupErr := r.verifyApprovalExists(ctx, norm, now); lookupErr != nil {
		return res, lookupErr
	}
	return r.executeAndCacheResolution(ctx, norm, actionKey, compositeKey, msgActionCustomResolved, false, now)
}

func (r *ActionRouter) executeAndCacheResolution(
	ctx context.Context,
	norm InteractiveAction,
	actionKey string,
	compositeKey string,
	defaultMsg string,
	rollbackOnErr bool,
	now time.Time,
) (ActionResult, error) {
	msg := defaultMsg
	if r.onResolve != nil {
		customMsg, execErr := r.onResolve(ctx, norm)
		if execErr != nil {
			if rollbackOnErr {
				r.gate.ReleaseDecision(norm.ApprovalID)
			}
			status := ActionStatusRejected
			if errors.Is(execErr, ErrActionApprovalNotFound) {
				status = ActionStatusNotFound
			}
			res := ActionResult{
				Status:     status,
				ApprovalID: norm.ApprovalID,
				Decision:   norm.Decision,
				UpdatedAt:  now,
			}
			r.emitEvent(ctx, norm, res, execErr)
			return res, execErr
		}
		if trimmed := strings.TrimSpace(customMsg); trimmed != "" {
			msg = trimmed
		}
	}

	r.storeCache(actionKey, compositeKey, cachedActionDecision{
		approvalID: norm.ApprovalID,
		decision:   norm.Decision,
		message:    msg,
		updatedAt:  now,
	})

	res := ActionResult{
		Status:           ActionStatusResolved,
		ApprovalID:       norm.ApprovalID,
		Decision:         norm.Decision,
		IdempotentReplay: false,
		Message:          msg,
		UpdatedAt:        now,
	}
	r.emitEvent(ctx, norm, res, nil)
	return res, nil
}

func (r *ActionRouter) handleCachedDecision(
	ctx context.Context,
	norm InteractiveAction,
	cached cachedActionDecision,
	now time.Time,
) (ActionResult, error) {
	if cached.decision == norm.Decision {
		res := ActionResult{
			Status:           ActionStatusAlreadyResolved,
			ApprovalID:       norm.ApprovalID,
			Decision:         cached.decision,
			IdempotentReplay: true,
			Message:          msgActionAlreadyResolved,
			UpdatedAt:        cached.updatedAt,
		}
		r.emitEvent(ctx, norm, res, nil)
		return res, nil
	}
	err := errfmt.Newf(errFmtActionConflict, norm.ApprovalID, cached.decision, norm.Decision).Wrap(ErrActionConflict)
	res := ActionResult{
		Status:           ActionStatusRejected,
		ApprovalID:       norm.ApprovalID,
		Decision:         cached.decision,
		IdempotentReplay: false,
		Message:          msgActionConflict,
		UpdatedAt:        now,
	}
	r.emitEvent(ctx, norm, res, err)
	return res, err
}

func (r *ActionRouter) handleExistingGateDecision(
	ctx context.Context,
	norm InteractiveAction,
	existing ApprovalDecisionRecord,
	actionKey string,
	compositeKey string,
	now time.Time,
) (ActionResult, error) {
	existingKind, ok := commandToActionKind(existing.Command)
	if ok && existingKind == norm.Decision {
		r.storeCache(actionKey, compositeKey, cachedActionDecision{
			approvalID: norm.ApprovalID,
			decision:   existingKind,
			message:    msgActionAlreadyResolved,
			updatedAt:  existing.RecordedAt,
		})
		res := ActionResult{
			Status:           ActionStatusAlreadyResolved,
			ApprovalID:       norm.ApprovalID,
			Decision:         existingKind,
			IdempotentReplay: true,
			Message:          msgActionAlreadyResolved,
			UpdatedAt:        existing.RecordedAt,
		}
		r.emitEvent(ctx, norm, res, nil)
		return res, nil
	}

	err := errfmt.Newf(errFmtActionConflict, norm.ApprovalID, existingKind, norm.Decision).Wrap(ErrActionConflict)
	res := ActionResult{
		Status:           ActionStatusRejected,
		ApprovalID:       norm.ApprovalID,
		Decision:         existingKind,
		IdempotentReplay: false,
		Message:          msgActionConflict,
		UpdatedAt:        now,
	}
	r.emitEvent(ctx, norm, res, err)
	return res, err
}

func (r *ActionRouter) authorizeActor(action InteractiveAction, normActor string) error {
	if normActor == "" || strings.Contains(action.ActorID, wildcardToken) {
		return errfmt.Newf(errFmtActorNotAuthorized, action.ActorID, action.Channel, action.Decision).Wrap(ErrUnauthorizedActionActor)
	}

	gateHasApprovers := r.gate.hasApprovers()
	if !r.actorRestricted && !gateHasApprovers {
		return errfmt.Newf(errMsgNoApproversConfig).Wrap(ErrUnauthorizedActionActor)
	}

	if r.actorRestricted {
		if !matchSender(action.Channel, normActor, r.actorsByChannel, r.globalActors) {
			return errfmt.Newf(errFmtActorNotAuthorized, action.ActorID, action.Channel, action.Decision).Wrap(ErrUnauthorizedActionActor)
		}
	}

	if gateHasApprovers {
		cmdName, ok := action.Decision.toCommandName()
		if !ok {
			cmdName = CommandApprove
		}
		cmdReq := CommandRequest{
			Channel:  action.Channel,
			SenderID: action.ActorID,
			Verified: true,
		}
		parsedCmd := ParsedCommand{
			Name:       cmdName,
			TargetID:   action.ApprovalID,
			Privileged: true,
		}
		if err := r.gate.Authorize(cmdReq, parsedCmd); err != nil {
			return errfmt.Newf(errFmtActorNotAuthorized, action.ActorID, action.Channel, action.Decision).Wrap(ErrUnauthorizedActionActor)
		}
	}

	return nil
}

func normalizeAndValidateAction(action InteractiveAction) (InteractiveAction, error) {
	ch := normalizeChannel(action.Channel)
	actionID := strings.TrimSpace(action.ActionID)
	approvalID := strings.TrimSpace(action.ApprovalID)
	actorID := strings.TrimSpace(action.ActorID)
	triggerID := strings.TrimSpace(action.TriggerID)
	messageRef := strings.TrimSpace(action.MessageRef)
	threadID := strings.TrimSpace(action.ThreadID)
	decision := ActionKind(strings.ToLower(strings.TrimSpace(string(action.Decision))))

	norm := InteractiveAction{
		Channel:    ch,
		ActionID:   actionID,
		ApprovalID: approvalID,
		Decision:   decision,
		ActorID:    actorID,
		TriggerID:  triggerID,
		MessageRef: messageRef,
		ThreadID:   threadID,
		ReceivedAt: action.ReceivedAt,
		Metadata:   maps.Clone(action.Metadata),
	}

	if ch == "" {
		return norm, errfmt.Newf(errMsgActionChannelEmpty).Wrap(ErrInvalidAction)
	}
	if actionID == "" {
		return norm, errfmt.Newf(errMsgActionIDEmpty).Wrap(ErrInvalidAction)
	}
	if len(actionID) > MaxActionIDLength {
		return norm, errfmt.Newf(errMsgActionIDTooLong, MaxActionIDLength).Wrap(ErrInvalidAction)
	}
	if !decision.IsValid() {
		return norm, errfmt.Newf(errFmtActionUnknownKind, action.Decision).Wrap(ErrInvalidAction)
	}
	if (decision == ActionApprove || decision == ActionReject) && approvalID == "" {
		return norm, errfmt.Newf(errMsgApprovalIDEmpty).Wrap(ErrInvalidAction)
	}
	if len(approvalID) > MaxApprovalIDLength {
		return norm, errfmt.Newf(errMsgApprovalIDTooLong, MaxApprovalIDLength).Wrap(ErrInvalidAction)
	}
	if actorID == "" {
		return norm, errfmt.Newf(errMsgActorIDEmpty).Wrap(ErrInvalidAction)
	}
	if len(actorID) > MaxActionActorIDLength {
		return norm, errfmt.Newf(errMsgActorIDTooLong, MaxActionActorIDLength).Wrap(ErrInvalidAction)
	}

	if containsControlChar(actionID) ||
		containsControlChar(approvalID) ||
		containsControlChar(actorID) ||
		containsControlChar(triggerID) ||
		containsControlChar(messageRef) ||
		containsControlChar(threadID) {
		return norm, errfmt.Newf(errMsgActionControlChar).Wrap(ErrInvalidAction)
	}

	return norm, nil
}

func buildActionCacheKeys(actionID, approvalID, normActor string) (string, string) {
	actionKey := ""
	if actionID != "" {
		actionKey = actionCachePrefixID + actionID
	}
	compositeKey := ""
	if approvalID != "" && normActor != "" {
		compositeKey = actionCachePrefixComposite + approvalID + actionCacheKeySeparator + normActor
	}
	return actionKey, compositeKey
}

func (r *ActionRouter) lookupCache(actionKey, compositeKey string) (cachedActionDecision, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if actionKey != "" {
		if entry, ok := r.cache[actionKey]; ok {
			return entry, true
		}
	}
	if compositeKey != "" {
		if entry, ok := r.cache[compositeKey]; ok {
			return entry, true
		}
	}
	return cachedActionDecision{}, false
}

func (r *ActionRouter) storeCache(actionKey, compositeKey string, entry cachedActionDecision) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if actionKey != "" {
		r.putCacheLocked(actionKey, entry)
	}
	if compositeKey != "" {
		r.putCacheLocked(compositeKey, entry)
	}
}

func (r *ActionRouter) putCacheLocked(key string, entry cachedActionDecision) {
	if _, exists := r.cache[key]; exists {
		r.cache[key] = entry
		return
	}
	if len(r.cacheOrder) >= r.maxCacheSize {
		evicted := r.cacheOrder[0]
		delete(r.cache, evicted)
		copy(r.cacheOrder, r.cacheOrder[1:])
		r.cacheOrder[len(r.cacheOrder)-1] = key
	} else {
		r.cacheOrder = append(r.cacheOrder, key)
	}
	r.cache[key] = entry
}

func (r *ActionRouter) emitEvent(ctx context.Context, action InteractiveAction, res ActionResult, cause error) {
	if r.eventSink == nil {
		return
	}
	errMsg := ""
	if cause != nil {
		errMsg = cause.Error()
	}
	r.eventSink(ctx, ActionEvent{
		Timestamp: r.now().UTC(),
		Action:    action,
		Result:    res,
		Error:     errMsg,
	})
}
