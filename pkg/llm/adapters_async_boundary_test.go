package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type minimalReporter struct {
	name string
	caps []Capability
}

func (m minimalReporter) ProviderName() string       { return m.name }
func (m minimalReporter) Capabilities() []Capability { return m.caps }

func TestAnthropicAdapter_DefaultsAndURLs(t *testing.T) {
	adapter := AnthropicProviderAdapter{}
	if adapter.ID() != AnthropicProviderID {
		t.Fatalf("ID() = %q", adapter.ID())
	}
	if !adapter.Match("ANTHROPIC", "") || !adapter.Match("", "https://api.anthropic.com/v1") {
		t.Fatal("expected Match for provider name and canonical host")
	}
	if adapter.Match("openai", "://bad-url") || adapter.Match("openai", "https://example.com") {
		t.Fatal("unexpected Match for non-anthropic endpoint")
	}
	if !adapter.IsPublicCloud("https://api.anthropic.com") {
		t.Fatal("expected https://api.anthropic.com to be public cloud")
	}
	if adapter.IsPublicCloud("://bad-url") || adapter.IsPublicCloud("http://api.anthropic.com") || adapter.IsPublicCloud("http://127.0.0.1:8080") {
		t.Fatal("unexpected IsPublicCloud=true")
	}

	adapter.FillDefaults(nil)
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:9999")
	t.Setenv("ANTHROPIC_MODEL", "claude-env-model")
	t.Setenv("ANTHROPIC_API_KEY", "sk-env-key")
	cfgEnv := &Config{}
	adapter.FillDefaults(cfgEnv)
	if cfgEnv.Provider != AnthropicProviderID || cfgEnv.BaseURL != "http://127.0.0.1:9999" || cfgEnv.ChatModel != "claude-env-model" || cfgEnv.APIKey != "sk-env-key" {
		t.Fatalf("FillDefaults(env) = %+v", cfgEnv)
	}

	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ANTHROPIC_MODEL", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	cfgDef := &Config{}
	adapter.FillDefaults(cfgDef)
	if cfgDef.BaseURL != anthropicDefaultBaseURL || cfgDef.ChatModel != anthropicDefaultModel {
		t.Fatalf("FillDefaults(default) = %+v", cfgDef)
	}

	for _, tc := range []struct {
		base string
		want string
	}{
		{base: "http://127.0.0.1:8080", want: "http://127.0.0.1:8080/v1/messages"},
		{base: "http://127.0.0.1:8080/v1", want: "http://127.0.0.1:8080/v1/messages"},
		{base: "http://127.0.0.1:8080/v1/messages/", want: "http://127.0.0.1:8080/v1/messages"},
	} {
		c := NewAnthropicClient(context.Background(), &Config{BaseURL: tc.base, APIKey: "k"})
		if got := c.messagesURL(); got != tc.want {
			t.Errorf("messagesURL(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestAnthropicClient_MissingKeyAndUnsupportedCapabilities(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv("ANTHROPIC_MODEL", "")

	publicClient := NewAnthropicClient(context.Background(), &Config{
		Provider: AnthropicProviderID,
		BaseURL:  "https://api.anthropic.com",
		APIKey:   "",
	})
	if _, err := publicClient.GenerateCompletion(context.Background(), "hi", ""); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("expected missing ANTHROPIC_API_KEY error, got %v", err)
	}
	if _, err := publicClient.StreamChatCompletion(context.Background(), ChatCompletionRequest{}); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("expected missing ANTHROPIC_API_KEY stream error, got %v", err)
	}

	c := NewAnthropicClient(context.Background(), nil)
	ctx := context.Background()
	if _, err := c.AnalyzeVideoFrames(ctx, nil, ""); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AnalyzeVideoFrames err = %v", err)
	}
	if _, err := c.VerifyImage(ctx, nil, nil, ""); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("VerifyImage err = %v", err)
	}
	if _, err := c.DescribeImage(ctx, nil); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("DescribeImage err = %v", err)
	}
	if _, err := c.DescribeScene(ctx, nil); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("DescribeScene err = %v", err)
	}
	if _, err := c.SemanticCompare(ctx, "a", "b"); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("SemanticCompare err = %v", err)
	}
}

func newTestAnthropicClient(t *testing.T, handler http.HandlerFunc) *AnthropicClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewAnthropicClient(context.Background(), &Config{
		Provider:  AnthropicProviderID,
		BaseURL:   srv.URL,
		APIKey:    "sk-test",
		ChatModel: "claude-test",
	})
}

