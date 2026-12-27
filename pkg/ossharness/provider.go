package ossharness

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Provider is the wire protocol family of a model endpoint.
type Provider string

const (
	// ProviderOllama is a local or remote Ollama server (/api/tags plus its /v1 OpenAI-compatible API).
	ProviderOllama Provider = "ollama"
	// ProviderOpenAICompatible is any server exposing /v1/models and /v1/chat/completions
	// (vLLM, llama-server, LM Studio, LocalAI, hosted gateways).
	ProviderOpenAICompatible Provider = "openai-compatible"

	defaultOllamaPort = "11434"
	defaultOllamaRoot = "http://127.0.0.1:" + defaultOllamaPort
	apiVersionSuffix  = "/v1"
)

var (
	ErrUnknownProvider      = errors.New("unknown model provider")
	ErrEndpointRequired     = errors.New("model endpoint is required")
	ErrInvalidEndpoint      = errors.New("invalid model endpoint")
	ErrEndpointUnreachable  = errors.New("model endpoint is unreachable")
	ErrEndpointUnauthorized = errors.New("model endpoint rejected the credentials")
	ErrNoModels             = errors.New("model endpoint has no installed models")
	ErrModelNotInstalled    = errors.New("requested model is not installed")
	ErrModelLacksTools      = errors.New("model does not support tool calling")
	ErrWarmupFailed         = errors.New("model warm-up request failed")
	ErrInvalidSeat          = errors.New("invalid seat id")
)

// ParseProvider normalizes a --provider value; empty selects Ollama.
func ParseProvider(raw string) (Provider, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ProviderOllama):
		return ProviderOllama, nil
	case string(ProviderOpenAICompatible), "openai", "vllm", "llama-server", "llamacpp", "lmstudio", "localai":
		return ProviderOpenAICompatible, nil
	default:
		return "", fmt.Errorf("%w %q (use ollama or openai-compatible)", ErrUnknownProvider, strings.TrimSpace(raw))
	}
}

// ResolveEndpoint returns the server root and the OpenAI-compatible API base URL (ending in /v1
// unless the caller supplied a custom path). ollamaHost is the OLLAMA_HOST value, used only when
// raw is empty for the Ollama provider.
func ResolveEndpoint(p Provider, raw, ollamaHost string) (root, apiBase string, err error) {
	raw = strings.TrimSpace(raw)
	switch p {
	case ProviderOllama:
		if raw == "" {
			raw = ollamaHostRoot(ollamaHost)
		}
	case ProviderOpenAICompatible:
		if raw == "" {
			return "", "", fmt.Errorf("%w for provider %s: pass --endpoint http://host:port/v1", ErrEndpointRequired, p)
		}
	default:
		return "", "", fmt.Errorf("%w %q", ErrUnknownProvider, string(p))
	}
	u, err := parseHTTPURL(raw)
	if err != nil {
		return "", "", err
	}
	path := strings.TrimRight(u.Path, "/")
	u.Path, u.RawQuery, u.Fragment = "", "", ""
	root = strings.TrimRight(u.String(), "/")
	switch {
	case path == "" || path == apiVersionSuffix:
		return root, root + apiVersionSuffix, nil
	case p == ProviderOllama:
		return root, root + apiVersionSuffix, nil
	default:
		return root, root + path, nil
	}
}

func ollamaHostRoot(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return defaultOllamaRoot
	}
	if !strings.Contains(host, "://") {
		host = "http://" + host
	}
	u, err := url.Parse(host)
	if err != nil || u.Hostname() == "" {
		return defaultOllamaRoot
	}
	hostname := u.Hostname()
	if hostname == "0.0.0.0" || hostname == "::" {
		hostname = "127.0.0.1"
	}
	port := u.Port()
	if port == "" {
		port = defaultOllamaPort
	}
	u.Host = hostname + ":" + port
	return u.String()
}

func parseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w %q: %v", ErrInvalidEndpoint, raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%w %q: scheme must be http or https", ErrInvalidEndpoint, raw)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("%w %q: host is required", ErrInvalidEndpoint, raw)
	}
	return u, nil
}

var seatInvalidRun = regexp.MustCompile(`[^a-z0-9]+`)

// SanitizeSeatID lowercases a seat id and collapses everything outside [a-z0-9] into dashes.
func SanitizeSeatID(raw string) (string, error) {
	seat := strings.Trim(seatInvalidRun.ReplaceAllString(strings.ToLower(strings.TrimSpace(raw)), "-"), "-")
	if seat == "" {
		return "", fmt.Errorf("%w %q: use letters, digits and dashes", ErrInvalidSeat, raw)
	}
	return seat, nil
}

// DefaultSeatID is the seat used when --seat is omitted.
func DefaultSeatID(p Provider) string {
	return "oss-" + string(p)
}
