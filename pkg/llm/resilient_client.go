package llm

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/telemetry"
)

const (
	defaultResilientRetries       = 3
	defaultResilientRetryDelay    = 1 * time.Second
	defaultResilientMaxRetryDelay = 30 * time.Second
	defaultMaxConcurrentPerHost   = 8

	opGenerateIntent               = "generate_intent"
	opGenerateEmbedding            = "generate_embedding"
	opAnalyzeVideoFrames           = "analyze_video_frames"
	opGenerateCompletion           = "generate_completion"
	opGenerateStructuredCompletion = "generate_structured_completion"
	opVerifyImage                  = "verify_image"
	opDescribeImage                = "describe_image"
	opDescribeScene                = "describe_scene"
	opSemanticCompare              = "semantic_compare"
	opStreamChatCompletion         = "stream_chat_completion"
)

var (
	endpointSemMu   sync.Mutex
	endpointSems    = map[string]chan struct{}{}
	defaultSemLimit = defaultMaxConcurrentPerHost
)

func getEndpointSemaphore(endpoint string, limit int) chan struct{} {
	if limit <= 0 {
		limit = defaultSemLimit
	}
	key := fmt.Sprintf("%s#%d", normalizeBreakerEndpoint(endpoint), limit)
	endpointSemMu.Lock()
	defer endpointSemMu.Unlock()
	if sem, ok := endpointSems[key]; ok {
		return sem
	}
	sem := make(chan struct{}, limit)
	endpointSems[key] = sem
	return sem
}

// ResilientClient wraps primary and ordered fallback clients with circuit breaking,
// bounded concurrency, exponential backoff with jitter, Retry-After respect, and fail-closed defaults.
// StaticMockClient fallback is OFF by default and only used when explicitly opted in via SetAllowMockFallback(true).
type ResilientClient struct {
	primary           Client
	secondary         Client
	fallbacks         []Client
	timeout           time.Duration
	totalDeadline     time.Duration
	timeoutSource     string
	provider          string
	model             string
	endpoint          string
	telemetryMgr      MetricRecorder
	maxRetries        int
	retryDelay        time.Duration
	maxRetryDelay     time.Duration
	maxConcurrent     int
	breaker           *CircuitBreaker
	sem               chan struct{}
	allowMockFallback bool
	jitterFn          func(time.Duration) time.Duration
}

// NewResilientClient creates a fail-closed ResilientClient (allowMockFallback: false by default).
func NewResilientClient(primary Client, secondary Client, timeout time.Duration) *ResilientClient {
	return &ResilientClient{
		primary:           primary,
		secondary:         secondary,
		timeout:           timeout,
		timeoutSource:     TimeoutSourceDefault,
		maxRetries:        defaultResilientRetries,
		retryDelay:        defaultResilientRetryDelay,
		maxRetryDelay:     defaultResilientMaxRetryDelay,
		maxConcurrent:     defaultMaxConcurrentPerHost,
		allowMockFallback: false,
	}
}

// SetAllowMockFallback controls whether transport failures fall back to StaticMockClient.
// Mock fallback is OFF by default; enable only in explicit test fixtures.
func (r *ResilientClient) SetAllowMockFallback(allow bool) {
	if r != nil {
		r.allowMockFallback = allow
	}
}

// WithEndpoint binds this client to a provider endpoint key for shared circuit breaking and concurrency bounding.
func (r *ResilientClient) WithEndpoint(endpoint string) *ResilientClient {
	if r == nil {
		return nil
	}
	ep := strings.TrimSpace(endpoint)
	if ep != "" {
		r.endpoint = ep
		if r.breaker == nil {
			r.breaker = GetCircuitBreaker(ep)
		}
	}
	return r
}

// WithCircuitBreaker injects a specific CircuitBreaker instance (e.g. for custom thresholds or tests).
func (r *ResilientClient) WithCircuitBreaker(cb *CircuitBreaker) *ResilientClient {
	if r == nil {
		return nil
	}
	r.breaker = cb
	return r
}