func TestAnthropicClient_StructuredAndIntentBoundaries(t *testing.T) {
	t.Parallel()

	emptyResp := false
	client := newTestAnthropicClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if emptyResp {
			if err := json.NewEncoder(w).Encode(map[string]any{"stop_reason": "max_tokens", "content": []any{}}); err != nil {
				t.Errorf("encode empty: %v", err)
			}
			return
		}
		resp := map[string]any{
			"id":          "msg_edge",
			"stop_reason": "end_turn",
			"content": []map[string]any{
				{"type": "text", "text": "intent-ok"},
				{"type": "tool_use", "id": "tu_1", "name": "noop"},
			},
			"usage": map[string]int{"input_tokens": 4, "output_tokens": 3},
		}
		if err := json.NewEncoder(w).Encode(resp); err != nil {
			t.Errorf("encode default: %v", err)
		}
	})

	intent, err := client.GenerateIntent(context.Background(), "func main() {}")
	if err != nil || intent != "intent-ok" {
		t.Fatalf("GenerateIntent = (%q, %v)", intent, err)
	}
	structured, err := client.GenerateStructuredCompletion(context.Background(), []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "u1"},
		{Role: "assistant", Content: "thinking", ToolCalls: []ToolCall{{ID: "t1", Name: "fn", Arguments: `{"x":1}`}}},
		{Role: "tool", ToolCallID: "t1", Content: "result"},
		{Role: "assistant", Content: "plain reply"},
	}, []ToolDefinition{{Name: "noop", Description: "no params"}})
	if err != nil || len(structured.ToolCalls) != 1 || structured.ToolCalls[0].Arguments != "{}" {
		t.Fatalf("structured = (%+v, %v)", structured, err)
	}

	emptyResp = true
	if _, err := client.GenerateCompletion(context.Background(), "hi", ""); err == nil || !strings.Contains(err.Error(), "empty content") {
		t.Fatalf("expected empty content error, got %v", err)
	}
}

