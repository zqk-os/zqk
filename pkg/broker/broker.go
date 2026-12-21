package broker

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/logging"
)

// PrivilegedBroker is the vendor-neutral capability authorization and execution broker.
// It enforces deny-by-default signed capability grants, adapter-specific constraints,
// bounded execution timeouts, credential redaction, output bounding, and tamper-evident
// audit logging across all privileged operations.
type PrivilegedBroker struct {
	mu             sync.RWMutex
	grantStore     *guard.CapabilityGrantStore
	auditLog       *AuditLog
	adapters       map[string]CapabilityAdapter
	MaxOutputBytes int
	SecretProvider func() []string
}

// NewPrivilegedBroker constructs a PrivilegedBroker backed by grantStore and auditLog.
func NewPrivilegedBroker(grantStore *guard.CapabilityGrantStore, auditLog *AuditLog) (*PrivilegedBroker, error) {
	if grantStore == nil {
		return nil, errfmt.Errorf("privileged broker: capability grant store is required")
	}
	if auditLog == nil {
		return nil, errfmt.Errorf("privileged broker: audit log is required")
	}
	return &PrivilegedBroker{
		grantStore:     grantStore,
		auditLog:       auditLog,
		adapters:       make(map[string]CapabilityAdapter),
		MaxOutputBytes: DefaultMaxOutputBytes,
	}, nil
}