// WithFallbacks configures an ordered list of fallback clients tried after primary (and secondary, if set).
func (r *ResilientClient) WithFallbacks(clients ...Client) *ResilientClient {
	if r == nil {
		return nil
	}
	out := make([]Client, 0, len(clients))
	for _, c := range clients {
		if c != nil {
			out = append(out, c)
		}
	}
	r.fallbacks = out
	return r
}

// WithMaxConcurrent bounds concurrent in-flight requests to the primary provider endpoint.
func (r *ResilientClient) WithMaxConcurrent(limit int) *ResilientClient {
	if r == nil || limit <= 0 {
		return r
	}
	r.maxConcurrent = limit
	r.sem = make(chan struct{}, limit)
	return r
}

// WithTotalDeadline caps total wall time across all retry attempts for a single call.
func (r *ResilientClient) WithTotalDeadline(d time.Duration) *ResilientClient {
	if r == nil {
		return nil
	}
	r.totalDeadline = d
	return r
}

// WithMetadata attaches provider, model, and timeout source metadata for telemetry and deadline errors.
func (r *ResilientClient) WithMetadata(provider, model, timeoutSource string) *ResilientClient {
	if r == nil {
		return nil
	}
	if strings.TrimSpace(provider) != "" {
		r.provider = strings.TrimSpace(provider)
	}
	if strings.TrimSpace(model) != "" {
		r.model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(timeoutSource) != "" {
		r.timeoutSource = strings.TrimSpace(timeoutSource)
	}
	return r
}

// MetricRecorder records telemetry metrics for resilient LLM calls.
type MetricRecorder interface {
	RecordMetric(ctx context.Context, name string, value float64, tags map[string]string)
}

// WithTelemetryManager overrides the telemetry manager used for latency and timeout metrics.
func (r *ResilientClient) WithTelemetryManager(mgr MetricRecorder) *ResilientClient {
	if r == nil {
		return nil
	}
	if tm, ok := mgr.(*telemetry.Manager); ok && tm == nil {
		mgr = nil
	}
	r.telemetryMgr = mgr
	return r
}

// ProviderName reports the primary provider label for diagnostics.
func (r *ResilientClient) ProviderName() string {
	if r == nil {
		return ""
	}
	if r.provider != "" {
		return r.provider
	}
	return providerLabel(r.primary)
}

func (r *ResilientClient) effectiveEndpoint() string {
	if strings.TrimSpace(r.endpoint) != "" {
		return r.endpoint
	}
	if strings.TrimSpace(r.provider) != "" {
		return r.provider
	}
	return ""
}

func (r *ResilientClient) activeBreaker() *CircuitBreaker {
	if r == nil {
		return nil
	}
	if r.breaker != nil {
		return r.breaker
	}
	if ep := r.effectiveEndpoint(); ep != "" {
		return GetCircuitBreaker(ep)
	}
	return nil
}

func (r *ResilientClient) acquireSlot(ctx context.Context) (func(), error) {
	if r == nil {
		return func() {}, nil
	}
	var sem chan struct{}
	if r.sem != nil {
		sem = r.sem
	} else if ep := r.effectiveEndpoint(); ep != "" && r.maxConcurrent > 0 {
		sem = getEndpointSemaphore(ep, r.maxConcurrent)
	}
	if sem == nil {
		return func() {}, nil
	}
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *ResilientClient) metricsManager() MetricRecorder {
	if r.telemetryMgr != nil {
		return r.telemetryMgr
	}
	return telemetry.GlobalManager()
}

func (r *ResilientClient) recordAttemptMetrics(ctx context.Context, operation string, elapsed time.Duration, outcome string) {
	provider := r.provider
	if provider == "" {
		provider = metricTagUnknown
	}
	model := r.model
	if model == "" {
		model = metricTagUnknown
	}
	timeoutSrc := r.timeoutSource
	if timeoutSrc == "" {
		timeoutSrc = TimeoutSourceDefault
	}
	tags := map[string]string{
		metricTagProvider:      provider,
		metricTagModel:         model,
		metricTagOperation:     operation,
		metricTagTimeoutSource: timeoutSrc,
		metricTagOutcome:       outcome,
	}
	mgr := r.metricsManager()
	mgr.RecordMetric(ctx, MetricLLMLatencyMs, float64(elapsed.Milliseconds()), tags)
	if outcome == metricOutcomeTimeout {
		mgr.RecordMetric(ctx, MetricLLMTimeoutsTotal, 1, tags)
	}
}

func (r *ResilientClient) recordBreakerRejection(ctx context.Context, operation string) {
	provider := r.provider
	if provider == "" {
		provider = metricTagUnknown
	}
	tags := map[string]string{
		metricTagProvider:  provider,
		metricTagOperation: operation,
	}
	r.metricsManager().RecordMetric(ctx, MetricLLMCircuitBreakerOpenTotal, 1, tags)
}

func (r *ResilientClient) wrapDeadlineError(parentCtx, attemptCtx context.Context, err error) error {
	var existing *TimeoutError
	if errors.As(err, &existing) {
		return err
	}
	cause := err
	if parentCtx != nil && parentCtx.Err() != nil {
		if c := context.Cause(parentCtx); c != nil {
			cause = c
		}
	}
	if !errors.Is(cause, context.DeadlineExceeded) && (attemptCtx != nil && errors.Is(attemptCtx.Err(), context.DeadlineExceeded)) {
		cause = context.DeadlineExceeded
	}
	return &TimeoutError{
		Duration: r.timeout,
		Source:   r.timeoutSource,
		Cause:    cause,
	}
}

// isNonRetryableLLMError is true for client payload/auth faults (HTTP 4xx except 408/429)
// and unsupported capability errors. Retrying the same request cannot help.
func isNonRetryableLLMError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrCapabilityUnsupported) || errors.Is(err, ErrEgressViolation) {
		return true
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) {
		if httpErr.StatusCode >= 400 && httpErr.StatusCode < 500 &&
			httpErr.StatusCode != http.StatusRequestTimeout &&
			httpErr.StatusCode != http.StatusTooManyRequests {
			return true
		}
	}
	s := err.Error()
	return strings.Contains(s, "status=400") ||
		strings.Contains(s, "status=401") ||
		strings.Contains(s, "status=403") ||
		strings.Contains(s, "status=404") ||
		strings.Contains(s, "status=422") ||
		strings.Contains(s, "invalid_request_error") ||
		strings.Contains(s, "invalid message content type")
}

