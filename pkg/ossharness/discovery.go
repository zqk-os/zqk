package ossharness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
)

const (
	maxDiscoveryBodyBytes = 4 << 20
	capabilityTools       = "tools"
	capabilityCompletion  = "completion"
	capabilityEmbedding   = "embedding"
	maxListedModels       = 8
)

// Target is one model endpoint to probe. APIKey is never logged, rendered, or persisted.
type Target struct {
	Provider   Provider
	Endpoint   string
	APIBaseURL string
	Model      string
	APIKey     string `json:"-"`
}

// ModelInfo is an installed model. Capabilities is nil when the server does not report them.
type ModelInfo struct {
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities,omitempty"`
}

func (m ModelInfo) has(capability string) bool {
	for _, c := range m.Capabilities {
		if strings.EqualFold(strings.TrimSpace(c), capability) {
			return true
		}
	}
	return false
}

// chatCapable reports whether the model can serve a tool-calling chat loop.
// Unknown capabilities are allowed; the warm-up and first turn are the backstop.
func (m ModelInfo) chatCapable() bool {
	if m.Capabilities == nil {
		return true
	}
	return m.has(capabilityTools)
}

func (m ModelInfo) looksLikeEmbedding() bool {
	if m.Capabilities != nil {
		return m.has(capabilityEmbedding) && !m.has(capabilityCompletion)
	}
	return strings.Contains(strings.ToLower(m.Name), "embed")
}

// HealthReport is the outcome of a successful discovery.
type HealthReport struct {
	Provider   Provider `json:"provider"`
	Endpoint   string   `json:"endpoint"`
	APIBaseURL string   `json:"api_base_url"`
	Model      string   `json:"model"`
	Models     []string `json:"models"`
	Warmed     bool     `json:"warmed"`
	LatencyMs  int64    `json:"latency_ms"`
}

// DiscoverOptions tunes Discover.
type DiscoverOptions struct {
	// Warm sends a one-token chat request so the server loads the model before seating.
	Warm bool
}

// Prober performs bounded HTTP probes.
type Prober struct {
	Client *http.Client
}

// NewProber returns a prober whose requests time out after timeout (default 5s).
func NewProber(timeout time.Duration) *Prober {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &Prober{Client: &http.Client{Timeout: timeout}}
}

// Discover lists the endpoint's models, selects one, and optionally warms it. Every failure is
// fail-closed with a typed error and an operator-facing hint.
func Discover(ctx context.Context, p *Prober, t Target, opts DiscoverOptions) (HealthReport, error) {
	start := time.Now()
	models, err := p.ListModels(ctx, t)
	if err != nil {
		return HealthReport{}, err
	}
	selected, err := selectModelAt(models, t.Model, t.Endpoint)
	if err != nil {
		return HealthReport{}, err
	}
	report := HealthReport{
		Provider:   t.Provider,
		Endpoint:   t.Endpoint,
		APIBaseURL: t.APIBaseURL,
		Model:      selected.Name,
		Models:     modelNames(models),
	}
	if opts.Warm {
		if err := p.Warmup(ctx, t, selected.Name); err != nil {
			return HealthReport{}, err
		}
		report.Warmed = true
	}
	report.LatencyMs = time.Since(start).Milliseconds()
	return report, nil
}

// ListModels queries /api/tags (Ollama) or {api}/models (OpenAI-compatible).
func (p *Prober) ListModels(ctx context.Context, t Target) ([]ModelInfo, error) {
	listURL := strings.TrimRight(t.APIBaseURL, "/") + "/models"
	if t.Provider == ProviderOllama {
		listURL = strings.TrimRight(t.Endpoint, "/") + "/api/tags"
	}
	body, err := p.do(ctx, t, http.MethodGet, listURL, nil)
	if err != nil {
		return nil, err
	}
	models, err := parseModelList(t.Provider, body)
	if err != nil {
		return nil, fmt.Errorf("%w: %s returned an unreadable model list: %v", ErrEndpointUnreachable, listURL, err)
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("%w at %s: install one yourself first (for example `ollama pull <model>`); zqk never downloads models", ErrNoModels, t.Endpoint)
	}
	return models, nil
}

