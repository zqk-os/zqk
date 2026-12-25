// Package openai adapts the hosted OpenAI HTTP API.
package openai

import (
	"net/url"
	"os"
	"strings"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	id             = "openai"
	openAIHostname = "api.openai.com"
	defaultBaseURL = "https://api.openai.com/v1"
	defaultChat    = "gpt-4o-mini"
	defaultEmbed   = "text-embedding-3-small"
)

func init() {
	llm.RegisterProviderAdapter(Adapter{})
}

// Adapter owns OpenAI cloud host and default model ids.
type Adapter struct{}

func (Adapter) ID() string { return id }

func parseOpenAIBaseURL(baseURL string) (*url.URL, bool) {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return nil, false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return nil, false
	}
	return u, strings.EqualFold(u.Hostname(), openAIHostname)
}

func (Adapter) Match(provider, baseURL string) bool {
	if strings.EqualFold(strings.TrimSpace(provider), id) {
		return true
	}
	_, ok := parseOpenAIBaseURL(baseURL)
	return ok
}

func (Adapter) IsPublicCloud(baseURL string) bool {
	u, ok := parseOpenAIBaseURL(baseURL)
	return ok && strings.EqualFold(u.Scheme, "https")
}

func (Adapter) Detect(cfg *llm.Config) bool {
	return cfg != nil && strings.TrimSpace(cfg.BaseURL) == ""
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func (a Adapter) FillDefaults(cfg *llm.Config) {
	if cfg == nil {
		return
	}
	if cfg.BaseURL == "" {
		if resolved := firstNonEmptyTrimmed(zqkenv.OpenAIBaseURL().Get(), os.Getenv("OPENAI_BASE_URL")); resolved != "" {
			cfg.BaseURL = resolved
		} else {
			cfg.BaseURL = defaultBaseURL
		}
	}
	if cfg.ChatModel == "" {
		if v := strings.TrimSpace(os.Getenv("OPENAI_MODEL")); v != "" {
			cfg.ChatModel = v
		} else {
			cfg.ChatModel = defaultChat
		}
	}
	if cfg.EmbedModel == "" {
		cfg.EmbedModel = defaultEmbed
	}
	if cfg.APIKey == "" {
		if v := strings.TrimSpace(zqkenv.OpenAIAPIKey().Get()); v != "" {
			cfg.APIKey = v
		} else if v := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); v != "" {
			cfg.APIKey = v
		}
	}
	if cfg.Provider == "" {
		cfg.Provider = id
	}
}