func retryAfterFromError(err error) time.Duration {
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) && httpErr.RetryAfter > 0 {
		return httpErr.RetryAfter
	}
	return 0
}

func (r *ResilientClient) computeBackoff(attempt int, err error) time.Duration {
	base := r.retryDelay
	if base <= 0 {
		base = defaultResilientRetryDelay
	}
	maxDelay := r.maxRetryDelay
	if maxDelay <= 0 {
		maxDelay = defaultResilientMaxRetryDelay
	}
	// Exponential backoff: base * 2^attempt, capped at maxDelay.
	delay := base
	for i := 0; i < attempt && delay < maxDelay; i++ {
		delay *= 2
		if delay > maxDelay {
			delay = maxDelay
		}
	}
	// Apply jitter in [0.5*delay, 1.0*delay] unless overridden for tests.
	if r.jitterFn != nil {
		delay = r.jitterFn(delay)
	} else if delay > 1 {
		half := delay / 2
		if n, jerr := rand.Int(rand.Reader, big.NewInt(int64(half)+1)); jerr == nil {
			delay = half + time.Duration(n.Int64())
		} else {
			delay = half
		}
	}
	if ra := retryAfterFromError(err); ra > delay {
		delay = ra
	}
	return delay
}

func (r *ResilientClient) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if r.timeout > 0 {
		return context.WithTimeout(ctx, r.timeout)
	}
	return ctx, func() {}
}

