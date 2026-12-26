package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/specbuilder"
)

const (
	// AnthropicProviderID is the canonical provider identifier for Anthropic Messages API.
	AnthropicProviderID = "anthropic"
	// EngineAnthropic identifies the Anthropic Messages API engine in presets and registries.
	EngineAnthropic ProviderEngineType = "anthropic"

	anthropicDefaultBaseURL = "https://api.anthropic.com"
	anthropicDefaultModel   = "claude-sonnet-4-20250514"
	anthropicAPIVersion     = "2023-06-01"
	anthropicMessagesPath   = "/v1/messages"
	anthropicAPIKeyHeader   = "x-api-key"
	anthropicVersionHeader  = "anthropic-version"
	anthropicHostname       = "api.anthropic.com"
	anthropicDefaultMaxTok  = 4096
)

func init() {
	RegisterProviderAdapter(AnthropicProviderAdapter{})
}

// AnthropicProviderAdapter supplies defaults for the native Anthropic Messages API.
type AnthropicProviderAdapter struct{}

func (AnthropicProviderAdapter) ID() string { return AnthropicProviderID }

func (AnthropicProviderAdapter) Match(provider, baseURL string) bool {
	if strings.EqualFold(strings.TrimSpace(provider), AnthropicProviderID) {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Hostname(), anthropicHostname)
}

func (AnthropicProviderAdapter) IsPublicCloud(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), anthropicHostname)
}

func (AnthropicProviderAdapter) FillDefaults(cfg *Config) {
	if cfg == nil {
		return
	}
	if cfg.Provider == "" {
		cfg.Provider = AnthropicProviderID
	}
	if cfg.BaseURL == "" {
		if v := strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")); v != "" {
			cfg.BaseURL = v
		} else {
			cfg.BaseURL = anthropicDefaultBaseURL
		}
	}
	if cfg.ChatModel == "" {
		if v := strings.TrimSpace(os.Getenv("ANTHROPIC_MODEL")); v != "" {
			cfg.ChatModel = v
		} else {
			cfg.ChatModel = anthropicDefaultModel
		}
	}
	if cfg.APIKey == "" {
		if v := strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")); v != "" {
			cfg.APIKey = v
		}
	}
}

// AnthropicClient is a thin vendor adapter for the native Anthropic Messages API (/v1/messages).
type AnthropicClient struct {
	config     *Config
	httpClient specbuilder.APIClient
	rawHTTP    *http.Client
	apiVersion string
}

// NewAnthropicClient constructs a native Anthropic Messages API client.
func NewAnthropicClient(ctx context.Context, cfg *Config) *AnthropicClient {
	if cfg == nil {
		cfg = DefaultConfig(ctx)
	}
	cloned := *cfg
	if cloned.Provider == "" {
		cloned.Provider = AnthropicProviderID
	}
	AnthropicProviderAdapter{}.FillDefaults(&cloned)
	timeout := llmHTTPTimeout(cloned.Timeout)
	return &AnthropicClient{
		config:     &cloned,
		httpClient: newLLMAPIClient("Anthropic LLM", cloned.BaseURL, timeout),
		rawHTTP:    &http.Client{Timeout: timeout},
		apiVersion: anthropicAPIVersion,
	}
}

// ProviderName identifies this client in diagnostics and capability errors.
func (c *AnthropicClient) ProviderName() string {
	return AnthropicProviderID
}

// Capabilities declares the capabilities natively supported by Anthropic Messages API.
// Note: Anthropic does not expose an embeddings endpoint, so CapabilityEmbeddings is omitted.
func (c *AnthropicClient) Capabilities() []Capability {
	return []Capability{
		CapabilityText,
		CapabilityTools,
		CapabilityStreaming,
		CapabilityAsync,
	}
}

func (c *AnthropicClient) messagesURL() string {
	base := strings.TrimRight(strings.TrimSpace(c.config.BaseURL), "/")
	if strings.HasSuffix(base, anthropicMessagesPath) {
		return base
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/messages"
	}
	return base + anthropicMessagesPath
}

