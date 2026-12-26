package huggingface

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/llm"
)

const (
	statusBenchSystemPrompt = "Respond briefly in plain text."
	statusBenchUserPrompt   = "Count from one to ten separated by spaces."
	maxStatusBodyBytes      = 2 << 20 // 2 MiB
)

// StatusProbeOptions configures endpoint health, readiness, and throughput probing.
type StatusProbeOptions struct {
	SkipBenchmark bool
	HTTPClient    *http.Client
}

// EndpointStatus reports whether a configured model endpoint is listening,
// which model(s) it serves, its measured tokens/sec, and its circuit breaker state.
type EndpointStatus struct {
	Provider         string   `json:"provider" yaml:"provider"`
	BaseURL          string   `json:"base_url" yaml:"base_url"`
	Listening        bool     `json:"listening" yaml:"listening"`
	Ready            bool     `json:"ready" yaml:"ready"`
	ActiveModel      string   `json:"active_model,omitempty" yaml:"active_model,omitempty"`
	ServedModels     []string `json:"served_models,omitempty" yaml:"served_models,omitempty"`
	LatencyMs        int64    `json:"latency_ms" yaml:"latency_ms"`
	CompletionTokens int      `json:"completion_tokens,omitempty" yaml:"completion_tokens,omitempty"`
	TokensPerSec     float64  `json:"tokens_per_sec" yaml:"tokens_per_sec"`
	BreakerState     string   `json:"breaker_state" yaml:"breaker_state"`
	Message          string   `json:"message" yaml:"message"`
	Error            string   `json:"error,omitempty" yaml:"error,omitempty"`
}

// ProbeEndpointStatus checks whether the configured endpoint answers, discovers which
// model(s) it serves, and optionally measures tokens/sec with a lightweight completion probe.
func ProbeEndpointStatus(ctx context.Context, cfg *llm.Config, opts StatusProbeOptions) *EndpointStatus {
	if cfg == nil {
		cfg = llm.DefaultConfig(ctx)
	}
	endpoint := strings.TrimSpace(cfg.BaseURL)
	if endpoint == "" {
		endpoint = cfg.Provider
	}

	status := &EndpointStatus{
		Provider:     cfg.Provider,
		BaseURL:      cfg.BaseURL,
		ActiveModel:  cfg.ChatModel,
		BreakerState: string(llm.GetCircuitBreaker(endpoint).State()),
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = llm.DefaultLocalLLMTimeout
		}
		httpClient = &http.Client{Timeout: timeout}
	}

	// Step 1: Probe /models to check whether a model server is listening and which models it serves.
	models, modelsListening, modelsErr := probeModelsDetailed(ctx, httpClient, cfg.BaseURL, cfg.APIKey)
	if modelsErr != nil && llm.IsConnectionRefusedError(modelsErr) {
		addr := displayAddress(cfg.BaseURL, cfg.Provider)
		status.Listening = false
		status.Ready = false
		status.Message = fmt.Sprintf("no model server is listening at %s", addr)
		status.Error = status.Message
		return status
	}
	if modelsListening {
		status.Listening = true
		status.ServedModels = models
		if len(models) > 0 && (strings.TrimSpace(status.ActiveModel) == "" || status.ActiveModel == defaultLocalModel) {
			status.ActiveModel = models[0]
			cfg.ChatModel = models[0]
		}
	}

	if opts.SkipBenchmark {
		status.Ready = status.Listening
		if status.Listening {
			status.Message = fmt.Sprintf("model server listening at %s (serving %s)", displayAddress(cfg.BaseURL, cfg.Provider), status.ActiveModel)
		} else if modelsErr != nil {
			status.Error = modelsErr.Error()
			status.Message = fmt.Sprintf("endpoint %s did not report ready: %v", displayAddress(cfg.BaseURL, cfg.Provider), modelsErr)
		}
		return status
	}

	// Step 2: Run a lightweight completion benchmark via ResilientClient (fail-closed, circuit breaker, retries).
	// For OpenAI-compatible endpoints we also capture exact usage.completion_tokens when available.
	start := time.Now()
	tokens, benchErr := runCompletionBenchmark(ctx, cfg, httpClient)
	elapsed := time.Since(start)
	status.LatencyMs = elapsed.Milliseconds()
	status.BreakerState = string(llm.GetCircuitBreaker(endpoint).State())

	if benchErr != nil {
		if errors.Is(benchErr, llm.ErrServerNotListening) || llm.IsConnectionRefusedError(benchErr) {
			addr := displayAddress(cfg.BaseURL, cfg.Provider)
			status.Listening = false
			status.Ready = false
			status.Message = fmt.Sprintf("no model server is listening at %s", addr)
			status.Error = status.Message
			return status
		}
		status.Ready = false
		status.Error = benchErr.Error()
		status.Message = fmt.Sprintf("model server probe failed: %v", benchErr)
		return status
	}

	status.Listening = true
	status.Ready = true
	status.CompletionTokens = tokens
	if elapsed > 0 && tokens > 0 {
		status.TokensPerSec = float64(tokens) / elapsed.Seconds()
	}
	status.Message = fmt.Sprintf("ready: %s serving %s (%.1f tok/s)", displayAddress(cfg.BaseURL, cfg.Provider), status.ActiveModel, status.TokensPerSec)
	return status
}