// Warmup sends a one-token chat completion so the server loads the model into memory.
func (p *Prober) Warmup(ctx context.Context, t Target, model string) error {
	payload, err := json.Marshal(map[string]any{
		"model":      model,
		"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		"max_tokens": 1,
	})
	if err != nil {
		return fmt.Errorf("%w: %v", ErrWarmupFailed, err)
	}
	chatURL := strings.TrimRight(t.APIBaseURL, "/") + "/chat/completions"
	if _, err := p.do(ctx, t, http.MethodPost, chatURL, payload); err != nil {
		return fmt.Errorf("%w for model %q at %s: %v", ErrWarmupFailed, model, chatURL, err)
	}
	return nil
}

func (p *Prober) do(ctx context.Context, t Target, method, target string, payload []byte) ([]byte, error) {
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reqBody)
	if err != nil {
		return nil, fmt.Errorf("%w %q: %v", ErrInvalidEndpoint, target, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if t.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+t.APIKey)
	}
	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, unreachableError(t, err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryBodyBytes))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%w: %s returned HTTP %d; export the key and pass --api-key-env <VAR>", ErrEndpointUnauthorized, target, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: %s returned HTTP %d", ErrEndpointUnreachable, target, resp.StatusCode)
	case readErr != nil:
		return nil, fmt.Errorf("%w: reading %s: %v", ErrEndpointUnreachable, target, readErr)
	}
	return body, nil
}

func unreachableError(t Target, cause error) error {
	hint := "check --endpoint and that the server is running"
	if t.Provider == ProviderOllama {
		hint = "start it with `ollama serve` (or pass --start-server), or point --endpoint at a running Ollama"
	}
	return fmt.Errorf("%w: %s (%v); %s", ErrEndpointUnreachable, t.Endpoint, cause, hint)
}

func parseModelList(p Provider, body []byte) ([]ModelInfo, error) {
	var out []ModelInfo
	if p == ProviderOllama {
		var tags struct {
			Models []struct {
				Name         string   `json:"name"`
				Capabilities []string `json:"capabilities"`
			} `json:"models"`
		}
		if err := json.Unmarshal(body, &tags); err != nil {
			return nil, err
		}
		for _, m := range tags.Models {
			if name := strings.TrimSpace(m.Name); name != "" {
				out = append(out, ModelInfo{Name: name, Capabilities: m.Capabilities})
			}
		}
		return out, nil
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	for _, d := range list.Data {
		if id := strings.TrimSpace(d.ID); id != "" {
			out = append(out, ModelInfo{Name: id})
		}
	}
	return out, nil
}

// SelectModel picks requested (case-insensitive) or the first chat-capable, non-embedding model.
func SelectModel(models []ModelInfo, requested string) (ModelInfo, error) {
	return selectModelAt(models, requested, "the endpoint")
}

func selectModelAt(models []ModelInfo, requested, endpoint string) (ModelInfo, error) {
	requested = strings.TrimSpace(requested)
	if requested != "" {
		for _, m := range models {
			if !strings.EqualFold(m.Name, requested) {
				continue
			}
			if !m.chatCapable() {
				return ModelInfo{}, fmt.Errorf("%w: %q reports capabilities %v; pick a tools-capable model with --model", ErrModelLacksTools, m.Name, m.Capabilities)
			}
			return m, nil
		}
		return ModelInfo{}, fmt.Errorf("%w: %q is not on %s (installed: %s); install it yourself (zqk never downloads models) or pick one with --model",
			ErrModelNotInstalled, requested, endpoint, strings.Join(clipNames(modelNames(models)), ", "))
	}
	for _, m := range models {
		if m.chatCapable() && !m.looksLikeEmbedding() {
			return m, nil
		}
	}
	return ModelInfo{}, fmt.Errorf("%w: none of the installed models on %s advertise tool calling (installed: %s); install a tools-capable model such as qwen2.5-coder",
		ErrModelLacksTools, endpoint, strings.Join(clipNames(modelNames(models)), ", "))
}

func modelNames(models []ModelInfo) []string {
	names := make([]string, 0, len(models))
	for _, m := range models {
		names = append(names, m.Name)
	}
	return names
}

func clipNames(names []string) []string {
	if len(names) <= maxListedModels {
		return names
	}
	return append(append([]string(nil), names[:maxListedModels]...), fmt.Sprintf("… %d more", len(names)-maxListedModels))
}