func TestAnthropicClient_StreamErrorAndMalformedSSE(t *testing.T) {
	t.Parallel()

	returnErr := true
	client := newTestAnthropicClient(t, func(w http.ResponseWriter, r *http.Request) {
		if returnErr {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			if _, err := w.Write([]byte("rate limited")); err != nil {
				t.Errorf("write 429: %v", err)
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		lines := []string{
			"data: not-json",
			`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`,
			"data: [DONE]",
			`data: {"type":"message_stop"}`,
		}
		for _, l := range lines {
			if _, err := fmt.Fprintln(w, l); err != nil {
				t.Errorf("write sse: %v", err)
			}
		}
	})

	_, err := client.StreamChatCompletion(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "u"}},
	})
	var httpErr *HTTPStatusError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusTooManyRequests || httpErr.RetryAfter != 2*time.Second {
		t.Fatalf("expected HTTPStatusError 429 with 2s RetryAfter, got %v", err)
	}

	returnErr = false
	ch, err := client.StreamChatCompletion(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "stream"}},
	})
	if err != nil {
		t.Fatalf("StreamChatCompletion failed: %v", err)
	}
	var sb strings.Builder
	for chunk := range ch {
		sb.WriteString(chunk.Delta)
	}
	if sb.String() != "hi" {
		t.Fatalf("streamed = %q, want hi", sb.String())
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.StreamChatCompletion(canceled, ChatCompletionRequest{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestDefaultAsyncInvoker_NilSyncAndCancel(t *testing.T) {
	t.Parallel()

	var nilHandle *InvocationHandle
	nilHandle.Cancel()
	if _, err := nilHandle.Result(context.Background()); err == nil {
		t.Fatal("nil handle Result must return error")
	}

	var nilInvoker *DefaultAsyncInvoker
	if _, err := nilInvoker.SubmitAsync(context.Background(), ChatCompletionRequest{}); err == nil {
		t.Fatal("nil DefaultAsyncInvoker must fail closed")
	}
	if _, err := NewAsyncInvoker(nil, "p", "m").SubmitAsync(context.Background(), ChatCompletionRequest{}); err == nil {
		t.Fatal("DefaultAsyncInvoker with nil client must fail closed")
	}

	stub := &delegatingStubClient{name: "sync-stub", compOut: "sync-ok"}
	h, err := NewAsyncInvoker(stub, "sync-stub", "sync-m").SubmitAsync(context.Background(), ChatCompletionRequest{
		Messages: []Message{
			{Role: "system", Content: "be helpful"},
			{Role: "user", Content: "ping"},
		},
	})
	if err != nil {
		t.Fatalf("DefaultAsyncInvoker.SubmitAsync failed: %v", err)
	}
	res, err := h.Result(context.Background())
	if err != nil || res.Content != "sync-ok" || res.Model != "sync-m" {
		t.Fatalf("DefaultAsyncInvoker result = (%+v, %v)", res, err)
	}

	blockingPrimary := &MockLLMClient{
		GenerateCompletionFunc: func(ctx context.Context, _, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	}
	hBlock, err := NewAsyncInvoker(blockingPrimary, "block", "m").SubmitAsync(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "wait"}},
	})
	if err != nil {
		t.Fatalf("SubmitAsync(blocking) failed: %v", err)
	}
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancelWait()
	if _, err := hBlock.Result(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected waitCtx deadline error, got %v", err)
	}
}

func TestOpenAIClient_StreamBoundariesAndSSECancel(t *testing.T) {
	t.Parallel()

	temp := 0.2
	topP := 0.9
	returnErr := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if returnErr {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			if _, err := w.Write([]byte("slow down")); err != nil {
				t.Errorf("write 429: %v", err)
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		lines := []string{
			": comment line",
			"data: ",
			"data: {broken",
			`data: {"choices":[{"delta":{"content":"ok"}}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`,
			"data: [DONE]",
		}
		for _, l := range lines {
			if _, err := fmt.Fprintln(w, l); err != nil {
				t.Errorf("write sse: %v", err)
			}
		}
	}))
	defer srv.Close()

	oa := NewOpenAIClient(context.Background(), &Config{
		Provider:    "openai",
		BaseURL:     srv.URL,
		APIKey:      "k",
		ChatModel:   "gpt-test",
		Temperature: &temp,
		TopP:        &topP,
	})
	ch, err := oa.StreamChatCompletion(context.Background(), ChatCompletionRequest{
		System:   "sys",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("OpenAI StreamChatCompletion failed: %v", err)
	}
	var gotDelta string
	var gotUsage *TokenUsage
	for chunk := range ch {
		gotDelta += chunk.Delta
		if chunk.Usage != nil {
			gotUsage = chunk.Usage
		}
	}
	if gotDelta != "ok" || gotUsage == nil || gotUsage.TotalTokens != 3 {
		t.Fatalf("got delta=%q usage=%+v", gotDelta, gotUsage)
	}

	returnErr = true
	_, err = oa.StreamChatCompletion(context.Background(), ChatCompletionRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	var httpErr *HTTPStatusError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusTooManyRequests || httpErr.RetryAfter != 3*time.Second {
		t.Fatalf("expected 429 with 3s RetryAfter, got %v", err)
	}

	oaNoKey := NewOpenAIClient(context.Background(), &Config{BaseURL: "https://api.openai.com/v1"})
	if _, err := oaNoKey.StreamChatCompletion(context.Background(), ChatCompletionRequest{}); err == nil {
		t.Fatal("expected missing APIKey stream error")
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := forEachSSEDataLine(canceled, strings.NewReader("data: hello\n"), false, func(string) bool { return true }); !errors.Is(err, context.Canceled) {
		t.Fatalf("forEachSSEDataLine canceled err = %v", err)
	}
}

func TestCapabilities_GuardsAndErrorFormatting(t *testing.T) {
	t.Parallel()

	if msg := (&CapabilityUnsupportedError{Capability: CapabilityTools}).Error(); !strings.Contains(msg, "provider does not support") {
		t.Fatalf("empty provider error = %q", msg)
	}
	if msg := (&CapabilityUnsupportedError{Provider: "anthropic", Capability: CapabilityVision}).Error(); !strings.Contains(msg, "anthropic") {
		t.Fatalf("named provider error = %q", msg)
	}
	if got := providerLabel(nil); got != "nil" {
		t.Fatalf("providerLabel(nil) = %q", got)
	}
	if got := providerLabel(struct{}{}); got != "struct {}" {
		t.Fatalf("providerLabel(struct{}{}) = %q", got)
	}
	if got := providerLabel(NewResilientClient(&delegatingStubClient{name: "inner"}, nil, time.Second)); got != "inner" {
		t.Fatalf("providerLabel(resilient) = %q", got)
	}

	noCaps := minimalReporter{name: "minimal", caps: []Capability{}}
	if _, err := AsTextCompleter(nil); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsTextCompleter(nil) = %v", err)
	}
	if _, err := AsTextCompleter(noCaps); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsTextCompleter(noCaps) = %v", err)
	}
	if _, err := AsTextCompleter(struct{}{}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsTextCompleter(struct{}{}) = %v", err)
	}
	if _, err := AsToolCaller(nil); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsToolCaller(nil) = %v", err)
	}
	if _, err := AsToolCaller(noCaps); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsToolCaller(noCaps) = %v", err)
	}
	if _, err := AsToolCaller(struct{}{}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsToolCaller(struct{}{}) = %v", err)
	}
	if _, err := AsToolCaller(StaticMockClient{}); err != nil {
		t.Fatalf("AsToolCaller(StaticMockClient) = %v", err)
	}
	if _, err := AsEmbedder(nil); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsEmbedder(nil) = %v", err)
	}
	if _, err := AsEmbedder(struct{}{}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsEmbedder(struct{}{}) = %v", err)
	}
	if _, err := AsEmbedder(StaticMockClient{}); err != nil {
		t.Fatalf("AsEmbedder(StaticMockClient) = %v", err)
	}
	if _, err := AsStreamCompleter(noCaps); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsStreamCompleter(noCaps) = %v", err)
	}
	if _, err := AsAsyncInvoker(noCaps); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("AsAsyncInvoker(noCaps) = %v", err)
	}
	if _, err := AsAsyncInvoker(NewAsyncInvoker(StaticMockClient{}, "p", "m")); err != nil {
		t.Fatalf("AsAsyncInvoker(DefaultAsyncInvoker) = %v", err)
	}
}

