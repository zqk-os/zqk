package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/telemetry"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type stubNetError struct {
	msg     string
	timeout bool
}

func (e stubNetError) Error() string   { return e.msg }
func (e stubNetError) Timeout() bool   { return e.timeout }
func (e stubNetError) Temporary() bool { return false }

type delegatingStubClient struct {
	name      string
	intentErr error
	embedErr  error
	videoErr  error
	verifyErr error
	imgErr    error
	sceneErr  error
	cmpErr    error
	compOut   string
	compErr   error
}

func (d *delegatingStubClient) ProviderName() string { return d.name }

func (d *delegatingStubClient) GenerateIntent(_ context.Context, code string) (string, error) {
	if d.intentErr != nil {
		return "", d.intentErr
	}
	return "intent:" + code, nil
}

func (d *delegatingStubClient) GenerateEmbedding(_ context.Context, _ string) ([]float32, error) {
	if d.embedErr != nil {
		return nil, d.embedErr
	}
	return []float32{0.5, 0.5}, nil
}

func (d *delegatingStubClient) AnalyzeVideoFrames(_ context.Context, _ [][]byte, _ string) (AnalysisResult, error) {
	if d.videoErr != nil {
		return AnalysisResult{}, d.videoErr
	}
	return AnalysisResult{Summary: "video-ok"}, nil
}

func (d *delegatingStubClient) GenerateCompletion(_ context.Context, prompt, _ string) (string, error) {
	if d.compErr != nil {
		return "", d.compErr
	}
	if d.compOut != "" {
		return d.compOut, nil
	}
	return "comp:" + prompt, nil
}

func (d *delegatingStubClient) GenerateStructuredCompletion(_ context.Context, _ []Message, _ []ToolDefinition) (StructuredCompletionResponse, error) {
	return StructuredCompletionResponse{Content: "struct-ok"}, nil
}

func (d *delegatingStubClient) VerifyImage(_ context.Context, _, _ []byte, _ string) (AnalysisResult, error) {
	if d.verifyErr != nil {
		return AnalysisResult{}, d.verifyErr
	}
	return AnalysisResult{Summary: "verify-ok"}, nil
}

func (d *delegatingStubClient) DescribeImage(_ context.Context, _ []byte) (string, error) {
	if d.imgErr != nil {
		return "", d.imgErr
	}
	return "img-ok", nil
}

func (d *delegatingStubClient) DescribeScene(_ context.Context, _ [][]byte) (string, error) {
	if d.sceneErr != nil {
		return "", d.sceneErr
	}
	return "scene-ok", nil
}

func (d *delegatingStubClient) SemanticCompare(_ context.Context, _, _ string) (float64, error) {
	if d.cmpErr != nil {
		return 0, d.cmpErr
	}
	return 0.91, nil
}

func TestResilientClient_SubmitAsync_StreamAndSync(t *testing.T) {
	t.Parallel()

	// 1. Streaming primary via ResilientClient.SubmitAsync.
	streamPrimary := &releaseCoverageStreamClient{
		chunks: []StreamChunk{
			{Delta: "hello "},
			{Delta: "async", Usage: &TokenUsage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}, Done: true},
		},
	}
	rcStream := NewResilientClient(streamPrimary, nil, time.Second).
		WithMetadata("local-stream", "qwen-test", TimeoutSourceDefaultLocal)

	handle, err := rcStream.SubmitAsync(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		t.Fatalf("SubmitAsync(stream) failed: %v", err)
	}
	res, err := handle.Result(context.Background())
	if err != nil {
		t.Fatalf("Result(stream) failed: %v", err)
	}
	if res.Content != "hello async" || res.Provider != "local-stream" || res.Model != "qwen-test" {
		t.Fatalf("unexpected async stream result: %+v", res)
	}
	if res.Usage.TotalTokens != 5 {
		t.Fatalf("unexpected async stream usage: %+v", res.Usage)
	}

	// 2. Non-streaming primary falls back to StreamChatCompletion ErrCapabilityUnsupported.
	syncPrimary := &delegatingStubClient{name: "sync-only", compOut: "sync-answer"}
	rcSync := NewResilientClient(syncPrimary, nil, time.Second).
		WithMetadata("sync-only", "sync-model", TimeoutSourceDefaultLocal)
	hSync, err := rcSync.SubmitAsync(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "hello"}},
	})
	if err != nil {
		t.Fatalf("SubmitAsync(sync) failed: %v", err)
	}
	_, err = hSync.Result(context.Background())
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("expected ErrCapabilityUnsupported for non-streaming ResilientClient primary, got %v", err)
	}

	// 3. Negative boundary: pre-canceled context fails closed immediately.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := rcStream.SubmitAsync(canceledCtx, ChatCompletionRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on pre-canceled SubmitAsync, got %v", err)
	}
}

