package llm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	// DefaultLocalLLMTimeout is the default per-request deadline for local/loopback LLM endpoints.
	DefaultLocalLLMTimeout = 180 * time.Second
	// DefaultColdLoadLLMTimeout is the deadline sized for cold local model checkpoint loads
	// (e.g. loading multi-GB safetensors/GGUF weights into VRAM/RAM on first request).
	DefaultColdLoadLLMTimeout = 600 * time.Second
	// DefaultLLMTimeout is the default per-request deadline for remote LLM generation.
	DefaultLLMTimeout = 300 * time.Second

	// TimeoutSourceFlag indicates the deadline was explicitly set via --timeout.
	TimeoutSourceFlag = "--timeout"
	// TimeoutSourceEnvGeneric indicates the deadline came from the unprefixed LLM_TIMEOUT env var.
	TimeoutSourceEnvGeneric = "LLM_TIMEOUT"
	// TimeoutSourceConfig indicates the deadline came from config llm.timeout.
	TimeoutSourceConfig = "llm.timeout"
	// TimeoutSourceDefaultLocal indicates the provider-aware local/loopback default was used.
	TimeoutSourceDefaultLocal = "default (local)"
	// TimeoutSourceDefault indicates the generic remote default was used.
	TimeoutSourceDefault = "default"

	// MetricLLMLatencyMs records per-attempt LLM request latency in milliseconds.
	MetricLLMLatencyMs = "llm.request.latency_ms"
	// MetricLLMTimeoutsTotal increments when an LLM request exceeds its deadline.
	MetricLLMTimeoutsTotal = "llm.request.timeouts_total"

	metricTagProvider      = "provider"
	metricTagModel         = "model"
	metricTagOperation     = "operation"
	metricTagTimeoutSource = "timeout_source"
	metricTagOutcome       = "outcome"

	metricOutcomeSuccess = "success"
	metricOutcomeTimeout = "timeout"
	metricOutcomeError   = "error"
	metricTagUnknown     = "unknown"

	localhostHostname = "localhost"
)

// TimeoutError is returned when an LLM generation request exceeds its configured deadline.
// It surfaces the effective deadline duration, its configuration source, and remediation guidance
// while unwrapping to the underlying cause (typically context.DeadlineExceeded).
type TimeoutError struct {
	Duration time.Duration
	Source   string
	Cause    error
}

// Error returns an actionable timeout error message naming the deadline and its source.
func (e *TimeoutError) Error() string {
	src := strings.TrimSpace(e.Source)
	if src == "" {
		src = TimeoutSourceDefault
	}
	if e.Duration > 0 {
		return fmt.Sprintf("generation deadline %s (from %s) exceeded; set --timeout or %s", e.Duration, src, zqkenv.LLMTimeout().Name())
	}
	return fmt.Sprintf("generation deadline (from %s) exceeded; set --timeout or %s", src, zqkenv.LLMTimeout().Name())
}

// Unwrap returns the underlying cause so errors.Is(err, context.DeadlineExceeded) holds.
func (e *TimeoutError) Unwrap() error {
	if e.Cause != nil {
		return e.Cause
	}
	return context.DeadlineExceeded
}

// ParseTimeoutDuration parses a timeout string that may be either positive integer seconds
// (e.g. "180") or a positive Go duration string (e.g. "180s", "3m").
func ParseTimeoutDuration(raw string) (time.Duration, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(trimmed); err == nil {
		if secs > 0 {
			return time.Duration(secs) * time.Second, true
		}
		return 0, false
	}
	if d, err := time.ParseDuration(trimmed); err == nil && d > 0 {
		return d, true
	}
	return 0, false
}

// IsLocalBaseURL reports whether baseURL targets a loopback / local host in a vendor-neutral way.
func IsLocalBaseURL(baseURL string) bool {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	if host == localhostHostname {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ResolveEnvOrConfigTimeout resolves the timeout from environment variables and config
// in strict precedence order: ZQK_LLM_TIMEOUT > LLM_TIMEOUT > config llm.timeout.
// Returns (0, "") if none are configured with a valid positive duration.
func ResolveEnvOrConfigTimeout() (time.Duration, string) {
	if brandVar := zqkenv.LLMTimeout(); brandVar.Name() != "" {
		if d, ok := ParseTimeoutDuration(brandVar.Get()); ok {
			return d, brandVar.Name()
		}
	}
	if d, ok := ParseTimeoutDuration(zqkenv.Get(TimeoutSourceEnvGeneric).OrDefault("")); ok {
		return d, TimeoutSourceEnvGeneric
	}
	if d, ok := ParseTimeoutDuration(config.LLMTimeout().OrDefault("")); ok {
		return d, TimeoutSourceConfig
	}
	return 0, ""
}

// ResolveTimeout computes the effective LLM deadline and its source following strict precedence:
// explicit --timeout flag > ZQK_LLM_TIMEOUT > LLM_TIMEOUT > config llm.timeout > provider-aware default.
func ResolveTimeout(flagTimeout time.Duration, flagSet bool, baseURL string) (time.Duration, string) {
	if flagSet && flagTimeout > 0 {
		return flagTimeout, TimeoutSourceFlag
	}
	if d, src := ResolveEnvOrConfigTimeout(); d > 0 {
		return d, src
	}
	if IsLocalBaseURL(baseURL) {
		return DefaultLocalLLMTimeout, TimeoutSourceDefaultLocal
	}
	return DefaultLLMTimeout, TimeoutSourceDefault
}

func isDeadlineOrTimeoutError(parentCtx, attemptCtx context.Context, err error) bool {
	if err == nil {
		return false
	}
	// If the caller explicitly canceled the parent context (e.g. CLI idle watchdog or
	// user interrupt), do NOT relabel that cancellation as the LLM's own generation
	// deadline; let ResilientClient surface context.Cause(parentCtx) verbatim.
	if parentCtx != nil && errors.Is(parentCtx.Err(), context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if attemptCtx != nil && errors.Is(attemptCtx.Err(), context.DeadlineExceeded) {
		return true
	}
	if parentCtx != nil && errors.Is(parentCtx.Err(), context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}