func TestCircuitBreaker_NilGuardsResetAndHalfOpenProbes(t *testing.T) {
	t.Parallel()

	if msg := (&CircuitOpenError{State: CircuitOpen}).Error(); !strings.Contains(msg, "unknown") {
		t.Fatalf("CircuitOpenError without endpoint = %q", msg)
	}
	if norm := normalizeBreakerEndpoint("  "); norm != "default" {
		t.Fatalf("normalizeBreakerEndpoint(blank) = %q, want default", norm)
	}

	var nilCB *CircuitBreaker
	nilCB.SetClock(time.Now)
	nilCB.RecordSuccess()
	nilCB.RecordFailure()
	nilCB.Reset()
	if err := nilCB.Allow(); err != nil {
		t.Fatalf("nil Allow() = %v", err)
	}
	if st := nilCB.State(); st != CircuitClosed {
		t.Fatalf("nil State() = %q", st)
	}
	if snap := nilCB.Snapshot(); snap.State != CircuitClosed {
		t.Fatalf("nil Snapshot() = %+v", snap)
	}

	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cb := NewCircuitBreaker("http://127.0.0.1:19995", CircuitBreakerConfig{
		FailureThreshold: 1,
		ResetTimeout:     10 * time.Second,
		HalfOpenMaxProbe: 2,
	})
	cb.SetClock(nil)
	cb.SetClock(func() time.Time { return now })
	cb.RecordFailure()
	if cb.State() != CircuitOpen {
		t.Fatalf("expected CircuitOpen, got %s", cb.State())
	}

	now = now.Add(11 * time.Second)
	if cb.State() != CircuitHalfOpen || cb.Snapshot().State != CircuitHalfOpen {
		t.Fatalf("expected CircuitHalfOpen after resetTimeout, state=%s snap=%s", cb.State(), cb.Snapshot().State)
	}
	if err := cb.Allow(); err != nil {
		t.Fatalf("first half-open probe rejected: %v", err)
	}
	if err := cb.Allow(); err != nil {
		t.Fatalf("second half-open probe rejected: %v", err)
	}
	if err := cb.Allow(); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("third half-open probe should be rejected, got %v", err)
	}

	cb.Reset()
	if snap := cb.Snapshot(); snap.State != CircuitClosed || snap.ConsecutiveFailures != 0 {
		t.Fatalf("after Reset snapshot = %+v", snap)
	}
}