func (r *ResilientClient) fallbackChain() []Client {
	var chain []Client
	if r.secondary != nil {
		chain = append(chain, r.secondary)
	}
	chain = append(chain, r.fallbacks...)
	if len(chain) == 0 && r.allowMockFallback {
		chain = append(chain, StaticMockClient{})
	}
	return chain
}

func (r *ResilientClient) hasRealFallback() bool {
	return r.secondary != nil || len(r.fallbacks) > 0
}

// ErrServerNotListening is matched via errors.Is when no model server is accepting connections at the configured endpoint.
var ErrServerNotListening = errors.New("no model server is listening")

// ServerNotListeningError reports that no model server is listening at Address.
type ServerNotListeningError struct {
	Address      string
	BreakerState CircuitState
	Cause        error
}

// Error returns a clear operator-facing error naming the unreachable address.
func (e *ServerNotListeningError) Error() string {
	addr := strings.TrimSpace(e.Address)
	if addr == "" {
		addr = "configured endpoint"
	}
	if e.BreakerState != "" && e.Cause != nil {
		return fmt.Sprintf("no model server is listening at %s (circuit_breaker=%s): %v", addr, e.BreakerState, e.Cause)
	}
	if e.Cause != nil {
		return fmt.Sprintf("no model server is listening at %s (%v)", addr, e.Cause)
	}
	return fmt.Sprintf("no model server is listening at %s", addr)
}

// Unwrap returns the underlying transport error.
func (e *ServerNotListeningError) Unwrap() error {
	return e.Cause
}

// Is allows errors.Is(err, ErrServerNotListening) matching.
func (e *ServerNotListeningError) Is(target error) bool {
	return target == ErrServerNotListening
}

// IsConnectionRefusedError reports whether err represents a TCP connection refused fault
// (indicating no server is listening at the target address).
func IsConnectionRefusedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "connection refused") ||
		strings.Contains(s, "connectex: no connection could be made")
}

func (r *ResilientClient) wrapFailClosedError(err error, cb *CircuitBreaker) error {
	if err == nil {
		return nil
	}
	var notListeningErr *ServerNotListeningError
	if errors.As(err, &notListeningErr) {
		return err
	}
	var openErr *CircuitOpenError
	if errors.As(err, &openErr) {
		return err
	}
	var timeoutErr *TimeoutError
	if errors.As(err, &timeoutErr) {
		return err
	}
	if isNonRetryableLLMError(err) {
		return err
	}
	if IsConnectionRefusedError(err) {
		addr := firstNonEmpty(r.endpoint, r.provider)
		if addr != "" {
			breakerState := CircuitClosed
			if cb != nil {
				breakerState = cb.State()
			}
			return &ServerNotListeningError{Address: addr, BreakerState: breakerState, Cause: err}
		}
		return err
	}
	provider := firstNonEmpty(r.provider, r.endpoint)
	if provider == "" && cb == nil {
		return err
	}
	breakerState := CircuitClosed
	if cb != nil {
		breakerState = cb.State()
	}
	if provider == "" {
		provider = "unknown"
	}
	return fmt.Errorf("provider %q failed (circuit_breaker=%s): %w", provider, breakerState, err)
}

type attemptOutcome[T any] struct {
	res          T
	err          error
	shouldReturn bool
	shouldBreak  bool
	hitDeadline  bool
	nonRetryable bool
}

