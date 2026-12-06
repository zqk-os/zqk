package llm

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/telemetry"
)

const (
	defaultResilientRetries    = 3
	defaultResilientRetryDelay = 1 * time.Second

	opGenerateIntent               = "generate_intent"
	opGenerateEmbedding            = "generate_embedding"
	opAnalyzeVideoFrames           = "analyze_video_frames"
	opGenerateCompletion           = "generate_completion"
	opGenerateStructuredCompletion = "generate_structured_completion"
	opVerifyImage                  = "verify_image"
	opDescribeImage                = "describe_image"
	opDescribeScene                = "describe_scene"
	opSemanticCompare              = "semantic_compare"
)

// ResilientClient wraps primary and secondary clients to handle request timeout and fallback.
// When secondary is nil, StaticMockClient is used after retries (offline mock fallback).
// TRACK: follow-up in kernel backlog
type ResilientClient struct {
	primary           Client
	secondary         Client
	timeout           time.Duration
	timeoutSource     string
	provider          string
	model             string
	telemetryMgr      *telemetry.Manager
	maxRetries        int
	retryDelay        time.Duration
	allowMockFallback bool
}

// NewResilientClient creates a new ResilientClient with mock fallback when secondary is unset.
func NewResilientClient(primary Client, secondary Client, timeout time.Duration) *ResilientClient {
	return &ResilientClient{
		primary:           primary,
		secondary:         secondary,
		timeout:           timeout,
		timeoutSource:     TimeoutSourceDefault,
		maxRetries:        defaultResilientRetries,
		retryDelay:        defaultResilientRetryDelay,
		allowMockFallback: true,
	}
}

// SetAllowMockFallback controls whether transport failures fall back to StaticMockClient.
// Fail-closed execution paths must disable mock fallback so real transport errors surface.
func (r *ResilientClient) SetAllowMockFallback(allow bool) {
	if r != nil {
		r.allowMockFallback = allow
	}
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

// WithTelemetryManager overrides the telemetry manager used for latency and timeout metrics.
func (r *ResilientClient) WithTelemetryManager(mgr *telemetry.Manager) *ResilientClient {
	if r == nil {
		return nil
	}
	r.telemetryMgr = mgr
	return r
}

func (r *ResilientClient) metricsManager() *telemetry.Manager {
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

// isNonRetryableLLMError is true for client payload faults (HTTP 400 /
// invalid_request). Retrying the same messages cannot help, and falling
// through to static_mock produces a no-tool-call "success" that parks the
// seat-worker for missing mutation evidence.
// reject omitted/nil content and mock fallback is scoped to transport only.
func isNonRetryableLLMError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "status=400") ||
		strings.Contains(s, "invalid_request_error") ||
		strings.Contains(s, "invalid message content type")
}

func (r *ResilientClient) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if r.timeout > 0 {
		return context.WithTimeout(ctx, r.timeout)
	}
	return ctx, func() {}
}

func (r *ResilientClient) fallback() Client {
	if r.secondary != nil {
		return r.secondary
	}
	if r.allowMockFallback {
		return StaticMockClient{}
	}
	return nil
}

func executeWithRetry[T any](ctx context.Context, r *ResilientClient, operation string, action func(context.Context) (T, error), fallbackAction func(context.Context) (T, error)) (T, error) {
	var err error
	var res T

	retries := r.maxRetries
	if retries == 0 {
		retries = defaultResilientRetries
	}
	delay := r.retryDelay
	if delay == 0 {
		delay = defaultResilientRetryDelay
	}

	hitDeadline := false
	for i := 0; i < retries; i++ {
		tCtx, cancel := r.withTimeout(ctx)
		start := time.Now()
		res, err = action(tCtx)
		elapsed := time.Since(start)
		attemptErr := tCtx.Err()
		cancel()

		if err == nil {
			r.recordAttemptMetrics(ctx, operation, elapsed, metricOutcomeSuccess)
			return res, nil
		}

		if isDeadlineOrTimeoutError(ctx, tCtx, err) || errors.Is(attemptErr, context.DeadlineExceeded) {
			hitDeadline = true
			r.recordAttemptMetrics(ctx, operation, elapsed, metricOutcomeTimeout)
			err = r.wrapDeadlineError(ctx, tCtx, err)
			// If the parent context itself expired or was cancelled, retrying cannot succeed.
			if ctx.Err() != nil {
				return res, err
			}
			// Without a secondary provider, fail closed with the actionable deadline error
			// instead of masking a timeout with StaticMockClient.
			if r.secondary == nil {
				return res, err
			}
		} else {
			r.recordAttemptMetrics(ctx, operation, elapsed, metricOutcomeError)
			if ctx.Err() != nil {
				if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
					return res, cause
				}
				return res, ctx.Err()
			}
		}

		if isNonRetryableLLMError(err) {
			break
		}

		if i < retries-1 {
			retryTimer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				if !retryTimer.Stop() {
					select {
					case <-retryTimer.C:
					default:
					}
				}
				if isDeadlineOrTimeoutError(ctx, tCtx, ctx.Err()) {
					return res, r.wrapDeadlineError(ctx, tCtx, ctx.Err())
				}
				if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
					return res, cause
				}
				return res, ctx.Err()
			case <-retryTimer.C:
			}
		}
	}

	canFallback := err != nil && fallbackAction != nil && r.fallback() != nil && !isNonRetryableLLMError(err)
	if hitDeadline && r.secondary == nil {
		canFallback = false
	}
	if canFallback {
		logger := logging.GetLogger()
		kind := "secondary"
		if r.secondary == nil {
			kind = "static_mock"
		}
		logging.FluentEvent(logger).Error("Primary LLM client failed, falling back", err).
			String("fallback", kind).
			Log()
		return fallbackAction(ctx)
	}

	return res, err
}