func TestStructuredGemini_ErrorAndEdgeBoundaries(t *testing.T) {
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.GeminiAPIKey().Name(), "")

	mockGemini := NewGeminiClient(context.Background(), &Config{
		Provider: "gemini",
		BaseURL:  "https://generativelanguage.googleapis.com/v1beta",
		APIKey:   "",
	})
	if _, err := mockGemini.GenerateStructuredCompletion(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err == nil {
		t.Fatal("expected missing APIKey error from Gemini structured completion")
	}

	cleaned := removeAdditionalProperties(map[string]any{
		"additionalProperties": false,
		"items":                []any{map[string]any{"additionalProperties": true, "type": "string"}},
	}).(map[string]any)
	if _, exists := cleaned["additionalProperties"]; exists {
		t.Fatal("top-level additionalProperties not removed")
	}

	gemMode := "ok"
	gemSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch gemMode {
		case "http400":
			w.WriteHeader(http.StatusBadRequest)
			if _, err := w.Write([]byte("bad request")); err != nil {
				t.Errorf("write: %v", err)
			}
		case "badjson":
			if _, err := w.Write([]byte("{not-json")); err != nil {
				t.Errorf("write: %v", err)
			}
		case "nocandidates":
			if err := json.NewEncoder(w).Encode(map[string]any{"candidates": []any{}}); err != nil {
				t.Errorf("encode: %v", err)
			}
		case "empty":
			resp := map[string]any{
				"candidates":    []map[string]any{{"content": map[string]any{"parts": []map[string]any{{}}}}},
				"usageMetadata": map[string]int{"promptTokenCount": 5, "candidatesTokenCount": 2},
			}
			if err := json.NewEncoder(w).Encode(resp); err != nil {
				t.Errorf("encode: %v", err)
			}
		default:
			resp := map[string]any{
				"candidates":    []map[string]any{{"content": map[string]any{"parts": []map[string]any{{"text": "gemini-ok"}}}}},
				"usageMetadata": map[string]int{"promptTokenCount": 7, "candidatesTokenCount": 3},
			}
			if err := json.NewEncoder(w).Encode(resp); err != nil {
				t.Errorf("encode: %v", err)
			}
		}
	}))
	defer gemSrv.Close()

	gemClient := NewGeminiClient(context.Background(), &Config{
		Provider: "gemini", BaseURL: gemSrv.URL, APIKey: "k", ChatModel: "gemini-test",
	})
	msgs := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "calling", ToolCalls: []ToolCall{{Name: "t", Arguments: "not-json"}}},
		{Role: "tool", Name: "t", Content: "plain-result"},
	}
	tools := []ToolDefinition{{Name: "t", Parameters: map[string]any{"type": "object", "additionalProperties": false}}}

	res, err := gemClient.GenerateStructuredCompletionWithOptions(context.Background(), msgs, tools, StructuredCompletionOptions{ToolChoiceFunction: "t"})
	if err != nil || res.Content != "gemini-ok" || res.Usage.TotalTokens != 10 {
		t.Fatalf("Gemini structured ok = (%+v, %v)", res, err)
	}
	gemMode = "empty"
	if res, err := gemClient.GenerateStructuredCompletionWithOptions(context.Background(), msgs, tools, StructuredCompletionOptions{ToolChoice: ToolChoiceNone}); err != nil || res.Usage.TotalTokens != 7 {
		t.Fatalf("Gemini empty part = (%+v, %v)", res, err)
	}
	for _, tc := range []string{"http400", "badjson", "nocandidates"} {
		gemMode = tc
		if _, err := gemClient.GenerateStructuredCompletion(context.Background(), msgs, nil); err == nil {
			t.Fatalf("expected error for Gemini mode %s", tc)
		}
	}
}

func TestStructuredOpenAI_MalformedAndEmptyChoices(t *testing.T) {
	t.Parallel()

	oaMode := "badjson"
	oaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if oaMode == "badjson" {
			if _, err := w.Write([]byte("{broken")); err != nil {
				t.Errorf("write: %v", err)
			}
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"choices": []any{}}); err != nil {
			t.Errorf("encode: %v", err)
		}
	}))
	defer oaSrv.Close()

	oaClient := NewOpenAIClient(context.Background(), &Config{
		Provider:          "openai",
		BaseURL:           oaSrv.URL,
		APIKey:            "k",
		ChatModel:         "m",
		ContextWindowSize: 8192,
	})
	if _, err := oaClient.GenerateStructuredCompletion(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err == nil {
		t.Fatal("expected OpenAI decode error")
	}
	oaMode = "empty"
	if _, err := oaClient.GenerateStructuredCompletion(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil); err == nil {
		t.Fatal("expected OpenAI empty choices error")
	}
}