func TestResilientClient_NilGuardsAndMetadataAccessors(t *testing.T) {
	t.Parallel()

	var nilRC *ResilientClient
	nilRC.SetAllowMockFallback(true)
	if nilRC.WithEndpoint("http://127.0.0.1:8080") != nil {
		t.Fatal("nil WithEndpoint must return nil")
	}
	if nilRC.WithCircuitBreaker(nil) != nil {
		t.Fatal("nil WithCircuitBreaker must return nil")
	}
	if nilRC.WithFallbacks(StaticMockClient{}) != nil {
		t.Fatal("nil WithFallbacks must return nil")
	}
	if nilRC.WithMaxConcurrent(2) != nil {
		t.Fatal("nil WithMaxConcurrent must return nil")
	}
	if nilRC.WithTotalDeadline(time.Second) != nil {
		t.Fatal("nil WithTotalDeadline must return nil")
	}
	if nilRC.WithMetadata("p", "m", "s") != nil {
		t.Fatal("nil WithMetadata must return nil")
	}
	if nilRC.WithTelemetryManager(nil) != nil {
		t.Fatal("nil WithTelemetryManager must return nil")
	}
	if nilRC.ProviderName() != "" {
		t.Fatalf("nil ProviderName = %q, want empty", nilRC.ProviderName())
	}
	if nilRC.activeBreaker() != nil {
		t.Fatal("nil activeBreaker must be nil")
	}
	rel, err := nilRC.acquireSlot(context.Background())
	if err != nil {
		t.Fatalf("nil acquireSlot error: %v", err)
	}
	rel()

	// ProviderName falls back to primary label when provider is unset.
	stub := &delegatingStubClient{name: "custom-primary"}
	rc := NewResilientClient(stub, nil, time.Second)
	if got := rc.ProviderName(); got != "custom-primary" {
		t.Fatalf("ProviderName() = %q, want custom-primary", got)
	}
	rc.WithMetadata("override-provider", "m1", TimeoutSourceFlag)
	if got := rc.ProviderName(); got != "override-provider" {
		t.Fatalf("ProviderName() after metadata = %q, want override-provider", got)
	}
	if rc.WithMaxConcurrent(0) != rc {
		t.Fatal("WithMaxConcurrent(0) should be no-op returning receiver")
	}
	if sem := getEndpointSemaphore("http://127.0.0.1:19991", 0); cap(sem) != defaultSemLimit {
		t.Fatalf("default semaphore cap = %d, want %d", cap(sem), defaultSemLimit)
	}
}

func TestServerNotListeningError_Methods(t *testing.T) {
	t.Parallel()

	cause := syscall.ECONNREFUSED
	cases := []struct {
		name string
		err  *ServerNotListeningError
		want string
	}{
		{
			name: "empty address no cause",
			err:  &ServerNotListeningError{},
			want: "no model server is listening at configured endpoint",
		},
		{
			name: "address and cause without breaker state",
			err:  &ServerNotListeningError{Address: "127.0.0.1:11434", Cause: cause},
			want: "no model server is listening at 127.0.0.1:11434",
		},
		{
			name: "address breaker state and cause",
			err:  &ServerNotListeningError{Address: "127.0.0.1:11434", BreakerState: CircuitOpen, Cause: cause},
			want: "circuit_breaker=open",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if msg := tc.err.Error(); !strings.Contains(msg, tc.want) {
				t.Fatalf("Error() = %q, missing %q", msg, tc.want)
			}
			if !errors.Is(tc.err, ErrServerNotListening) {
				t.Fatal("expected errors.Is(err, ErrServerNotListening) == true")
			}
			if errors.Is(tc.err, ErrCircuitOpen) {
				t.Fatal("expected errors.Is(err, ErrCircuitOpen) == false")
			}
			if tc.err.Cause != nil && !errors.Is(tc.err, cause) {
				t.Fatalf("expected Unwrap to expose %v", cause)
			}
		})
	}
}