// RegisterAdapter registers a CapabilityAdapter in the broker's thread-safe registry.
func (b *PrivilegedBroker) RegisterAdapter(adapter CapabilityAdapter) error {
	if b == nil {
		return errfmt.Errorf("privileged broker is nil")
	}
	if adapter == nil {
		return errfmt.Errorf("privileged broker: adapter is required")
	}
	capName := strings.TrimSpace(adapter.Capability())
	if capName == emptyValue || strings.ContainsAny(capName, " \t\r\n") {
		return errfmt.Errorf("privileged broker: adapter capability name must be non-blank without whitespace")
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.adapters == nil {
		b.adapters = make(map[string]CapabilityAdapter)
	}
	b.adapters[capName] = adapter
	return nil
}

// RegisteredCapabilities returns the sorted list of registered capability names.
func (b *PrivilegedBroker) RegisteredCapabilities() []string {
	if b == nil {
		return nil
	}
	return concurrency.WithRLocked(&b.mu, func() []string {
		out := make([]string, 0, len(b.adapters))
		for name := range b.adapters {
			out = append(out, name)
		}
		sort.Strings(out)
		return out
	})
}

// AuditLog returns the broker's tamper-evident audit log.
func (b *PrivilegedBroker) AuditLog() *AuditLog {
	if b == nil {
		return nil
	}
	return b.auditLog
}

// Execute enforces fail-closed authorization, constraint validation, bounded execution,
// credential redaction, output capping, and tamper-evident audit logging for req.
func (b *PrivilegedBroker) Execute(ctx context.Context, req BrokerRequest) (BrokerResult, error) {
	if b == nil || b.grantStore == nil || b.auditLog == nil {
		return BrokerResult{}, errfmt.Errorf("privileged broker is not initialized")
	}

	start := time.Now()
	normalized, err := normalizeBrokerRequest(req)
	if err != nil {
		return BrokerResult{}, err
	}

	secrets := b.extraSecrets()
	redactedArgs := RedactArguments(normalized.Arguments, secrets)

	// 1. Fail-closed validation of required capability and principal.
	if normalized.Capability == emptyValue {
		invErr := &InvalidRequestError{
			RequestID: normalized.RequestID,
			Reason:    "capability is required",
		}
		b.recordAuditBestEffort(AuditEntry{
			RequestID:         normalized.RequestID,
			Principal:         normalized.Principal,
			PersonaRef:        normalized.PersonaRef,
			Role:              normalized.Role,
			Capability:        normalized.Capability,
			Operation:         normalized.Operation,
			Decision:          DecisionDeniedUnknownCapability,
			Reason:            invErr.Reason,
			DurationMS:        time.Since(start).Milliseconds(),
			ArgumentsRedacted: redactedArgs,
		})
		return BrokerResult{
			RequestID:  normalized.RequestID,
			Capability: normalized.Capability,
			Operation:  normalized.Operation,
			DurationMS: time.Since(start).Milliseconds(),
			Error:      invErr.Error(),
		}, invErr
	}
	if normalized.Principal == emptyValue {
		invErr := &InvalidRequestError{
			RequestID: normalized.RequestID,
			Reason:    "principal is required",
		}
		b.recordAuditBestEffort(AuditEntry{
			RequestID:         normalized.RequestID,
			Principal:         normalized.Principal,
			PersonaRef:        normalized.PersonaRef,
			Role:              normalized.Role,
			Capability:        normalized.Capability,
			Operation:         normalized.Operation,
			Decision:          DecisionDeniedNoGrant,
			Reason:            invErr.Reason,
			DurationMS:        time.Since(start).Milliseconds(),
			ArgumentsRedacted: redactedArgs,
		})
		return BrokerResult{
			RequestID:  normalized.RequestID,
			Capability: normalized.Capability,
			Operation:  normalized.Operation,
			DurationMS: time.Since(start).Milliseconds(),
			Error:      invErr.Error(),
		}, invErr
	}

	// 2. Look up registered CapabilityAdapter (fail-closed for unknown capabilities).
	adapter, ok := b.lookupAdapter(normalized.Capability)
	if !ok {
		unkErr := &UnknownCapabilityError{
			RequestID:  normalized.RequestID,
			Capability: normalized.Capability,
		}
		b.recordAuditBestEffort(AuditEntry{
			RequestID:         normalized.RequestID,
			Principal:         normalized.Principal,
			PersonaRef:        normalized.PersonaRef,
			Role:              normalized.Role,
			Capability:        normalized.Capability,
			Operation:         normalized.Operation,
			Decision:          DecisionDeniedUnknownCapability,
			Reason:            unkErr.Error(),
			DurationMS:        time.Since(start).Milliseconds(),
			ArgumentsRedacted: redactedArgs,
		})
		return BrokerResult{
			RequestID:  normalized.RequestID,
			Capability: normalized.Capability,
			Operation:  normalized.Operation,
			DurationMS: time.Since(start).Milliseconds(),
			Error:      unkErr.Error(),
		}, unkErr
	}

	// 3 & 4. Verify signed capability grant AND validate adapter constraints atomically
	// before consuming any LifetimeOnce grant.
	var roles []string
	if normalized.Role != emptyValue {
		roles = []string{normalized.Role}
	}
	decision, authErr := b.grantStore.VerifyAndAuthorize(ctx, guard.CapabilityAuthRequest{
		Capability: normalized.Capability,
		Principal:  normalized.Principal,
		PersonaRef: normalized.PersonaRef,
		Roles:      roles,
		RequestID:  normalized.RequestID,
		ConstraintCheck: func(grant *guard.CapabilityGrant) error {
			return adapter.ValidateConstraints(normalized, grant.Constraints)
		},
	})
	if authErr != nil {
		durationMS := time.Since(start).Milliseconds()
		var constraintErr *guard.CapabilityConstraintError
		if errors.As(authErr, &constraintErr) {
			redactedReason := RedactCredentials(constraintErr.Error(), secrets)
			b.recordAuditBestEffort(AuditEntry{
				RequestID:         normalized.RequestID,
				Principal:         normalized.Principal,
				PersonaRef:        normalized.PersonaRef,
				Role:              normalized.Role,
				Capability:        normalized.Capability,
				Operation:         normalized.Operation,
				GrantID:           constraintErr.GrantID,
				Decision:          DecisionDeniedConstraint,
				Reason:            redactedReason,
				DurationMS:        durationMS,
				ArgumentsRedacted: redactedArgs,
			})
			return BrokerResult{
				RequestID:  normalized.RequestID,
				GrantID:    constraintErr.GrantID,
				Capability: normalized.Capability,
				Operation:  normalized.Operation,
				DurationMS: durationMS,
				Error:      redactedReason,
			}, constraintErr
		}

		redactedReason := RedactCredentials(authErr.Error(), secrets)
		b.recordAuditBestEffort(AuditEntry{
			RequestID:         normalized.RequestID,
			Principal:         normalized.Principal,
			PersonaRef:        normalized.PersonaRef,
			Role:              normalized.Role,
			Capability:        normalized.Capability,
			Operation:         normalized.Operation,
			Decision:          DecisionDeniedNoGrant,
			Reason:            redactedReason,
			DurationMS:        durationMS,
			ArgumentsRedacted: redactedArgs,
		})
		return BrokerResult{
			RequestID:  normalized.RequestID,
			Capability: normalized.Capability,
			Operation:  normalized.Operation,
			DurationMS: durationMS,
			Error:      redactedReason,
		}, authErr
	}

	// 5. Execute adapter under a bounded timeout context.
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	timeout := resolveRequestTimeout(normalized.Timeout)
	execCtx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()

	out, execErr := adapter.Execute(execCtx, normalized, *decision.Grant)
	durationMS := time.Since(start).Milliseconds()

	// Refresh extra secrets in case SecretProvider rotates dynamically during execution.
	postSecrets := b.extraSecrets()
	maxBytes := b.effectiveMaxOutputBytes()

	cleanStdout := RedactCredentials(out.Stdout, postSecrets)
	cleanStderr := RedactCredentials(out.Stderr, postSecrets)
	boundedStdout, stdoutTrunc := BoundOutput(cleanStdout, maxBytes)
	boundedStderr, stderrTrunc := BoundOutput(cleanStderr, maxBytes)

	res := BrokerResult{
		RequestID:    normalized.RequestID,
		GrantID:      decision.Grant.ID,
		Capability:   normalized.Capability,
		Operation:    normalized.Operation,
		ExitCode:     out.ExitCode,
		Stdout:       boundedStdout,
		Stderr:       boundedStderr,
		ArtifactPath: strings.TrimSpace(out.ArtifactPath),
		Truncated:    stdoutTrunc || stderrTrunc,
		DurationMS:   durationMS,
	}

	auditDecision := DecisionAllowed
	auditReason := emptyValue
	var returnedErr error
	if execErr != nil {
		auditDecision = DecisionExecutionError
		redactedErr := RedactCredentials(execErr.Error(), postSecrets)
		auditReason = redactedErr
		res.Error = redactedErr
		if redactedErr != execErr.Error() {
			returnedErr = errfmt.Errorf("%s", redactedErr)
		} else {
			returnedErr = execErr
		}
	}

	if _, auditErr := b.auditLog.Record(AuditEntry{
		RequestID:         normalized.RequestID,
		Principal:         normalized.Principal,
		PersonaRef:        normalized.PersonaRef,
		Role:              normalized.Role,
		Capability:        normalized.Capability,
		Operation:         normalized.Operation,
		GrantID:           decision.Grant.ID,
		Decision:          auditDecision,
		Reason:            auditReason,
		ExitCode:          res.ExitCode,
		DurationMS:        durationMS,
		ArgumentsRedacted: redactedArgs,
	}); auditErr != nil {
		res.Error = auditErr.Error()
		return res, auditErr
	}

	return res, returnedErr
}

func (b *PrivilegedBroker) lookupAdapter(capability string) (CapabilityAdapter, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	adapter, ok := b.adapters[capability]
	return adapter, ok
}

func (b *PrivilegedBroker) extraSecrets() []string {
	if b == nil || b.SecretProvider == nil {
		return nil
	}
	return b.SecretProvider()
}

func (b *PrivilegedBroker) effectiveMaxOutputBytes() int {
	if b == nil || b.MaxOutputBytes <= 0 {
		return DefaultMaxOutputBytes
	}
	return b.MaxOutputBytes
}

func (b *PrivilegedBroker) recordAuditBestEffort(entry AuditEntry) {
	if b == nil || b.auditLog == nil {
		return
	}
	if _, err := b.auditLog.Record(entry); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile("system")).Error("broker audit write failed", err).Log()
	}
}

func normalizeBrokerRequest(req BrokerRequest) (BrokerRequest, error) {
	out := req
	out.RequestID = strings.TrimSpace(req.RequestID)
	if out.RequestID == emptyValue {
		id, err := GenerateRequestID()
		if err != nil {
			return BrokerRequest{}, err
		}
		out.RequestID = id
	}
	out.Capability = strings.TrimSpace(req.Capability)
	out.Operation = strings.TrimSpace(req.Operation)
	out.Principal = strings.TrimSpace(req.Principal)
	out.PersonaRef = strings.TrimSpace(req.PersonaRef)
	out.Role = strings.TrimSpace(req.Role)
	return out, nil
}

func resolveRequestTimeout(requested time.Duration) time.Duration {
	if requested <= 0 {
		return DefaultRequestTimeout
	}
	if requested > MaxRequestTimeout {
		return MaxRequestTimeout
	}
	return requested
}