func TestHTTPHelpersConfigAndPresets_Boundaries(t *testing.T) {
	if got := parseRetryAfter(""); got != 0 {
		t.Fatalf("parseRetryAfter(empty) = %v", got)
	}
	if got := parseRetryAfter("5"); got != 5*time.Second {
		t.Fatalf("parseRetryAfter(5) = %v, want 5s", got)
	}
	if got := parseRetryAfter("-3"); got != 0 {
		t.Fatalf("parseRetryAfter(-3) = %v, want 0", got)
	}
	future := time.Now().UTC().Add(10 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(future); got <= 0 {
		t.Fatalf("parseRetryAfter(future date) = %v, want > 0", got)
	}
	past := time.Now().UTC().Add(-10 * time.Second).Format(http.TimeFormat)
	if got := parseRetryAfter(past); got != 0 {
		t.Fatalf("parseRetryAfter(past date) = %v, want 0", got)
	}
	if got := parseRetryAfter("garbage"); got != 0 {
		t.Fatalf("parseRetryAfter(garbage) = %v, want 0", got)
	}

	if _, err := createJSONPostRequest(context.Background(), "http://127.0.0.1:8080", make(chan int)); err == nil {
		t.Fatal("expected marshal error for channel payload")
	}
	if _, err := createJSONPostRequest(context.Background(), "http://127.0.0.1:8080/\x7f", map[string]string{"a": "b"}); err == nil {
		t.Fatal("expected invalid URL error")
	}

	var nilCfg *Config
	nilCfg.ApplyTimeoutOverride(5*time.Second, TimeoutSourceFlag)
	cfg := &Config{Timeout: time.Second, TimeoutSource: TimeoutSourceDefault}
	cfg.ApplyTimeoutOverride(0, TimeoutSourceFlag)
	if cfg.Timeout != time.Second {
		t.Fatalf("non-positive override mutated timeout: %v", cfg.Timeout)
	}
	cfg.ApplyTimeoutOverride(42*time.Second, TimeoutSourceFlag)
	if cfg.Timeout != 42*time.Second || cfg.TimeoutSource != TimeoutSourceFlag {
		t.Fatalf("ApplyTimeoutOverride = (%v, %q)", cfg.Timeout, cfg.TimeoutSource)
	}

	for _, k := range []string{"LLM_PROVIDER", "LLM_BASE_URL", "LLM_CHAT_MODEL", "LLM_MODEL", "LLM_API_KEY", zqkenv.LLMProvider().Name(), zqkenv.LLMBaseURL().Name(), zqkenv.LLMChatModel().Name(), zqkenv.LLMAPIKey().Name()} {
		t.Setenv(k, "")
	}
	if IsExplicitlyConfigured(context.Background()) {
		t.Fatal("expected IsExplicitlyConfigured == false when all env vars cleared")
	}
	for _, env := range []struct{ k, v string }{
		{k: "LLM_API_KEY", v: "k"},
		{k: "LLM_MODEL", v: "qwen"},
		{k: "LLM_BASE_URL", v: "http://127.0.0.1:11434/v1"},
		{k: "LLM_PROVIDER", v: "ollama"},
	} {
		t.Setenv(env.k, env.v)
		if !IsExplicitlyConfigured(context.Background()) {
			t.Fatalf("expected IsExplicitlyConfigured == true with %s", env.k)
		}
		t.Setenv(env.k, "")
	}

	if p, ok := LookupOpenWeightPreset("hf"); !ok || p.EngineType != EngineHuggingFace {
		t.Fatalf("LookupOpenWeightPreset(hf) = (%+v, %v)", p, ok)
	}
	if p, ok := LookupOpenWeightPreset("hf-local"); !ok || p.EngineType != EngineHuggingFaceLocal {
		t.Fatalf("LookupOpenWeightPreset(hf-local) = (%+v, %v)", p, ok)
	}
	if _, ok := LookupOpenWeightPreset("unknown-engine-xyz"); ok {
		t.Fatal("expected unknown preset lookup to return false")
	}
	if err := RegisterOpenWeightPresets(nil); err == nil {
		t.Fatal("expected error when registering presets into nil registry")
	}
}
