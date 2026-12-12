// Package huggingface provides a thin provider adapter for the Hugging Face Hub
// Inference Router and locally served Hugging Face model checkpoints.
package huggingface

import (
	"net/url"
	"os"
	"strings"

	"github.com/zqk-os/zqk/pkg/llm"
)

const (
	// ProviderID is the hosted Hugging Face Hub Inference Router provider identifier.
	ProviderID = string(llm.EngineHuggingFace)
	// LocalProviderID is the locally served Hugging Face checkpoint provider identifier.
	LocalProviderID = string(llm.EngineHuggingFaceLocal)

	defaultHostedBaseURL = "https://router.huggingface.co/v1"
	defaultLocalBaseURL  = "http://127.0.0.1:8000/v1"
	defaultHostedModel   = "Qwen/Qwen2.5-Coder-32B-Instruct"
	defaultLocalModel    = "local-checkpoint"
	localDummyAPIKey     = "hf-local"

	hfRouterHost    = "router.huggingface.co"
	hfInferenceHost = "api-inference.huggingface.co"
)

func init() {
	llm.RegisterProviderAdapter(Adapter{})
}

// Adapter owns Hugging Face Hub Inference Router and local checkpoint serving defaults.
type Adapter struct{}

// ID returns the canonical provider adapter identifier.
func (Adapter) ID() string { return ProviderID }

// Match reports whether this adapter handles the given provider name or base URL.
func (Adapter) Match(provider, baseURL string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == ProviderID || p == LocalProviderID || p == "hf" || p == "hf-local" {
		return true
	}
	return isHuggingFaceCloudURL(baseURL)
}

// IsPublicCloud reports whether baseURL points to hosted Hugging Face Hub inference.
func (Adapter) IsPublicCloud(baseURL string) bool {
	return isHuggingFaceCloudURL(baseURL)
}

// FillDefaults populates unset Config fields for hosted or local Hugging Face endpoints.
func (Adapter) FillDefaults(cfg *llm.Config) {
	if cfg == nil {
		return
	}
	p := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if p == LocalProviderID || p == "hf-local" {
		cfg.Provider = LocalProviderID
		if strings.TrimSpace(cfg.BaseURL) == "" {
			if envURL := strings.TrimSpace(os.Getenv("HF_LOCAL_BASE_URL")); envURL != "" {
				cfg.BaseURL = ensureV1Path(envURL)
			} else {
				cfg.BaseURL = defaultLocalBaseURL
			}
		} else {
			cfg.BaseURL = ensureV1Path(cfg.BaseURL)
		}
		if strings.TrimSpace(cfg.ChatModel) == "" {
			if m := strings.TrimSpace(os.Getenv("HF_LOCAL_MODEL")); m != "" {
				cfg.ChatModel = m
			} else {
				cfg.ChatModel = defaultLocalModel
			}
		}
		if strings.TrimSpace(cfg.APIKey) == "" {
			cfg.APIKey = localDummyAPIKey
		}
		if cfg.Timeout == 0 {
			cfg.Timeout = llm.DefaultColdLoadLLMTimeout
		}
		return
	}

	cfg.Provider = ProviderID
	if strings.TrimSpace(cfg.BaseURL) == "" {
		if envURL := strings.TrimSpace(os.Getenv("HF_INFERENCE_BASE_URL")); envURL != "" {
			cfg.BaseURL = strings.TrimRight(envURL, "/")
		} else {
			cfg.BaseURL = defaultHostedBaseURL
		}
	}
	if strings.TrimSpace(cfg.ChatModel) == "" {
		if m := strings.TrimSpace(os.Getenv("HF_MODEL")); m != "" {
			cfg.ChatModel = m
		} else {
			cfg.ChatModel = defaultHostedModel
		}
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		cfg.APIKey = ResolveHFToken()
	}
}

// ResolveHFToken resolves a Hugging Face Hub token from standard environment variables.
func ResolveHFToken() string {
	if v := strings.TrimSpace(os.Getenv("HF_TOKEN")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("HUGGING_FACE_HUB_TOKEN")); v != "" {
		return v
	}
	return ""
}

func isHuggingFaceCloudURL(baseURL string) bool {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == hfRouterHost || host == hfInferenceHost
}

func ensureV1Path(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return u
	}
	if strings.HasSuffix(u, "/v1") || strings.Contains(u, "/v1/") {
		return u
	}
	return u + "/v1"
}
