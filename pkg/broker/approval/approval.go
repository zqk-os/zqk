// Package approval bridges PrivilegedBroker capability grant requests into the
// vendor-neutral omnichannel ApprovalGate and ActionRouter with fail-closed
// authorization, cryptographic callback verification, TTL expiry, single-resolution
// replay protection, and zero credential exposure.
package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/broker"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
)

// ApprovalStatus represents the lifecycle state of a pending capability grant request.
type ApprovalStatus string

const (
	// StatusPending indicates the capability grant request is awaiting human decision.
	StatusPending ApprovalStatus = "pending"
	// StatusApproved indicates the request was approved and a signed CapabilityGrant was minted.
	StatusApproved ApprovalStatus = "approved"
	// StatusRejected indicates the request was explicitly rejected by an authorized approver.
	StatusRejected ApprovalStatus = "rejected"
	// StatusExpired indicates the request TTL elapsed before a decision was recorded.
	StatusExpired ApprovalStatus = "expired"

	// DefaultApprovalTTL bounds how long a pending capability grant request remains actionable.
	DefaultApprovalTTL = 15 * time.Minute

	// ApprovalIDPrefix prefixes auto-generated capability approval request identifiers.
	ApprovalIDPrefix = "CAPREQ"

	// Audit decisions recorded in broker.AuditLog for approval lifecycle events.
	DecisionApprovalRequested          = "approval_requested"
	DecisionApprovalGranted            = "approval_granted"
	DecisionApprovalRejected           = "approval_rejected"
	DecisionApprovalExpired            = "approval_expired"
	DecisionApprovalDeniedUnauthorized = "approval_denied_unauthorized"
	DecisionApprovalDeniedForged       = "approval_denied_forged"
	DecisionApprovalDeniedReplay       = "approval_denied_replay"

	// CardActionID prefixes for vendor-neutral interactive approval cards.
	CardActionApproveOnce     = "approve_once"
	CardActionApproveUntil    = "approve_until"
	CardActionApproveStanding = "approve_standing"
	CardActionReject          = "reject"

	approvalIDRandBytes = 4
	emptyValue          = ""
	wildcardToken       = "*"
)

var (
	// ErrInvalidConfig indicates missing or invalid bridge configuration (fail-closed).
	ErrInvalidConfig = errfmt.Errorf("broker approval: invalid configuration")
	// ErrInvalidRequest indicates a malformed capability approval request.
	ErrInvalidRequest = errfmt.Errorf("broker approval: invalid grant request")
	// ErrCallbackVerificationFailed indicates cryptographic or webhook signature verification failed.
	ErrCallbackVerificationFailed = errfmt.Errorf("broker approval: callback signature verification failed")
	// ErrUnauthorizedApprover indicates the callback actor is not on the explicit approver allowlist.
	ErrUnauthorizedApprover = errfmt.Errorf("broker approval: actor is not an authorized approver")
	// ErrApprovalNotFound indicates the referenced approval request ID does not exist.
	ErrApprovalNotFound = errfmt.Errorf("broker approval: approval request not found")
	// ErrApprovalExpired indicates the approval request TTL elapsed before resolution.
	ErrApprovalExpired = errfmt.Errorf("broker approval: approval request expired")
	// ErrApprovalAlreadyResolved indicates a replay attempt against an already-resolved approval request.
	ErrApprovalAlreadyResolved = errfmt.Errorf("broker approval: approval request already resolved (replay rejected)")
)

// CallbackVerifier verifies the cryptographic authenticity of an inbound omnichannel callback.
// Returning a non-nil error rejects the callback fail-closed before any authorization or grant issuance.
type CallbackVerifier func(ctx context.Context, cb ApprovalCallback) error

// Config configures a fail-closed CapabilityApprovalBridge.
type Config struct {
	GrantStore                *guard.CapabilityGrantStore
	Signer                    *guard.CapabilityGrantSigner
	AuditLog                  *broker.AuditLog
	AllowedApprovers          []string
	AllowedApproversByChannel map[bridge.Channel][]string
	CallbackVerifier          CallbackVerifier
	DefaultTTL                time.Duration
	MaxTrackedDecisions       int
	SecretProvider            func() []string
	Now                       func() time.Time
}

// GrantRequest describes a capability grant awaiting human approval via any omnichannel adapter.
type GrantRequest struct {
	RequestID   string
	Capability  string
	Principal   string
	PersonaRef  string
	Role        string
	Lifetime    guard.CapabilityGrantLifetime
	ExpiresIn   time.Duration
	Constraints map[string]any
	Reason      string
	TTL         time.Duration
	Channel     bridge.Channel
	ThreadID    string
}