func (c *AnthropicClient) headers() map[string]string {
	h := map[string]string{
		anthropicVersionHeader: c.apiVersion,
	}
	if c.config.APIKey != "" {
		h[anthropicAPIKeyHeader] = c.config.APIKey
	}
	return h
}

type anthropicMessageRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
	TopP        *float64           `json:"top_p,omitempty"`
	Stream      bool               `json:"stream,omitempty"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicContentBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

type anthropicMessagesResponse struct {
	ID         string                  `json:"id"`
	Type       string                  `json:"type"`
	Role       string                  `json:"role"`
	Model      string                  `json:"model"`
	Content    []anthropicContentBlock `json:"content"`
	StopReason string                  `json:"stop_reason"`
	Usage      struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

func (c *AnthropicClient) executeMessages(ctx context.Context, reqBody anthropicMessageRequest) (*anthropicMessagesResponse, error) {
	if strings.TrimSpace(c.config.APIKey) == "" && IsPublicCloudBaseURL(c.config.BaseURL) {
		return nil, errfmt.Errorf("ANTHROPIC_API_KEY is required for %s", c.config.BaseURL)
	}
	var resp anthropicMessagesResponse
	if err := executeJSONHTTPRequest(ctx, c.httpClient, http.MethodPost, c.messagesURL(), c.headers(), reqBody, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GenerateCompletion executes a synchronous text completion via Anthropic /v1/messages.
func (c *AnthropicClient) GenerateCompletion(ctx context.Context, prompt string, system string) (string, error) {
	sanitized, err := SanitizeUntrustedText(prompt)
	if err != nil {
		return "", errfmt.Newf("sanitizing prompt").Wrap(err)
	}
	reqBody := anthropicMessageRequest{
		Model:       c.config.ChatModel,
		MaxTokens:   anthropicDefaultMaxTok,
		System:      system,
		Temperature: c.config.Temperature,
		TopP:        c.config.TopP,
		Messages: []anthropicMessage{
			{Role: "user", Content: sanitized},
		},
	}
	resp, err := c.executeMessages(ctx, reqBody)
	if err != nil {
		return "", err
	}
	var parts []string
	for _, blk := range resp.Content {
		if blk.Type == "text" && blk.Text != "" {
			parts = append(parts, blk.Text)
		}
	}
	if len(parts) == 0 {
		return "", errfmt.Errorf("anthropic returned empty content (stop_reason=%s)", resp.StopReason)
	}
	return strings.Join(parts, ""), nil
}

// GenerateIntent produces a concise semantic intent summary via Anthropic /v1/messages.
func (c *AnthropicClient) GenerateIntent(ctx context.Context, code string) (string, error) {
	system := "You are an expert software engineer. Provide a concise, 1-2 sentence summary of the semantic intent of the provided code."
	return c.GenerateCompletion(ctx, code, system)
}

func buildAnthropicStructuredMessages(messages []Message) ([]string, []anthropicMessage, error) {
	var systemParts []string
	var apiMsgs []anthropicMessage
	for _, m := range messages {
		switch strings.ToLower(strings.TrimSpace(m.Role)) {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				systemParts = append(systemParts, m.Content)
			}
		case "tool":
			apiMsgs = append(apiMsgs, anthropicMessage{
				Role: "user",
				Content: []map[string]any{
					{
						"type":        "tool_result",
						"tool_use_id": m.ToolCallID,
						"content":     m.Content,
					},
				},
			})
		case "assistant":
			apiMsgs = append(apiMsgs, buildAnthropicAssistantMessage(m))
		default:
			sanitized, err := SanitizeUntrustedText(m.Content)
			if err != nil {
				return nil, nil, errfmt.Newf("sanitizing user prompt").Wrap(err)
			}
			apiMsgs = append(apiMsgs, anthropicMessage{Role: "user", Content: sanitized})
		}
	}
	return systemParts, apiMsgs, nil
}

func buildAnthropicAssistantMessage(m Message) anthropicMessage {
	if len(m.ToolCalls) == 0 {
		return anthropicMessage{Role: "assistant", Content: m.Content}
	}
	var blocks []map[string]any
	if m.Content != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
	}
	for _, tc := range m.ToolCalls {
		var inputObj any = map[string]any{}
		if strings.TrimSpace(tc.Arguments) != "" {
			if err := json.Unmarshal([]byte(tc.Arguments), &inputObj); err != nil {
				logging.LogSwallowedError(err)
			}
		}
		blocks = append(blocks, map[string]any{
			"type":  "tool_use",
			"id":    tc.ID,
			"name":  tc.Name,
			"input": inputObj,
		})
	}
	return anthropicMessage{Role: "assistant", Content: blocks}
}

func buildAnthropicTools(tools []ToolDefinition) []anthropicTool {
	var apiTools []anthropicTool
	for _, t := range tools {
		schema := t.Parameters
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		apiTools = append(apiTools, anthropicTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: schema,
		})
	}
	return apiTools
}

func decodeAnthropicStructuredResponse(resp *anthropicMessagesResponse) StructuredCompletionResponse {
	out := StructuredCompletionResponse{
		Usage: TokenUsage{
			PromptTokens:     resp.Usage.InputTokens,
			CompletionTokens: resp.Usage.OutputTokens,
			TotalTokens:      resp.Usage.InputTokens + resp.Usage.OutputTokens,
		},
	}
	var textParts []string
	for _, blk := range resp.Content {
		switch blk.Type {
		case "text":
			textParts = append(textParts, blk.Text)
		case "tool_use":
			args := "{}"
			if len(blk.Input) > 0 {
				args = string(blk.Input)
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID:        blk.ID,
				Name:      blk.Name,
				Arguments: args,
			})
		}
	}
	out.Content = strings.Join(textParts, "")
	return out
}

// GenerateStructuredCompletion maps messages and tools onto Anthropic's Messages API tool_use/tool_result schema.
func (c *AnthropicClient) GenerateStructuredCompletion(ctx context.Context, messages []Message, tools []ToolDefinition) (StructuredCompletionResponse, error) {
	systemParts, apiMsgs, err := buildAnthropicStructuredMessages(messages)
	if err != nil {
		return StructuredCompletionResponse{}, err
	}

	reqBody := anthropicMessageRequest{
		Model:       c.config.ChatModel,
		MaxTokens:   anthropicDefaultMaxTok,
		System:      strings.Join(systemParts, "\n\n"),
		Messages:    apiMsgs,
		Tools:       buildAnthropicTools(tools),
		Temperature: c.config.Temperature,
		TopP:        c.config.TopP,
	}

	resp, err := c.executeMessages(ctx, reqBody)
	if err != nil {
		return StructuredCompletionResponse{}, err
	}
	return decodeAnthropicStructuredResponse(resp), nil
}

func (c *AnthropicClient) buildAnthropicStreamRequest(ctx context.Context, req ChatCompletionRequest) (*http.Request, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = c.config.ChatModel
	}
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = anthropicDefaultMaxTok
	}

	var apiMsgs []anthropicMessage
	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "system" {
			if req.System == "" {
				req.System = m.Content
			}
			continue
		}
		content := m.Content
		if role == "user" {
			sanitized, err := SanitizeUntrustedText(content)
			if err != nil {
				return nil, errfmt.Newf("sanitizing user prompt").Wrap(err)
			}
			content = sanitized
		}
		apiMsgs = append(apiMsgs, anthropicMessage{Role: role, Content: content})
	}

	payload := anthropicMessageRequest{
		Model:       model,
		MaxTokens:   maxTok,
		System:      req.System,
		Messages:    apiMsgs,
		Temperature: req.Temperature,
		TopP:        req.TopP,
		Stream:      true,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errfmt.Newf("failed to marshal anthropic stream payload").Wrap(err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.messagesURL(), bytes.NewReader(body))
	if err != nil {
		return nil, errfmt.Newf("failed to create anthropic stream request").Wrap(err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	for k, v := range c.headers() {
		httpReq.Header.Set(k, v)
	}
	return httpReq, nil
}

func streamAnthropicSSE(ctx context.Context, resp *http.Response, ch chan<- StreamChunk) {
	defer close(ch)
	defer func() {
		if err := resp.Body.Close(); err != nil {
			logging.LogSwallowedError(err)
		}
	}()

	scanErr := forEachSSEDataLine(ctx, resp.Body, true, func(raw string) bool {
		if raw == "" || raw == "[DONE]" {
			return true
		}
		var ev struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		}
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			return true
		}
		switch ev.Type {
		case "content_block_delta":
			if ev.Delta.Text != "" {
				if !sendStreamChunk(ctx, ch, StreamChunk{Delta: ev.Delta.Text}) {
					return false
				}
			}
		case "message_stop":
			sendStreamChunkBestEffort(ctx, ch, StreamChunk{Done: true})
			return false
		}
		return true
	})

	if scanErr != nil && ctx.Err() == nil {
		sendStreamChunkBestEffort(ctx, ch, StreamChunk{Err: scanErr, Done: true})
	}
}

// StreamChatCompletion streams SSE content_block_delta events from Anthropic /v1/messages.
func (c *AnthropicClient) StreamChatCompletion(ctx context.Context, req ChatCompletionRequest) (<-chan StreamChunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(c.config.APIKey) == "" && IsPublicCloudBaseURL(c.config.BaseURL) {
		return nil, errfmt.Errorf("ANTHROPIC_API_KEY is required for %s", c.config.BaseURL)
	}

	httpReq, err := c.buildAnthropicStreamRequest(ctx, req)
	if err != nil {
		return nil, err
	}

	resp, err := c.rawHTTP.Do(httpReq)
	if err != nil {
		return nil, errfmt.Newf("anthropic stream request failed").Wrap(err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		bodyText := readBoundedHTTPErrorBody(resp.Body)
		return nil, newHTTPStatusError(resp.StatusCode, bodyText, parseRetryAfter(resp.Header.Get("Retry-After")))
	}

	ch := make(chan StreamChunk, sseStreamChannelCap)
	goroutinelabels.NewGoroutine("llm_anthropic_stream", "stream anthropic SSE chunks").StartSimple(func() {
		streamAnthropicSSE(ctx, resp, ch)
	})

	return ch, nil
}

// SubmitAsync starts a cancellable asynchronous completion against Anthropic.
func (c *AnthropicClient) SubmitAsync(ctx context.Context, req ChatCompletionRequest) (*InvocationHandle, error) {
	return submitAsyncWithClient(ctx, c, AnthropicProviderID, c.config.ChatModel, req)
}

// GenerateEmbedding returns ErrCapabilityUnsupported because Anthropic Messages API does not serve embeddings.
func (c *AnthropicClient) GenerateEmbedding(_ context.Context, _ string) ([]float32, error) {
	return nil, &CapabilityUnsupportedError{Provider: AnthropicProviderID, Capability: CapabilityEmbeddings}
}

// AnalyzeVideoFrames returns ErrCapabilityUnsupported.
func (c *AnthropicClient) AnalyzeVideoFrames(_ context.Context, _ [][]byte, _ string) (AnalysisResult, error) {
	return AnalysisResult{}, &CapabilityUnsupportedError{Provider: AnthropicProviderID, Capability: CapabilityVision}
}

// VerifyImage returns ErrCapabilityUnsupported.
func (c *AnthropicClient) VerifyImage(_ context.Context, _ []byte, _ []byte, _ string) (AnalysisResult, error) {
	return AnalysisResult{}, &CapabilityUnsupportedError{Provider: AnthropicProviderID, Capability: CapabilityVision}
}

// DescribeImage returns ErrCapabilityUnsupported.
func (c *AnthropicClient) DescribeImage(_ context.Context, _ []byte) (string, error) {
	return "", &CapabilityUnsupportedError{Provider: AnthropicProviderID, Capability: CapabilityVision}
}

// DescribeScene returns ErrCapabilityUnsupported.
func (c *AnthropicClient) DescribeScene(_ context.Context, _ [][]byte) (string, error) {
	return "", &CapabilityUnsupportedError{Provider: AnthropicProviderID, Capability: CapabilityVision}
}

// SemanticCompare returns ErrCapabilityUnsupported because embeddings are unavailable.
func (c *AnthropicClient) SemanticCompare(_ context.Context, _ string, _ string) (float64, error) {
	return 0, &CapabilityUnsupportedError{Provider: AnthropicProviderID, Capability: CapabilityEmbeddings}
}