func TestResilientClient_BackoffAndTotalDeadline(t *testing.T) {
	t.Parallel()

	// Default retryDelay / maxRetryDelay / crypto jitter and cap.
	rc := &ResilientClient{}
	d0 := rc.computeBackoff(0, nil)
	if d0 < defaultResilientRetryDelay/2 || d0 > defaultResilientRetryDelay {
		t.Fatalf("attempt 0 backoff = %v, out of jitter range", d0)
	}
	rcCap := &ResilientClient{
		retryDelay:    5 * time.Millisecond,
		maxRetryDelay: 12 * time.Millisecond,
		jitterFn:      func(d time.Duration) time.Duration { return d },
	}
	if got := rcCap.computeBackoff(4, nil); got != 12*time.Millisecond {
		t.Fatalf("capped backoff = %v, want 12ms", got)
	}

	// TotalDeadline bounds retries and aborts backoff wait cleanly.
	var calls atomic.Int32
	primary := &MockLLMClient{
		GenerateCompletionFunc: func(ctx context.Context, _, _ string) (string, error) {
			calls.Add(1)
			return "", errors.New("transient 503")
		},
	}
	bounded := NewResilientClient(primary, nil, time.Second).
		WithTotalDeadline(25*time.Millisecond).
		WithMetadata("local", "m", TimeoutSourceFlag)
	bounded.maxRetries = 5
	bounded.retryDelay = 200 * time.Millisecond
	bounded.jitterFn = func(d time.Duration) time.Duration { return d }

	_, err := bounded.GenerateCompletion(context.Background(), "hello", "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded when totalDeadline fires during backoff, got %v", err)
	}
	if calls.Load() >= 5 {
		t.Fatalf("calls = %d, expected totalDeadline to stop retries before maxRetries=5", calls.Load())
	}

	// Cancel with custom cause during retry backoff surfaces cause verbatim.
	parentCtx, cancelCause := context.WithCancelCause(context.Background())
	customCause := errors.New("operator halted retry backoff")
	var backoffCalls atomic.Int32
	cancelPrimary := &MockLLMClient{
		GenerateCompletionFunc: func(_ context.Context, _, _ string) (string, error) {
			if backoffCalls.Add(1) == 1 {
				time.AfterFunc(10*time.Millisecond, func() { cancelCause(customCause) })
			}
			return "", errors.New("temporary glitch")
		},
	}
	rcCancel := NewResilientClient(cancelPrimary, nil, time.Second)
	rcCancel.maxRetries = 3
	rcCancel.retryDelay = 200 * time.Millisecond
	rcCancel.jitterFn = func(d time.Duration) time.Duration { return d }

	_, err = rcCancel.GenerateCompletion(parentCtx, "hello", "")
	if !errors.Is(err, customCause) {
		t.Fatalf("expected custom cancel cause %v, got %v", customCause, err)
	}
}