// PendingApproval tracks the immutable parameters and current lifecycle status of an approval request.
type PendingApproval struct {
	ID                  string                        `json:"id"`
	Capability          string                        `json:"capability"`
	Principal           string                        `json:"principal,omitempty"`
	PersonaRef          string                        `json:"persona_ref,omitempty"`
	Role                string                        `json:"role,omitempty"`
	Lifetime            guard.CapabilityGrantLifetime `json:"lifetime"`
	ExpiresIn           time.Duration                 `json:"expires_in,omitempty"`
	ConstraintsRedacted map[string]any                `json:"constraints_redacted,omitempty"`
	Reason              string                        `json:"reason"`
	Channel             bridge.Channel                `json:"channel,omitempty"`
	ThreadID            string                        `json:"thread_id,omitempty"`
	CreatedAt           time.Time                     `json:"created_at"`
	ExpiresAt           time.Time                     `json:"expires_at"`
	Status              ApprovalStatus                `json:"status"`
	ResolvedBy          string                        `json:"resolved_by,omitempty"`
	ResolvedChannel     bridge.Channel                `json:"resolved_channel,omitempty"`
	ResolvedAt          *time.Time                    `json:"resolved_at,omitempty"`
	GrantID             string                        `json:"grant_id,omitempty"`

	// rawConstraints holds the non-redacted operational constraints for grant issuance;
	// never serialized to JSON or exposed on interactive cards.
	rawConstraints map[string]any
}

// CardAction describes a single vendor-neutral button/action on an interactive approval card.
type CardAction struct {
	ID       string                        `json:"id"`
	Label    string                        `json:"label"`
	Decision bridge.ActionKind             `json:"decision"`
	Lifetime guard.CapabilityGrantLifetime `json:"lifetime,omitempty"`
}

// ApprovalCard is the vendor-neutral interactive approval payload delivered to any omnichannel
// adapter (Slack, Teams, Discord, SMS, Web Chat) with zero credential exposure.
type ApprovalCard struct {
	ApprovalID          string                        `json:"approval_id"`
	Title               string                        `json:"title"`
	Summary             string                        `json:"summary"`
	Capability          string                        `json:"capability"`
	Principal           string                        `json:"principal,omitempty"`
	PersonaRef          string                        `json:"persona_ref,omitempty"`
	Role                string                        `json:"role,omitempty"`
	DefaultLifetime     guard.CapabilityGrantLifetime `json:"default_lifetime"`
	ConstraintsRedacted map[string]any                `json:"constraints_redacted,omitempty"`
	ExpiresAt           time.Time                     `json:"expires_at"`
	Actions             []CardAction                  `json:"actions"`
}

// ApprovalCallback is a vendor-neutral inbound human decision callback from any chat/messaging channel.
type ApprovalCallback struct {
	ActionID   string
	ApprovalID string
	Channel    bridge.Channel
	ActorID    string
	Decision   bridge.ActionKind
	Lifetime   guard.CapabilityGrantLifetime
	ExpiresIn  time.Duration
	Reason     string
	Signature  string
	Headers    map[string]string
	RawPayload []byte
	ThreadID   string
}

// ApprovalResolution captures the deterministic outcome of processing an ApprovalCallback.
type ApprovalResolution struct {
	ApprovalID   string                 `json:"approval_id"`
	Status       ApprovalStatus         `json:"status"`
	Decision     bridge.ActionKind      `json:"decision"`
	ActionResult bridge.ActionResult    `json:"action_result"`
	Grant        *guard.CapabilityGrant `json:"grant,omitempty"`
	AuditEntry   broker.AuditEntry      `json:"audit_entry"`
	ResolvedBy   string                 `json:"resolved_by"`
	ResolvedAt   time.Time              `json:"resolved_at"`
}

// CapabilityApprovalBridge wires capability grant requests into bridge.ApprovalGate and
// bridge.ActionRouter with fail-closed verification, replay protection, and tamper-evident auditing.
type CapabilityApprovalBridge struct {
	grantStore     *guard.CapabilityGrantStore
	signer         *guard.CapabilityGrantSigner
	auditLog       *broker.AuditLog
	verifier       CallbackVerifier
	defaultTTL     time.Duration
	secretProvider func() []string
	now            func() time.Time

	gate   *bridge.ApprovalGate
	router *bridge.ActionRouter

	mu      sync.Mutex
	pending map[string]*PendingApproval
}

