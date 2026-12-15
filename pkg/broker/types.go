package broker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
)

const (
	// DefaultMaxOutputBytes bounds stdout and stderr returned to callers (64 KiB).
	DefaultMaxOutputBytes = 64 * 1024

	// DefaultRequestTimeout is applied when a BrokerRequest omits Timeout.
	DefaultRequestTimeout = 60 * time.Second

	// MaxRequestTimeout is the hard upper bound on any single brokered execution.
	MaxRequestTimeout = 10 * time.Minute

	// RequestIDPrefix prefixes auto-generated broker request identifiers.
	RequestIDPrefix = "BREQ"

	// DecisionAllowed indicates authorization and execution succeeded.
	DecisionAllowed = "allowed"
	// DecisionDeniedNoGrant indicates no valid signed capability grant authorized the request.
	DecisionDeniedNoGrant = "denied_no_grant"
	// DecisionDeniedConstraint indicates a valid grant existed but request constraints were violated.
	DecisionDeniedConstraint = "denied_constraint"
	// DecisionDeniedUnknownCapability indicates no adapter was registered for the capability.
	DecisionDeniedUnknownCapability = "denied_unknown_capability"
	// DecisionExecutionError indicates the authorized adapter execution returned an error.
	DecisionExecutionError = "execution_error"

	// RedactedPlaceholder replaces scrubbed credential material in output and audit records.
	RedactedPlaceholder = "[REDACTED]"

	emptyValue          = ""
	requestIDRandomSize = 4
	truncatedSuffix     = "\n...[truncated]"
)

// BrokerRequest describes a single privileged capability invocation routed through PrivilegedBroker.
type BrokerRequest struct {
	RequestID  string         `json:"request_id,omitempty"`
	Capability string         `json:"capability"`
	Operation  string         `json:"operation,omitempty"`
	Arguments  map[string]any `json:"arguments,omitempty"`
	Principal  string         `json:"principal"`
	PersonaRef string         `json:"persona_ref,omitempty"`
	Role       string         `json:"role,omitempty"`
	Timeout    time.Duration  `json:"timeout,omitempty"`
}

// BrokerResult is the sanitized, bounded, request-labeled outcome returned to the caller.
type BrokerResult struct {
	RequestID    string `json:"request_id"`
	GrantID      string `json:"grant_id,omitempty"`
	Capability   string `json:"capability"`
	Operation    string `json:"operation,omitempty"`
	ExitCode     int    `json:"exit_code"`
	Stdout       string `json:"stdout,omitempty"`
	Stderr       string `json:"stderr,omitempty"`
	ArtifactPath string `json:"artifact_path,omitempty"`
	Truncated    bool   `json:"truncated"`
	DurationMS   int64  `json:"duration_ms"`
	Error        string `json:"error,omitempty"`
}

// AdapterOutput holds the raw output produced by a CapabilityAdapter before
// PrivilegedBroker applies credential redaction and output bounding.
type AdapterOutput struct {
	ExitCode     int
	Stdout       string
	Stderr       string
	ArtifactPath string
}

// CapabilityAdapter is the vendor-neutral execution contract implemented by each
// privileged capability backend (e.g. container build, package publish, secret sync).
type CapabilityAdapter interface {
	// Capability returns the canonical capability name handled by this adapter.
	Capability() string
	// ValidateConstraints enforces grant-scoped constraints against req before execution.
	ValidateConstraints(req BrokerRequest, constraints map[string]any) error
	// Execute runs the authorized capability operation under the bounded context.
	Execute(ctx context.Context, req BrokerRequest, grant guard.CapabilityGrant) (AdapterOutput, error)
}

// UnknownCapabilityError is returned when no CapabilityAdapter is registered for Capability.
type UnknownCapabilityError struct {
	RequestID  string
	Capability string
}

// Error formats the unknown capability refusal.
func (e *UnknownCapabilityError) Error() string {
	if e == nil {
		return "broker denied: unknown capability"
	}
	return fmt.Sprintf("broker denied: unknown capability %q (request_id=%s)", strings.TrimSpace(e.Capability), strings.TrimSpace(e.RequestID))
}

// InvalidRequestError is returned when a BrokerRequest fails fail-closed input validation.
type InvalidRequestError struct {
	RequestID string
	Reason    string
}

// Error formats the invalid request refusal.
func (e *InvalidRequestError) Error() string {
	if e == nil {
		return "broker denied: invalid request"
	}
	return fmt.Sprintf("broker denied: invalid request (%s, request_id=%s)", strings.TrimSpace(e.Reason), strings.TrimSpace(e.RequestID))
}

// GenerateRequestID mints a unique BREQ-<unixnano>-<hex> identifier.
func GenerateRequestID() (string, error) {
	buf := make([]byte, requestIDRandomSize)
	if _, err := rand.Read(buf); err != nil {
		return emptyValue, errfmt.Newf("generate broker request id").Wrap(err)
	}
	return fmt.Sprintf("%s-%d-%s", RequestIDPrefix, time.Now().UTC().UnixNano(), hex.EncodeToString(buf)), nil
}