func (r *ResilientClient) GenerateIntent(ctx context.Context, code string) (string, error) {
	return executeWithRetry(ctx, r, opGenerateIntent,
		func(c context.Context) (string, error) { return r.primary.GenerateIntent(c, code) },
		func(c context.Context) (string, error) {
			fb := r.fallback()
			if fb == nil {
				return "", errfmt.Errorf("no LLM fallback configured")
			}
			return fb.GenerateIntent(c, code)
		},
	)
}

func (r *ResilientClient) GenerateEmbedding(ctx context.Context, text string) ([]float32, error) {
	return executeWithRetry(ctx, r, opGenerateEmbedding,
		func(c context.Context) ([]float32, error) { return r.primary.GenerateEmbedding(c, text) },
		func(c context.Context) ([]float32, error) {
			fb := r.fallback()
			if fb == nil {
				return nil, errfmt.Errorf("no LLM fallback configured")
			}
			return fb.GenerateEmbedding(c, text)
		},
	)
}

func (r *ResilientClient) AnalyzeVideoFrames(ctx context.Context, frames [][]byte, script string) (AnalysisResult, error) {
	return executeWithRetry(ctx, r, opAnalyzeVideoFrames,
		func(c context.Context) (AnalysisResult, error) {
			return r.primary.AnalyzeVideoFrames(c, frames, script)
		},
		func(c context.Context) (AnalysisResult, error) {
			fb := r.fallback()
			if fb == nil {
				return AnalysisResult{}, errfmt.Errorf("no LLM fallback configured")
			}
			return fb.AnalyzeVideoFrames(c, frames, script)
		},
	)
}

func (r *ResilientClient) GenerateCompletion(ctx context.Context, prompt string, system string) (string, error) {
	return executeWithRetry(ctx, r, opGenerateCompletion,
		func(c context.Context) (string, error) { return r.primary.GenerateCompletion(c, prompt, system) },
		func(c context.Context) (string, error) {
			fb := r.fallback()
			if fb == nil {
				return "", errfmt.Errorf("no LLM fallback configured")
			}
			return fb.GenerateCompletion(c, prompt, system)
		},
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
		func(c context.Context) (StructuredCompletionResponse, error) {
			fb := r.fallback()
			if fb == nil {
				return StructuredCompletionResponse{}, errfmt.Errorf("no LLM fallback configured")
			}
			return StructuredCompletion(c, fb, messages, tools, opts)
		},
	)
}

func (r *ResilientClient) VerifyImage(ctx context.Context, image []byte, referenceImage []byte, textPrompt string) (AnalysisResult, error) {
	return executeWithRetry(ctx, r, opVerifyImage,
		func(c context.Context) (AnalysisResult, error) {
			return r.primary.VerifyImage(c, image, referenceImage, textPrompt)
		},
		func(c context.Context) (AnalysisResult, error) {
			fb := r.fallback()
			if fb == nil {
				return AnalysisResult{}, errfmt.Errorf("no LLM fallback configured")
			}
			return fb.VerifyImage(c, image, referenceImage, textPrompt)
		},
	)
}

func (r *ResilientClient) DescribeImage(ctx context.Context, image []byte) (string, error) {
	return executeWithRetry(ctx, r, opDescribeImage,
		func(c context.Context) (string, error) { return r.primary.DescribeImage(c, image) },
		func(c context.Context) (string, error) {
			fb := r.fallback()
			if fb == nil {
				return "", errfmt.Errorf("no LLM fallback configured")
			}
			return fb.DescribeImage(c, image)
		},
	)
}

func (r *ResilientClient) DescribeScene(ctx context.Context, frames [][]byte) (string, error) {
	return executeWithRetry(ctx, r, opDescribeScene,
		func(c context.Context) (string, error) { return r.primary.DescribeScene(c, frames) },
		func(c context.Context) (string, error) {
			fb := r.fallback()
			if fb == nil {
				return "", errfmt.Errorf("no LLM fallback configured")
			}
			return fb.DescribeScene(c, frames)
		},
	)
}

func (r *ResilientClient) SemanticCompare(ctx context.Context, observedDescription string, expectedNarrative string) (float64, error) {
	return executeWithRetry(ctx, r, opSemanticCompare,
		func(c context.Context) (float64, error) {
			return r.primary.SemanticCompare(c, observedDescription, expectedNarrative)
		},
		func(c context.Context) (float64, error) {
			fb := r.fallback()
			if fb == nil {
				return 0, errfmt.Errorf("no LLM fallback configured")
			}
			return fb.SemanticCompare(c, observedDescription, expectedNarrative)
		},
	)
}