func TestResilientClient_AllOperationsAndExhaustedFallbacks(t *testing.T) {
	t.Parallel()

	primary := &delegatingStubClient{name: "primary"}
	rc := NewResilientClient(primary, nil, time.Second).
		WithEndpoint("http://127.0.0.1:18888/v1")
	rc.maxRetries = 0 // exercise default fallback when <= 0
	rc.retryDelay = time.Millisecond

	ctx := context.Background()
	if out, err := rc.GenerateIntent(ctx, "fn"); err != nil || out != "intent:fn" {
		t.Fatalf("GenerateIntent = (%q, %v)", out, err)
	}
	if emb, err := rc.GenerateEmbedding(ctx, "txt"); err != nil || len(emb) != 2 {
		t.Fatalf("GenerateEmbedding = (%v, %v)", emb, err)
	}
	if res, err := rc.AnalyzeVideoFrames(ctx, nil, "s"); err != nil || res.Summary != "video-ok" {
		t.Fatalf("AnalyzeVideoFrames = (%+v, %v)", res, err)
	}
	if res, err := rc.VerifyImage(ctx, nil, nil, "p"); err != nil || res.Summary != "verify-ok" {
		t.Fatalf("VerifyImage = (%+v, %v)", res, err)
	}
	if out, err := rc.DescribeImage(ctx, nil); err != nil || out != "img-ok" {
		t.Fatalf("DescribeImage = (%q, %v)", out, err)
	}
	if out, err := rc.DescribeScene(ctx, nil); err != nil || out != "scene-ok" {
		t.Fatalf("DescribeScene = (%q, %v)", out, err)
	}
	if score, err := rc.SemanticCompare(ctx, "a", "b"); err != nil || score != 0.91 {
		t.Fatalf("SemanticCompare = (%v, %v)", score, err)
	}

	// All fallbacks fail -> combined error naming primary and last_fallback.
	failErr := errors.New("upstream 502")
	failingPrimary := &delegatingStubClient{
		intentErr: failErr,
		embedErr:  failErr,
		videoErr:  failErr,
		verifyErr: failErr,
		imgErr:    failErr,
		sceneErr:  failErr,
		cmpErr:    failErr,
	}
	failingFallback := &delegatingStubClient{
		intentErr: errors.New("fallback-down"),
		embedErr:  errors.New("fallback-down"),
		videoErr:  errors.New("fallback-down"),
		verifyErr: errors.New("fallback-down"),
		imgErr:    errors.New("fallback-down"),
		sceneErr:  errors.New("fallback-down"),
		cmpErr:    errors.New("fallback-down"),
	}
	rcFail := NewResilientClient(failingPrimary, failingFallback, time.Second)
	rcFail.maxRetries = 1
	rcFail.retryDelay = time.Millisecond

	if _, err := rcFail.GenerateIntent(ctx, "fn"); err == nil || !strings.Contains(err.Error(), "all LLM providers failed") {
		t.Fatalf("expected combined fallback error for GenerateIntent, got %v", err)
	}
	if _, err := rcFail.GenerateEmbedding(ctx, "txt"); err == nil || !strings.Contains(err.Error(), "all LLM providers failed") {
		t.Fatalf("expected combined fallback error for GenerateEmbedding, got %v", err)
	}
	if _, err := rcFail.AnalyzeVideoFrames(ctx, nil, "s"); err == nil {
		t.Fatal("expected error for AnalyzeVideoFrames")
	}
	if _, err := rcFail.VerifyImage(ctx, nil, nil, "p"); err == nil {
		t.Fatal("expected error for VerifyImage")
	}
	if _, err := rcFail.DescribeImage(ctx, nil); err == nil {
		t.Fatal("expected error for DescribeImage")
	}
	if _, err := rcFail.DescribeScene(ctx, nil); err == nil {
		t.Fatal("expected error for DescribeScene")
	}
	if _, err := rcFail.SemanticCompare(ctx, "a", "b"); err == nil {
		t.Fatal("expected error for SemanticCompare")
	}
}

func TestResilientClient_StreamBreakerOpenAndSlotCancel(t *testing.T) {
	t.Parallel()

	cb := NewCircuitBreaker("http://127.0.0.1:18889", CircuitBreakerConfig{
		FailureThreshold: 1,
		ResetTimeout:     time.Minute,
	})
	cb.RecordFailure() // open immediately

	primary := &releaseCoverageStreamClient{chunks: []StreamChunk{{Delta: "ok", Done: true}}}
	rc := NewResilientClient(primary, nil, time.Second).
		WithCircuitBreaker(cb).
		WithTelemetryManager(telemetry.GlobalManager())

	if _, err := rc.StreamChatCompletion(context.Background(), ChatCompletionRequest{}); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen from StreamChatCompletion, got %v", err)
	}

	// Saturated semaphore + canceled context rejects before starting stream.
	rcSem := NewResilientClient(primary, nil, time.Second).WithMaxConcurrent(1)
	rcSem.sem <- struct{}{}
	defer func() { <-rcSem.sem }()

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := rcSem.StreamChatCompletion(canceled, ChatCompletionRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled when stream semaphore saturated, got %v", err)
	}
}