func runResilientAttempt[T any](
	ctx, callCtx context.Context,
	r *ResilientClient,
	operation string,
	cb *CircuitBreaker,
	action func(context.Context) (T, error),
) attemptOutcome[T] {
	var out attemptOutcome[T]
	release, slotErr := r.acquireSlot(callCtx)
	if slotErr != nil {
		out.err = slotErr
		if isDeadlineOrTimeoutError(ctx, callCtx, slotErr) {
			out.hitDeadline = true
			out.err = r.wrapDeadlineError(ctx, callCtx, slotErr)
		}
		out.shouldBreak = true
		return out
	}

	tCtx, cancel := r.withTimeout(callCtx)
	start := time.Now()
	res, err := action(tCtx)
	elapsed := time.Since(start)
	attemptErr := tCtx.Err()
	cancel()
	release()

	out.res = res
	out.err = err
	if err == nil {
		if cb != nil {
			cb.RecordSuccess()
		}
		r.recordAttemptMetrics(callCtx, operation, elapsed, metricOutcomeSuccess)
		out.shouldReturn = true
		return out
	}

	out.nonRetryable = isNonRetryableLLMError(err)
	if isDeadlineOrTimeoutError(ctx, tCtx, err) || errors.Is(attemptErr, context.DeadlineExceeded) {
		out.hitDeadline = true
		if cb != nil {
			cb.RecordFailure()
		}
		r.recordAttemptMetrics(callCtx, operation, elapsed, metricOutcomeTimeout)
		out.err = r.wrapDeadlineError(ctx, tCtx, err)
		if ctx.Err() != nil || !r.hasRealFallback() {
			out.shouldReturn = true
		}
		return out
	}

	r.recordAttemptMetrics(callCtx, operation, elapsed, metricOutcomeError)
	if ctx.Err() != nil {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			out.err = cause
		} else {
			out.err = ctx.Err()
		}
		out.shouldReturn = true
		return out
	}
	if !out.nonRetryable && cb != nil {
		cb.RecordFailure()
	}
	return out
}

func waitForRetryBackoff(ctx, callCtx context.Context, r *ResilientClient, attempt int, lastErr error) (hitDeadline, shouldReturn, shouldBreak bool, err error) {
	delay := r.computeBackoff(attempt, lastErr)
	if deadline, ok := callCtx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return true, false, true, r.wrapDeadlineError(ctx, callCtx, context.DeadlineExceeded)
		}
		if delay > remaining {
			delay = remaining
		}
	}
	retryTimer := time.NewTimer(delay)
	select {
	case <-callCtx.Done():
		if !retryTimer.Stop() {
			select {
			case <-retryTimer.C:
			default:
			}
		}
		if isDeadlineOrTimeoutError(ctx, callCtx, callCtx.Err()) {
			return false, true, false, r.wrapDeadlineError(ctx, callCtx, callCtx.Err())
		}
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			return false, true, false, cause
		}
		return false, true, false, callCtx.Err()
	case <-retryTimer.C:
		return false, false, false, lastErr
	}
}

func executeFallbackChain[T any](
	callCtx context.Context,
	r *ResilientClient,
	circuitBlocked bool,
	primaryErr error,
	fallbackExec func(context.Context, Client) (T, error),
) (T, bool, error) {
	var zero T
	chain := r.fallbackChain()
	if primaryErr == nil || fallbackExec == nil || len(chain) == 0 || isNonRetryableLLMError(primaryErr) {
		return zero, false, primaryErr
	}
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())
	var lastFallbackErr error
	for idx, fb := range chain {
		kind := "fallback"
		if _, isMock := fb.(StaticMockClient); isMock {
			kind = "static_mock"
		} else if idx == 0 && r.secondary != nil {
			kind = "secondary"
		}
		logging.FluentEvent(logger).Error("Primary LLM client failed, trying fallback", primaryErr).
			String("fallback", kind).
			Int("fallback_index", idx).
			Bool("circuit_blocked", circuitBlocked).
			Log()
		fbRes, fbErr := fallbackExec(callCtx, fb)
		if fbErr == nil {
			return fbRes, true, nil
		}
		lastFallbackErr = fbErr
	}
	if lastFallbackErr != nil {
		return zero, false, fmt.Errorf("all LLM providers failed (primary=%v; last_fallback=%w)", primaryErr, lastFallbackErr)
	}
	return zero, false, primaryErr
}