func runCompletionBenchmark(ctx context.Context, cfg *llm.Config, httpClient *http.Client) (int, error) {
	// If OpenAI-compatible (not anthropic/gemini), probe /chat/completions directly under
	// ResilientClient circuit breaker semantics so we can read exact usage.completion_tokens.
	providerLower := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if providerLower != llm.AnthropicProviderID && providerLower != "gemini" && strings.TrimSpace(cfg.BaseURL) != "" {
		endpoint := strings.TrimSpace(cfg.BaseURL)
		cb := llm.GetCircuitBreaker(endpoint)
		if allowErr := cb.Allow(); allowErr != nil {
			return 0, allowErr
		}
		tokens, err := probeOpenAIChatUsage(ctx, httpClient, cfg)
		if err != nil {
			if !llm.IsConnectionRefusedError(err) {
				cb.RecordFailure()
			} else {
				cb.RecordFailure()
				return 0, &llm.ServerNotListeningError{Address: endpoint, Cause: err}
			}
			return 0, err
		}
		cb.RecordSuccess()
		return tokens, nil
	}

	// Non-OpenAI providers (Anthropic, Gemini): route through ResilientClient.
	client := llm.NewClient(ctx, cfg)
	if rc, ok := client.(*llm.ResilientClient); ok {
		rc.SetAllowMockFallback(false)
	}
	resp, err := client.GenerateCompletion(ctx, statusBenchUserPrompt, statusBenchSystemPrompt)
	if err != nil {
		return 0, err
	}
	tokens := estimateTokensFromText(resp)
	return tokens, nil
}

func probeOpenAIChatUsage(ctx context.Context, httpClient *http.Client, cfg *llm.Config) (int, error) {
	payload := map[string]any{
		"model": cfg.ChatModel,
		"messages": []map[string]string{
			{"role": "system", "content": statusBenchSystemPrompt},
			{"role": "user", "content": statusBenchUserPrompt},
		},
		"max_tokens": 32,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	url := strings.TrimRight(cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(cfg.APIKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cfg.APIKey))
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxStatusBodyBytes))
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("chat completions probe returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage *struct {
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return 0, fmt.Errorf("failed decoding completion response: %w", err)
	}
	if parsed.Usage != nil && parsed.Usage.CompletionTokens > 0 {
		return parsed.Usage.CompletionTokens, nil
	}
	if len(parsed.Choices) > 0 {
		return estimateTokensFromText(parsed.Choices[0].Message.Content), nil
	}
	return 1, nil
}

func probeModelsEndpoint(ctx context.Context, httpClient *http.Client, baseURL, apiKey string) ([]string, bool) {
	models, ok, err := probeModelsDetailed(ctx, httpClient, baseURL, apiKey)
	if err != nil {
		return nil, false
	}
	return models, ok
}

func probeModelsDetailed(ctx context.Context, httpClient *http.Client, baseURL, apiKey string) ([]string, bool, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil, false, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, trimmed+"/models", nil)
	if err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("GET %s/models returned HTTP %d", trimmed, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxStatusBodyBytes))
	if err != nil {
		return nil, false, err
	}
	var modelsResp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &modelsResp); err != nil {
		return nil, true, nil
	}
	out := make([]string, 0, len(modelsResp.Data))
	for _, m := range modelsResp.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			out = append(out, id)
		}
	}
	return out, true, nil
}

func estimateTokensFromText(text string) int {
	fields := strings.Fields(strings.TrimSpace(text))
	if len(fields) == 0 {
		return 1
	}
	// Approximate 1.3 tokens per whitespace-delimited word.
	n := int(float64(len(fields))*1.3 + 0.5)
	if n < 1 {
		return 1
	}
	return n
}

func displayAddress(baseURL, provider string) string {
	if s := strings.TrimSpace(baseURL); s != "" {
		return s
	}
	if s := strings.TrimSpace(provider); s != "" {
		return s
	}
	return "configured endpoint"
}