func TestTimeoutError_IsLocalBaseURL_AndDeadlineClassifier(t *testing.T) {
	t.Parallel()

	// TimeoutError with zero duration and empty source defaults cleanly.
	teZero := &TimeoutError{}
	if msg := teZero.Error(); !strings.Contains(msg, TimeoutSourceDefault) {
		t.Fatalf("zero TimeoutError.Error() = %q, missing default source", msg)
	}
	if !errors.Is(teZero, context.DeadlineExceeded) {
		t.Fatal("TimeoutError with nil cause must unwrap to context.DeadlineExceeded")
	}

	customCause := errors.New("socket read timed out")
	teWithCause := &TimeoutError{Duration: 2 * time.Second, Source: TimeoutSourceConfig, Cause: customCause}
	if !errors.Is(teWithCause, customCause) {
		t.Fatalf("TimeoutError must unwrap to custom cause, got %v", teWithCause.Unwrap())
	}

	// wrapDeadlineError preserves an existing *TimeoutError unchanged.
	rc := NewResilientClient(StaticMockClient{}, nil, time.Second)
	if wrapped := rc.wrapDeadlineError(context.Background(), context.Background(), teWithCause); wrapped != teWithCause {
		t.Fatalf("wrapDeadlineError altered existing *TimeoutError: %v", wrapped)
	}

	// IsLocalBaseURL boundary matrix.
	urlCases := []struct {
		raw  string
		want bool
	}{
		{raw: "", want: false},
		{raw: "://invalid-url", want: false},
		{raw: "file:///tmp/model.gguf", want: false},
		{raw: "http://localhost:11434/v1", want: true},
		{raw: "http://127.0.0.1:8080/v1", want: true},
		{raw: "http://[::1]:11434/v1", want: true},
		{raw: "https://api.openai.com/v1", want: false},
		{raw: "http://192.168.1.50:8080/v1", want: false},
	}
	for _, tc := range urlCases {
		if got := IsLocalBaseURL(tc.raw); got != tc.want {
			t.Errorf("IsLocalBaseURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	// isDeadlineOrTimeoutError boundary matrix.
	canceledParent, cancelParent := context.WithCancel(context.Background())
	cancelParent()
	expiredParent, cancelExpiredParent := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpiredParent()
	expiredAttempt, cancelExpiredAttempt := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpiredAttempt()

	if isDeadlineOrTimeoutError(context.Background(), context.Background(), nil) {
		t.Fatal("nil error must not classify as timeout")
	}
	if isDeadlineOrTimeoutError(canceledParent, expiredAttempt, context.DeadlineExceeded) {
		t.Fatal("canceled parent context must not relabel as LLM deadline")
	}
	if !isDeadlineOrTimeoutError(context.Background(), context.Background(), context.DeadlineExceeded) {
		t.Fatal("context.DeadlineExceeded must classify as timeout")
	}
	if !isDeadlineOrTimeoutError(context.Background(), expiredAttempt, errors.New("eof")) {
		t.Fatal("expired attemptCtx must classify as timeout")
	}
	if !isDeadlineOrTimeoutError(expiredParent, context.Background(), errors.New("eof")) {
		t.Fatal("expired parentCtx must classify as timeout")
	}
	if !isDeadlineOrTimeoutError(context.Background(), context.Background(), stubNetError{msg: "i/o timeout", timeout: true}) {
		t.Fatal("net.Error with Timeout()==true must classify as timeout")
	}
	if isDeadlineOrTimeoutError(context.Background(), context.Background(), stubNetError{msg: "reset", timeout: false}) {
		t.Fatal("net.Error with Timeout()==false must not classify as timeout")
	}
}

func TestResolveEnvOrConfigTimeout_UnsetAndInvalidFallsClosed(t *testing.T) {
	t.Setenv(zqkenv.LLMTimeout().Name(), "not-a-duration")
	t.Setenv(TimeoutSourceEnvGeneric, "-5")

	d, src := ResolveEnvOrConfigTimeout()
	if d != 0 || src != "" {
		t.Fatalf("ResolveEnvOrConfigTimeout() = (%v, %q), want (0, \"\")", d, src)
	}
}

func TestToolBudget_EdgeAndNegativeBoundaries(t *testing.T) {
	t.Parallel()

	// trimContentToTokenBudget: <=0 budget, already fits, and multi-byte UTF-8 ceil shave.
	if s, trimmed := trimContentToTokenBudget("hello", 0); s != "" || !trimmed {
		t.Fatalf("zero budget trim = (%q, %v), want (\"\", true)", s, trimmed)
	}
	if s, trimmed := trimContentToTokenBudget("ok", 10); s != "ok" || trimmed {
		t.Fatalf("within budget trim = (%q, %v), want (\"ok\", false)", s, trimmed)
	}
	// Each CJK rune is 3 bytes: 4 runes = 12 bytes = 3 tokens, exceeding tokenBudget=1 (maxChars=4).
	cjk := strings.Repeat("漢", 10)
	trimmedCJK, didTrim := trimContentToTokenBudget(cjk, 1)
	if !didTrim || len([]rune(trimmedCJK)) != 3 {
		t.Fatalf("multi-byte UTF-8 shave = (%q, %v), want 3 runes", trimmedCJK, didTrim)
	}

	// trimToolCallArgs boundaries: empty/<=0, malformed JSON fitting vs overflowing, non-map JSON, tight JSON map.
	if out, ok := trimToolCallArgs("", 10); out != "" || ok {
		t.Fatalf("empty args = (%q, %v)", out, ok)
	}
	if out, ok := trimToolCallArgs(`{"a":1}`, 0); out != `{"a":1}` || ok {
		t.Fatalf("zero perCall = (%q, %v)", out, ok)
	}

	// Malformed non-JSON with generous budget -> wrapped in JSON string envelope.
	if out, ok := trimToolCallArgs("not valid json payload "+strings.Repeat("a", 40), 10); !ok || !json.Valid([]byte(out)) {
		t.Fatalf("malformed args wrap = (%q, %v), want valid JSON", out, ok)
	}
	// Malformed non-JSON with budget=1 -> wrapInJSONStringWithinBudget exceeds budget and falls back.
	if out, ok := trimToolCallArgs("not valid json payload", 1); !ok || out != `{"zqk_truncated":"1"}` {
		t.Fatalf("malformed tiny budget = (%q, %v), want compact fallback", out, ok)
	}

	// Valid JSON non-map (array) with normal vs tiny perCall.
	arrArgs := `["` + strings.Repeat("x", 120) + `"]`
	if out, ok := trimToolCallArgs(arrArgs, 25); !ok || !strings.Contains(out, truncationMarkerValue) {
		t.Fatalf("non-map args normal budget = (%q, %v)", out, ok)
	}
	if out, ok := trimToolCallArgs(arrArgs, 5); !ok || out != `{"zqk_truncated":"1"}` {
		t.Fatalf("non-map args tiny budget = (%q, %v)", out, ok)
	}

	// Valid JSON map with very tight perCall triggers compact "truncated" marker.
	mapArgs := `{"big":"` + strings.Repeat("z", 200) + `","k":1}`
	if out, ok := trimToolCallArgs(mapArgs, 10); !ok || !strings.Contains(out, `"truncated"`) || !json.Valid([]byte(out)) {
		t.Fatalf("tight map args = (%q, %v)", out, ok)
	}

	// enforceTotalBudget with empty-content messages and all-tool-call messages (cannot drop).
	budget := NewToolBudget()
	msgs := []Message{
		{Role: "assistant", Content: "", ToolCalls: []ToolCall{{Name: "t1", Arguments: `{"a":"1234567890"}`}}},
		{Role: "assistant", Content: "", ToolCalls: []ToolCall{{Name: "t2", Arguments: `{"b":"1234567890"}`}}},
	}
	res := budget.Apply(msgs, ToolBudgetLimits{MaxTokens: 2})
	if len(res.Kept) != 2 {
		t.Fatalf("messages with tool_calls must never be dropped, kept=%d", len(res.Kept))
	}
}

func TestResilientClient_ParentTimeoutDoesNotFallbackToMock(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
		}
	}))
	defer srv.Close()

	primary := NewOpenAIClient(context.Background(), &Config{
		Provider:  "local-openai",
		BaseURL:   srv.URL,
		APIKey:    "k",
		ChatModel: "m",
		Timeout:   20 * time.Millisecond,
	})
	rc := NewResilientClient(primary, nil, 20*time.Millisecond).
		WithMetadata("local-openai", "m", TimeoutSourceFlag)
	rc.SetAllowMockFallback(true)
	rc.maxRetries = 1

	_, err := rc.GenerateCompletion(context.Background(), "ping", "")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout with no real fallback must fail closed even when allowMockFallback=true, got %v", err)
	}
}