func executeWithRetry[T any](
	ctx context.Context,
	r *ResilientClient,
	operation string,
	action func(context.Context) (T, error),
	fallbackExec func(context.Context, Client) (T, error),
) (T, error) {
	var err error
	var res T

	callCtx := ctx
	var cancelTotal context.CancelFunc
	if r.totalDeadline > 0 {
		callCtx, cancelTotal = context.WithTimeout(ctx, r.totalDeadline)
		defer cancelTotal()
	}

	retries := r.maxRetries
	if retries <= 0 {
		retries = defaultResilientRetries
	}

	cb := r.activeBreaker()
	hitDeadline := false
	circuitBlocked := false

	for i := 0; i < retries; i++ {
		if cb != nil {
			if allowErr := cb.Allow(); allowErr != nil {
				err = allowErr
				circuitBlocked = true
				r.recordBreakerRejection(callCtx, operation)
				break
			}
		}

		outcome := runResilientAttempt(ctx, callCtx, r, operation, cb, action)
		res = outcome.res
		err = outcome.err
		if outcome.hitDeadline {
			hitDeadline = true
		}
		if outcome.shouldReturn {
			return res, err
		}
		if outcome.shouldBreak || outcome.nonRetryable {
			break
		}

		if i < retries-1 {
			waitDeadline, waitReturn, waitBreak, waitErr := waitForRetryBackoff(ctx, callCtx, r, i, err)
			err = waitErr
			if waitDeadline {
				hitDeadline = true
			}
			if waitReturn {
				return res, err
			}
			if waitBreak {
				break
			}
		}
	}

	if !hitDeadline || r.hasRealFallback() {
		fbRes, ok, fbErr := executeFallbackChain(callCtx, r, circuitBlocked, err, fallbackExec)
		if ok {
			return fbRes, nil
		}
		err = fbErr
	}

	return res, r.wrapFailClosedError(err, cb)
}

func (r *ResilientClient) GenerateIntent(ctx context.Context, code string) (string, error) {
	return executeWithRetry(ctx, r, opGenerateIntent,
		func(c context.Context) (string, error) { return r.primary.GenerateIntent(c, code) },
		func(c context.Context, fb Client) (string, error) { return fb.GenerateIntent(c, code) },
	)
}

func (r *ResilientClient) GenerateEmbedding(ctx context.Context, text string) ([]float32, error) {
	return executeWithRetry(ctx, r, opGenerateEmbedding,
		func(c context.Context) ([]float32, error) { return r.primary.GenerateEmbedding(c, text) },
		func(c context.Context, fb Client) ([]float32, error) { return fb.GenerateEmbedding(c, text) },
	)
}

func (r *ResilientClient) AnalyzeVideoFrames(ctx context.Context, frames [][]byte, script string) (AnalysisResult, error) {
	return executeWithRetry(ctx, r, opAnalyzeVideoFrames,
		func(c context.Context) (AnalysisResult, error) {
			return r.primary.AnalyzeVideoFrames(c, frames, script)
		},
		func(c context.Context, fb Client) (AnalysisResult, error) {
			return fb.AnalyzeVideoFrames(c, frames, script)
		},
	)
}

func (r *ResilientClient) GenerateCompletion(ctx context.Context, prompt string, system string) (string, error) {
	return executeWithRetry(ctx, r, opGenerateCompletion,
		func(c context.Context) (string, error) { return r.primary.GenerateCompletion(c, prompt, system) },
		func(c context.Context, fb Client) (string, error) { return fb.GenerateCompletion(c, prompt, system) },
	)
}

func (r *ResilientClient) GenerateStructuredCompletion(ctx context.Context, messages []Message, tools []ToolDefinition) (StructuredCompletionResponse, error) {
	return r.GenerateStructuredCompletionWithOptions(ctx, messages, tools, StructuredCompletionOptions{})
}