// NewCapabilityApprovalBridge constructs a fail-closed CapabilityApprovalBridge.
// Fails closed if any required dependency is nil or if no explicit approver allowlist is configured.
func NewCapabilityApprovalBridge(cfg Config) (*CapabilityApprovalBridge, error) {
	if cfg.GrantStore == nil {
		return nil, errfmt.Newf("capability grant store is required").Wrap(ErrInvalidConfig)
	}
	if cfg.Signer == nil {
		return nil, errfmt.Newf("capability grant signer is required").Wrap(ErrInvalidConfig)
	}
	if cfg.AuditLog == nil {
		return nil, errfmt.Newf("broker audit log is required").Wrap(ErrInvalidConfig)
	}
	if cfg.CallbackVerifier == nil {
		return nil, errfmt.Newf("callback verifier is required (fail closed)").Wrap(ErrInvalidConfig)
	}

	globalApprovers := sanitizeApprovers(cfg.AllowedApprovers)
	byChannel := sanitizeChannelApprovers(cfg.AllowedApproversByChannel)
	if len(globalApprovers) == 0 && len(byChannel) == 0 {
		return nil, errfmt.Newf("explicit non-empty approver allowlist is required (fail closed)").Wrap(ErrInvalidConfig)
	}

	defaultTTL := cfg.DefaultTTL
	if defaultTTL <= 0 {
		defaultTTL = DefaultApprovalTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	maxTracked := cfg.MaxTrackedDecisions
	if maxTracked <= 0 {
		maxTracked = bridge.DefaultMaxTrackedDecisions
	}

	gate := bridge.NewApprovalGate(bridge.CommandAuthPolicy{
		ApproverAllowlist: byChannel,
		GlobalApprovers:   globalApprovers,
	}, maxTracked)

	b := &CapabilityApprovalBridge{
		grantStore:     cfg.GrantStore,
		signer:         cfg.Signer,
		auditLog:       cfg.AuditLog,
		verifier:       cfg.CallbackVerifier,
		defaultTTL:     defaultTTL,
		secretProvider: cfg.SecretProvider,
		now:            nowFn,
		gate:           gate,
		pending:        make(map[string]*PendingApproval),
	}

	b.router = bridge.NewActionRouter(bridge.ActionRouterConfig{
		Gate:                gate,
		ActorAllowlist:      byChannel,
		GlobalActors:        globalApprovers,
		IdempotencyCapacity: maxTracked,
		Now:                 nowFn,
	})

	return b, nil
}

// ApprovalGate returns the underlying vendor-neutral bridge.ApprovalGate.
func (b *CapabilityApprovalBridge) ApprovalGate() *bridge.ApprovalGate {
	if b == nil {
		return nil
	}
	return b.gate
}

// ActionRouter returns the underlying vendor-neutral bridge.ActionRouter.
func (b *CapabilityApprovalBridge) ActionRouter() *bridge.ActionRouter {
	if b == nil {
		return nil
	}
	return b.router
}

// GetPending returns a cloned snapshot of the approval request if present.
func (b *CapabilityApprovalBridge) GetPending(approvalID string) (*PendingApproval, bool) {
	if b == nil {
		return nil, false
	}
	id := strings.TrimSpace(approvalID)
	if id == emptyValue {
		return nil, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.pending[id]
	if !ok {
		return nil, false
	}
	return clonePendingApproval(p), true
}

// SubmitRequest registers a pending capability grant request, scrubs any credential material
// from the reason and constraints before building the vendor-neutral ApprovalCard, and
// appends a tamper-evident audit record.
func (b *CapabilityApprovalBridge) SubmitRequest(ctx context.Context, req GrantRequest) (*PendingApproval, ApprovalCard, error) {
	if b == nil {
		return nil, ApprovalCard{}, errfmt.Newf("bridge is nil").Wrap(ErrInvalidConfig)
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ApprovalCard{}, ctx.Err()
	}

	capability := strings.TrimSpace(req.Capability)
	if capability == emptyValue || strings.ContainsAny(capability, " \t\r\n") {
		return nil, ApprovalCard{}, errfmt.Newf("valid non-blank capability is required").Wrap(ErrInvalidRequest)
	}
	principal := strings.TrimSpace(req.Principal)
	personaRef := strings.TrimSpace(req.PersonaRef)
	role := strings.TrimSpace(req.Role)
	if principal == emptyValue && personaRef == emptyValue && role == emptyValue {
		return nil, ApprovalCard{}, errfmt.Newf("at least one of principal, persona_ref, or role is required").Wrap(ErrInvalidRequest)
	}

	lifetime := req.Lifetime
	if lifetime == emptyValue {
		lifetime = guard.LifetimeOnce
	}
	if !lifetime.IsValid() {
		return nil, ApprovalCard{}, errfmt.Newf("invalid capability grant lifetime %q", lifetime).Wrap(ErrInvalidRequest)
	}
	if lifetime == guard.LifetimeUntil && req.ExpiresIn <= 0 {
		return nil, ApprovalCard{}, errfmt.Newf("lifetime %q requires positive expires_in duration", lifetime).Wrap(ErrInvalidRequest)
	}

	id := strings.TrimSpace(req.RequestID)
	if id == emptyValue {
		genID, err := generateApprovalID()
		if err != nil {
			return nil, ApprovalCard{}, err
		}
		id = genID
	}

	ttl := req.TTL
	if ttl <= 0 {
		ttl = b.defaultTTL
	}

	now := b.now().UTC()
	secrets := b.extraSecrets()
	redactedReason := broker.RedactCredentials(strings.TrimSpace(req.Reason), secrets)
	redactedConstraints := broker.RedactArguments(req.Constraints, secrets)
	rawConstraints := cloneConstraints(req.Constraints)

	pending := &PendingApproval{
		ID:                  id,
		Capability:          capability,
		Principal:           principal,
		PersonaRef:          personaRef,
		Role:                role,
		Lifetime:            lifetime,
		ExpiresIn:           req.ExpiresIn,
		ConstraintsRedacted: redactedConstraints,
		Reason:              redactedReason,
		Channel:             req.Channel,
		ThreadID:            strings.TrimSpace(req.ThreadID),
		CreatedAt:           now,
		ExpiresAt:           now.Add(ttl),
		Status:              StatusPending,
		rawConstraints:      rawConstraints,
	}

	b.mu.Lock()
	if _, exists := b.pending[id]; exists {
		b.mu.Unlock()
		return nil, ApprovalCard{}, errfmt.Newf("approval request %q already exists", id).Wrap(ErrInvalidRequest)
	}
	b.pending[id] = pending
	b.mu.Unlock()

	if _, auditErr := b.auditLog.Record(broker.AuditEntry{
		Timestamp:         now,
		RequestID:         id,
		Principal:         effectivePrincipal(principal, personaRef, role),
		PersonaRef:        personaRef,
		Role:              role,
		Capability:        capability,
		Operation:         "request_approval",
		Decision:          DecisionApprovalRequested,
		Reason:            redactedReason,
		ArgumentsRedacted: redactedConstraints,
	}); auditErr != nil {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
		return nil, ApprovalCard{}, errfmt.Newf("audit capability approval request %s", id).Wrap(auditErr)
	}

	card := buildApprovalCard(pending)
	return clonePendingApproval(pending), card, nil
}

// HandleCallback verifies cryptographic authenticity, enforces allowlisted approver RBAC
// through bridge.ActionRouter & bridge.ApprovalGate, checks TTL expiry and single-resolution
// replay protection, and either mints a signed CapabilityGrant or records a structured denial.
type pendingAuditMeta struct {
	capability string
	principal  string
	personaRef string
	role       string
}

func (b *CapabilityApprovalBridge) HandleCallback(ctx context.Context, cb ApprovalCallback) (*ApprovalResolution, error) {
	if b == nil {
		return nil, errfmt.Newf("bridge is nil").Wrap(ErrInvalidConfig)
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	now := b.now().UTC()
	approvalID := strings.TrimSpace(cb.ApprovalID)
	actorID := strings.TrimSpace(cb.ActorID)
	secrets := b.extraSecrets()

	// 1. Fail-closed cryptographic/webhook callback verification before any state mutation.
	if verifyErr := b.verifier(ctx, cb); verifyErr != nil {
		redactedErr := broker.RedactCredentials(verifyErr.Error(), secrets)
		b.recordAuditBestEffort(broker.AuditEntry{
			Timestamp:  now,
			RequestID:  nonEmptyOr(approvalID, "unknown-approval"),
			Principal:  nonEmptyOr(actorID, "unverified-actor"),
			Capability: b.lookupCapability(approvalID),
			Operation:  "approval_callback",
			Decision:   DecisionApprovalDeniedForged,
			Reason:     redactedErr,
		})
		return nil, errfmt.Newf("%s", redactedErr).Wrap(ErrCallbackVerificationFailed)
	}

	// 2. Validate decision kind (only approve/reject are actionable for capability grants).
	decision := bridge.ActionKind(strings.ToLower(strings.TrimSpace(string(cb.Decision))))
	if decision != bridge.ActionApprove && decision != bridge.ActionReject {
		return nil, errfmt.Newf("unsupported approval decision %q (must be approve or reject)", cb.Decision).Wrap(ErrInvalidRequest)
	}

	// 3. Look up pending approval and enforce TTL expiry & replay protection before routing.
	meta, err := b.preflightPendingApproval(approvalID, actorID, now, secrets)
	if err != nil {
		return nil, err
	}

	// 4. Route through vendor-neutral bridge.ActionRouter & bridge.ApprovalGate
	// for fail-closed approver allowlist authorization and atomic replay guard.
	ch := cb.Channel
	if ch == emptyValue {
		ch = bridge.ChannelGeneric
	}
	actionRes, err := b.routeCallbackAction(ctx, approvalID, cb, decision, ch, actorID, meta, now, secrets)
	if err != nil {
		return nil, err
	}

	// 5. Atomically claim and resolve the pending approval under mutex so concurrent
	// callbacks can never mint duplicate grants.
	return b.finalizeDecision(approvalID, cb, decision, ch, actorID, actionRes, now, secrets)
}

func (b *CapabilityApprovalBridge) preflightPendingApproval(
	approvalID, actorID string,
	now time.Time,
	secrets []string,
) (pendingAuditMeta, error) {
	b.mu.Lock()
	pending, exists := b.pending[approvalID]
	if !exists {
		b.mu.Unlock()
		return pendingAuditMeta{}, errfmt.Newf("approval %q not found", approvalID).Wrap(ErrApprovalNotFound)
	}
	meta := pendingAuditMeta{
		capability: pending.Capability,
		principal:  effectivePrincipal(pending.Principal, pending.PersonaRef, pending.Role),
		personaRef: pending.PersonaRef,
		role:       pending.Role,
	}
	if pending.Status == StatusPending && !now.Before(pending.ExpiresAt) {
		pending.Status = StatusExpired
		pending.ResolvedAt = &now
		expiresAt := pending.ExpiresAt
		b.mu.Unlock()

		b.recordAuditBestEffort(broker.AuditEntry{
			Timestamp:  now,
			RequestID:  approvalID,
			Principal:  meta.principal,
			PersonaRef: meta.personaRef,
			Role:       meta.role,
			Capability: meta.capability,
			Operation:  "approval_callback",
			Decision:   DecisionApprovalExpired,
			Reason:     fmt.Sprintf("approval request %s expired at %s", approvalID, expiresAt.Format(time.RFC3339)),
		})
		return pendingAuditMeta{}, errfmt.Newf("approval %q expired at %s", approvalID, expiresAt.Format(time.RFC3339)).Wrap(ErrApprovalExpired)
	}
	if pending.Status != StatusPending {
		prevStatus := pending.Status
		b.mu.Unlock()

		reason := fmt.Sprintf("replay rejected for approval %s (already %s) by actor %s", approvalID, prevStatus, actorID)
		b.recordAuditBestEffort(broker.AuditEntry{
			Timestamp:  now,
			RequestID:  approvalID,
			Principal:  meta.principal,
			PersonaRef: meta.personaRef,
			Role:       meta.role,
			Capability: meta.capability,
			Operation:  "approval_callback",
			Decision:   DecisionApprovalDeniedReplay,
			Reason:     broker.RedactCredentials(reason, secrets),
		})
		if prevStatus == StatusExpired {
			return pendingAuditMeta{}, errfmt.Newf("approval %q expired", approvalID).Wrap(ErrApprovalExpired)
		}
		return pendingAuditMeta{}, errfmt.Newf("approval %q already resolved as %s", approvalID, prevStatus).Wrap(ErrApprovalAlreadyResolved)
	}
	b.mu.Unlock()
	return meta, nil
}

func (b *CapabilityApprovalBridge) routeCallbackAction(
	ctx context.Context,
	approvalID string,
	cb ApprovalCallback,
	decision bridge.ActionKind,
	ch bridge.Channel,
	actorID string,
	meta pendingAuditMeta,
	now time.Time,
	secrets []string,
) (bridge.ActionResult, error) {
	actionID := strings.TrimSpace(cb.ActionID)
	if actionID == emptyValue {
		actionID = approvalID + ":" + string(decision) + ":" + actorID
	}

	actionRes, routeErr := b.router.Route(ctx, bridge.InteractiveAction{
		Channel:    ch,
		ActionID:   actionID,
		ApprovalID: approvalID,
		Decision:   decision,
		ActorID:    actorID,
		ThreadID:   strings.TrimSpace(cb.ThreadID),
		ReceivedAt: now,
	})
	if routeErr != nil {
		if errors.Is(routeErr, bridge.ErrUnauthorizedActionActor) {
			b.recordAuditBestEffort(broker.AuditEntry{
				Timestamp:  now,
				RequestID:  approvalID,
				Principal:  actorID,
				PersonaRef: meta.personaRef,
				Role:       meta.role,
				Capability: meta.capability,
				Operation:  "approval_callback",
				Decision:   DecisionApprovalDeniedUnauthorized,
				Reason:     broker.RedactCredentials(routeErr.Error(), secrets),
			})
			return bridge.ActionResult{}, errfmt.Newf("%s", routeErr.Error()).Wrap(ErrUnauthorizedApprover)
		}
		if errors.Is(routeErr, bridge.ErrActionConflict) {
			b.recordAuditBestEffort(broker.AuditEntry{
				Timestamp:  now,
				RequestID:  approvalID,
				Principal:  meta.principal,
				PersonaRef: meta.personaRef,
				Role:       meta.role,
				Capability: meta.capability,
				Operation:  "approval_callback",
				Decision:   DecisionApprovalDeniedReplay,
				Reason:     broker.RedactCredentials(routeErr.Error(), secrets),
			})
			return bridge.ActionResult{}, errfmt.Newf("%s", routeErr.Error()).Wrap(ErrApprovalAlreadyResolved)
		}
		return bridge.ActionResult{}, routeErr
	}

	// Fail closed on any idempotent replay detected by ActionRouter (concurrent or sequential).
	if actionRes.IdempotentReplay || actionRes.Status == bridge.ActionStatusAlreadyResolved {
		reason := fmt.Sprintf("replayed callback for approval %s by actor %s", approvalID, actorID)
		b.recordAuditBestEffort(broker.AuditEntry{
			Timestamp:  now,
			RequestID:  approvalID,
			Principal:  meta.principal,
			PersonaRef: meta.personaRef,
			Role:       meta.role,
			Capability: meta.capability,
			Operation:  "approval_callback",
			Decision:   DecisionApprovalDeniedReplay,
			Reason:     broker.RedactCredentials(reason, secrets),
		})
		return bridge.ActionResult{}, errfmt.Newf("approval %q already resolved", approvalID).Wrap(ErrApprovalAlreadyResolved)
	}
	return actionRes, nil
}

func (b *CapabilityApprovalBridge) finalizeDecision(
	approvalID string,
	cb ApprovalCallback,
	decision bridge.ActionKind,
	ch bridge.Channel,
	actorID string,
	actionRes bridge.ActionResult,
	now time.Time,
	secrets []string,
) (*ApprovalResolution, error) {
	b.mu.Lock()
	pending, err := b.claimPendingLocked(approvalID, now)
	if err != nil {
		b.mu.Unlock()
		return nil, err
	}

	if decision == bridge.ActionReject {
		return b.finalizeRejectionLocked(pending, approvalID, cb, decision, ch, actorID, actionRes, now, secrets)
	}
	return b.finalizeApprovalLocked(pending, approvalID, cb, decision, ch, actorID, actionRes, now, secrets)
}

func (b *CapabilityApprovalBridge) claimPendingLocked(approvalID string, now time.Time) (*PendingApproval, error) {
	pending, exists := b.pending[approvalID]
	if !exists {
		return nil, errfmt.Newf("approval %q not found", approvalID).Wrap(ErrApprovalNotFound)
	}
	if pending.Status != StatusPending {
		return nil, errfmt.Newf("approval %q already resolved as %s", approvalID, pending.Status).Wrap(ErrApprovalAlreadyResolved)
	}
	if !now.Before(pending.ExpiresAt) {
		pending.Status = StatusExpired
		pending.ResolvedAt = &now
		return nil, errfmt.Newf("approval %q expired at %s", approvalID, pending.ExpiresAt.Format(time.RFC3339)).Wrap(ErrApprovalExpired)
	}
	return pending, nil
}

func markPendingResolved(
	pending *PendingApproval,
	status ApprovalStatus,
	actorID string,
	ch bridge.Channel,
	now time.Time,
) *PendingApproval {
	pending.Status = status
	pending.ResolvedBy = actorID
	pending.ResolvedChannel = ch
	pending.ResolvedAt = &now
	return clonePendingApproval(pending)
}

func (b *CapabilityApprovalBridge) finalizeRejectionLocked(
	pending *PendingApproval,
	approvalID string,
	cb ApprovalCallback,
	decision bridge.ActionKind,
	ch bridge.Channel,
	actorID string,
	actionRes bridge.ActionResult,
	now time.Time,
	secrets []string,
) (*ApprovalResolution, error) {
	snapshot := markPendingResolved(pending, StatusRejected, actorID, ch, now)
	b.mu.Unlock()

	reason := broker.RedactCredentials(strings.TrimSpace(cb.Reason), secrets)
	if reason == emptyValue {
		reason = fmt.Sprintf("rejected by %s via %s", actorID, ch)
	}
	auditEntry, auditErr := b.auditLog.Record(broker.AuditEntry{
		Timestamp:         now,
		RequestID:         approvalID,
		Principal:         effectivePrincipal(snapshot.Principal, snapshot.PersonaRef, snapshot.Role),
		PersonaRef:        snapshot.PersonaRef,
		Role:              snapshot.Role,
		Capability:        snapshot.Capability,
		Operation:         "approval_reject",
		Decision:          DecisionApprovalRejected,
		Reason:            reason,
		ArgumentsRedacted: snapshot.ConstraintsRedacted,
	})
	if auditErr != nil {
		return nil, errfmt.Newf("audit capability rejection %s", approvalID).Wrap(auditErr)
	}
	return &ApprovalResolution{
		ApprovalID:   approvalID,
		Status:       StatusRejected,
		Decision:     decision,
		ActionResult: actionRes,
		AuditEntry:   auditEntry,
		ResolvedBy:   actorID,
		ResolvedAt:   now,
	}, nil
}

func (b *CapabilityApprovalBridge) finalizeApprovalLocked(
	pending *PendingApproval,
	approvalID string,
	cb ApprovalCallback,
	decision bridge.ActionKind,
	ch bridge.Channel,
	actorID string,
	actionRes bridge.ActionResult,
	now time.Time,
	secrets []string,
) (*ApprovalResolution, error) {
	effectiveLifetime, effectiveExpiresIn, err := resolveEffectiveLifetime(pending, cb)
	if err != nil {
		b.mu.Unlock()
		b.gate.ReleaseDecision(approvalID)
		return nil, err
	}

	grantReason := mergeGrantReason(pending.Reason, broker.RedactCredentials(strings.TrimSpace(cb.Reason), secrets))
	issueReq := guard.IssueCapabilityGrantRequest{
		Capability:  pending.Capability,
		Principal:   pending.Principal,
		PersonaRef:  pending.PersonaRef,
		Role:        pending.Role,
		Lifetime:    effectiveLifetime,
		ExpiresIn:   effectiveExpiresIn,
		Constraints: cloneConstraints(pending.rawConstraints),
		Reason:      grantReason,
		Now:         now,
	}

	grant, issueErr := b.grantStore.IssueCapabilityGrant(issueReq, b.signer)
	if issueErr != nil {
		b.mu.Unlock()
		b.gate.ReleaseDecision(approvalID)
		return nil, errfmt.Newf("issue signed capability grant for approval %s", approvalID).Wrap(issueErr)
	}

	pending.Lifetime = effectiveLifetime
	pending.GrantID = grant.ID
	snapshot := markPendingResolved(pending, StatusApproved, actorID, ch, now)
	b.mu.Unlock()

	auditEntry, auditErr := b.auditLog.Record(broker.AuditEntry{
		Timestamp:         now,
		RequestID:         approvalID,
		Principal:         effectivePrincipal(snapshot.Principal, snapshot.PersonaRef, snapshot.Role),
		PersonaRef:        snapshot.PersonaRef,
		Role:              snapshot.Role,
		Capability:        snapshot.Capability,
		Operation:         "approval_grant",
		GrantID:           grant.ID,
		Decision:          DecisionApprovalGranted,
		Reason:            fmt.Sprintf("approved by %s via %s (lifetime=%s)", actorID, ch, effectiveLifetime),
		ArgumentsRedacted: snapshot.ConstraintsRedacted,
	})
	if auditErr != nil {
		return nil, errfmt.Newf("audit capability grant issuance %s", grant.ID).Wrap(auditErr)
	}

	return &ApprovalResolution{
		ApprovalID:   approvalID,
		Status:       StatusApproved,
		Decision:     decision,
		ActionResult: actionRes,
		Grant:        grant,
		AuditEntry:   auditEntry,
		ResolvedBy:   actorID,
		ResolvedAt:   now,
	}, nil
}

func resolveEffectiveLifetime(pending *PendingApproval, cb ApprovalCallback) (guard.CapabilityGrantLifetime, time.Duration, error) {
	effectiveLifetime := pending.Lifetime
	if cb.Lifetime != emptyValue {
		if !cb.Lifetime.IsValid() {
			return "", 0, errfmt.Newf("invalid override lifetime %q", cb.Lifetime).Wrap(ErrInvalidRequest)
		}
		effectiveLifetime = cb.Lifetime
	}
	effectiveExpiresIn := pending.ExpiresIn
	if cb.ExpiresIn > 0 {
		effectiveExpiresIn = cb.ExpiresIn
	}
	if effectiveLifetime == guard.LifetimeUntil && effectiveExpiresIn <= 0 {
		return "", 0, errfmt.Newf("lifetime %q requires positive expires_in duration", effectiveLifetime).Wrap(ErrInvalidRequest)
	}
	return effectiveLifetime, effectiveExpiresIn, nil
}

func mergeGrantReason(baseReason, redactedNote string) string {
	if redactedNote == emptyValue {
		return baseReason
	}
	if baseReason == emptyValue {
		return redactedNote
	}
	return baseReason + " | " + redactedNote
}

func (b *CapabilityApprovalBridge) extraSecrets() []string {
	if b == nil || b.secretProvider == nil {
		return nil
	}
	return b.secretProvider()
}

func (b *CapabilityApprovalBridge) lookupCapability(approvalID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p, ok := b.pending[approvalID]; ok {
		return p.Capability
	}
	return "broker.approval"
}

func (b *CapabilityApprovalBridge) recordAuditBestEffort(entry broker.AuditEntry) {
	if b == nil || b.auditLog == nil {
		return
	}
	if _, err := b.auditLog.Record(entry); err != nil {
		return
	}
}

func buildApprovalCard(p *PendingApproval) ApprovalCard {
	target := effectivePrincipal(p.Principal, p.PersonaRef, p.Role)
	title := fmt.Sprintf("Capability Grant Request: %s", p.Capability)
	summary := fmt.Sprintf(
		"Principal %s requests %s (default lifetime: %s). Reason: %s",
		target, p.Capability, p.Lifetime, nonEmptyOr(p.Reason, "not provided"),
	)
	return ApprovalCard{
		ApprovalID:          p.ID,
		Title:               title,
		Summary:             summary,
		Capability:          p.Capability,
		Principal:           p.Principal,
		PersonaRef:          p.PersonaRef,
		Role:                p.Role,
		DefaultLifetime:     p.Lifetime,
		ConstraintsRedacted: maps.Clone(p.ConstraintsRedacted),
		ExpiresAt:           p.ExpiresAt,
		Actions: []CardAction{
			{ID: CardActionApproveOnce, Label: "Approve (Once)", Decision: bridge.ActionApprove, Lifetime: guard.LifetimeOnce},
			{ID: CardActionApproveUntil, Label: "Approve (Until)", Decision: bridge.ActionApprove, Lifetime: guard.LifetimeUntil},
			{ID: CardActionApproveStanding, Label: "Approve (Standing)", Decision: bridge.ActionApprove, Lifetime: guard.LifetimeStanding},
			{ID: CardActionReject, Label: "Reject", Decision: bridge.ActionReject},
		},
	}
}

func sanitizeApprovers(in []string) []string {
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == emptyValue || strings.Contains(trimmed, wildcardToken) {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func sanitizeChannelApprovers(in map[bridge.Channel][]string) map[bridge.Channel][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[bridge.Channel][]string, len(in))
	for ch, actors := range in {
		clean := sanitizeApprovers(actors)
		if len(clean) > 0 {
			out[ch] = clean
		}
	}
	return out
}

func generateApprovalID() (string, error) {
	buf := make([]byte, approvalIDRandBytes)
	if _, err := rand.Read(buf); err != nil {
		return emptyValue, errfmt.Newf("generate capability approval id").Wrap(err)
	}
	return fmt.Sprintf("%s-%d-%s", ApprovalIDPrefix, time.Now().UTC().UnixNano(), hex.EncodeToString(buf)), nil
}

func effectivePrincipal(principal, personaRef, role string) string {
	if principal != emptyValue {
		return principal
	}
	if personaRef != emptyValue {
		return personaRef
	}
	return role
}

func nonEmptyOr(val, fallback string) string {
	if strings.TrimSpace(val) != emptyValue {
		return val
	}
	return fallback
}

func cloneConstraints(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch typed := v.(type) {
		case []string:
			cp := make([]string, len(typed))
			copy(cp, typed)
			out[k] = cp
		case map[string]any:
			out[k] = cloneConstraints(typed)
		default:
			out[k] = v
		}
	}
	return out
}

func clonePendingApproval(p *PendingApproval) *PendingApproval {
	if p == nil {
		return nil
	}
	cp := *p
	cp.ConstraintsRedacted = cloneConstraints(p.ConstraintsRedacted)
	cp.rawConstraints = nil
	if p.ResolvedAt != nil {
		t := *p.ResolvedAt
		cp.ResolvedAt = &t
	}
	return &cp
}