func (r *ResilientClient) GenerateStructuredCompletionWithOptions(ctx context.Context, messages []Message, tools []ToolDefinition, opts StructuredCompletionOptions) (StructuredCompletionResponse, error) {
	return executeWithRetry(ctx, r, opGenerateStructuredCompletion,
		func(c context.Context) (StructuredCompletionResponse, error) {
			return StructuredCompletion(c, r.primary, messages, tools, opts)
		},
		func(c context.Context, fb Client) (StructuredCompletionResponse, error) {
			return StructuredCompletion(c, fb, messages, tools, opts)
		},
	)
}

func (r *ResilientClient) VerifyImage(ctx context.Context, image []byte, referenceImage []byte, textPrompt string) (AnalysisResult, error) {
	return executeWithRetry(ctx, r, opVerifyImage,
		func(c context.Context) (AnalysisResult, error) {
			return r.primary.VerifyImage(c, image, referenceImage, textPrompt)
		},
		func(c context.Context, fb Client) (AnalysisResult, error) {
			return fb.VerifyImage(c, image, referenceImage, textPrompt)
		},
	)
}

func (r *ResilientClient) DescribeImage(ctx context.Context, image []byte) (string, error) {
	return executeWithRetry(ctx, r, opDescribeImage,
		func(c context.Context) (string, error) { return r.primary.DescribeImage(c, image) },
		func(c context.Context, fb Client) (string, error) { return fb.DescribeImage(c, image) },
	)
}

func (r *ResilientClient) DescribeScene(ctx context.Context, frames [][]byte) (string, error) {
	return executeWithRetry(ctx, r, opDescribeScene,
		func(c context.Context) (string, error) { return r.primary.DescribeScene(c, frames) },
		func(c context.Context, fb Client) (string, error) { return fb.DescribeScene(c, frames) },
	)
}

func (r *ResilientClient) SemanticCompare(ctx context.Context, observedDescription string, expectedNarrative string) (float64, error) {
	return executeWithRetry(ctx, r, opSemanticCompare,
		func(c context.Context) (float64, error) {
			return r.primary.SemanticCompare(c, observedDescription, expectedNarrative)
		},
		func(c context.Context, fb Client) (float64, error) {
			return fb.SemanticCompare(c, observedDescription, expectedNarrative)
		},
	)
}

// StreamChatCompletion streams chunks from the primary (or fallback) StreamCompleter under breaker + concurrency control.
func (r *ResilientClient) StreamChatCompletion(ctx context.Context, req ChatCompletionRequest) (<-chan StreamChunk, error) {
	streamer, err := AsStreamCompleter(r.primary)
	if err != nil {
		return nil, err
	}
	cb := r.activeBreaker()
	if cb != nil {
		if allowErr := cb.Allow(); allowErr != nil {
			r.recordBreakerRejection(ctx, opStreamChatCompletion)
			return nil, allowErr
		}
	}
	release, slotErr := r.acquireSlot(ctx)
	if slotErr != nil {
		return nil, slotErr
	}
	rawCh, err := streamer.StreamChatCompletion(ctx, req)
	if err != nil {
		release()
		if cb != nil && !isNonRetryableLLMError(err) && ctx.Err() == nil {
			cb.RecordFailure()
		}
		return nil, r.wrapFailClosedError(err, cb)
	}
	out := make(chan StreamChunk, sseStreamChannelCap)
	goroutinelabels.NewGoroutine("llm_resilient_stream", "forward resilient stream chunks").StartSimple(func() {
		defer close(out)
		defer release()
		hadErr := false
		for chunk := range rawCh {
			if chunk.Err != nil {
				hadErr = true
			}
			if !sendStreamChunk(ctx, out, chunk) {
				return
			}
		}
		if cb != nil {
			if hadErr {
				cb.RecordFailure()
			} else if ctx.Err() == nil {
				cb.RecordSuccess()
			}
		}
	})
	return out, nil
}

// SubmitAsync starts a cancellable asynchronous completion routed through ResilientClient.
func (r *ResilientClient) SubmitAsync(ctx context.Context, req ChatCompletionRequest) (*InvocationHandle, error) {
	return submitAsyncWithClient(ctx, r, r.provider, r.model, req)
}
