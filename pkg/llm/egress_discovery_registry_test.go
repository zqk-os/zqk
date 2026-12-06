package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestZeroEgressGuard_ValidationAndRoundTrip(t *testing.T) {
	strict := NewZeroEgressGuard(true)

	// Allowed local/loopback targets
	for _, allowed := range []string{
		"http://127.0.0.1:11434/api/tags",
		"http://localhost:8000/v1/models",
		"http://[::1]:8080/v1/models",
		"http://127.0.0.2:8443/v1/models",
	} {
		if err := strict.ValidateDestination(allowed); err != nil {
			t.Errorf("ValidateDestination(%q) unexpected error: %v", allowed, err)
		}
	}

	// Blocked external targets + malformed URLs
	for _, blocked := range []string{
		"",
		"   ",
		"://bad-url",
		"http:///no-host",
		"https://api.openai.com/v1/chat/completions",
		"http://8.8.8.8:8080/v1/models",
	} {
		err := strict.ValidateDestination(blocked)
		if err == nil {
			t.Errorf("ValidateDestination(%q) expected error, got nil", blocked)
			continue
		}
		if !errors.Is(err, ErrEgressViolation) {
			t.Errorf("ValidateDestination(%q) error does not unwrap to ErrEgressViolation: %v", blocked, err)
		}
		if err.Error() == "" {
			t.Errorf("ValidateDestination(%q) returned empty error string", blocked)
		}
	}

	// Non-strict mode permits external destinations.
	permissive := NewZeroEgressGuard(false)
	if err := permissive.ValidateDestination("https://api.openai.com/v1/chat/completions"); err != nil {
		t.Fatalf("permissive guard unexpectedly blocked external URL: %v", err)
	}

	// WrapTransport + RoundTrip enforcement
	var forwarded int
	rt := strict.WrapTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		forwarded++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}))

	if _, err := rt.RoundTrip(nil); !errors.Is(err, ErrEgressViolation) {
		t.Fatalf("expected ErrEgressViolation for nil request, got %v", err)
	}

	extReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/v1", nil)
	if _, err := rt.RoundTrip(extReq); !errors.Is(err, ErrEgressViolation) {
		t.Fatalf("expected ErrEgressViolation for external request, got %v", err)
	}
	if forwarded != 0 {
		t.Fatalf("expected 0 forwarded requests on blocked egress, got %d", forwarded)
	}

	localReq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:11434/api/tags", nil)
	resp, err := rt.RoundTrip(localReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("expected loopback request to succeed, resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	if forwarded != 1 {
		t.Fatalf("expected 1 forwarded loopback request, got %d", forwarded)
	}
}

func TestLocalEngineHarvester_DiscoverFallbackAndParseModels(t *testing.T) {
	h := NewLocalEngineHarvester(0)
	if h.Timeout != 500*time.Millisecond {
		t.Fatalf("expected default 500ms timeout, got %v", h.Timeout)
	}

	// Mock transport: respond to Ollama (11434) and vLLM (8000), fail 8080 with 503, error on 8443.
	h.Client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "127.0.0.1:11434":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"models":[{"name":"llama3:8b"},{"name":"  "}]}`)),
			}, nil
		case "127.0.0.1:8000":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"qwen2.5-coder:32b"}]}`)),
			}, nil
		case "127.0.0.1:8080":
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader("unavailable")),
			}, nil
		default:
			return nil, errors.New("connection refused")
		}
	})

	profiles, err := h.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(profiles) != 2 {
		t.Fatalf("expected 2 discovered engines, got %d (%+v)", len(profiles), profiles)
	}
	if profiles[0].EngineType != EngineOllama || profiles[0].DefaultModel != "llama3:8b" {
		t.Fatalf("unexpected ollama profile: %+v", profiles[0])
	}
	if profiles[1].EngineType != EngineVLLM || profiles[1].DefaultModel != "qwen2.5-coder:32b" {
		t.Fatalf("unexpected vllm profile: %+v", profiles[1])
	}

	// BuildFallbackChain edge cases
	if _, err := BuildFallbackChain(nil); err == nil {
		t.Fatal("expected error for empty profiles")
	}
	if _, err := BuildFallbackChain([]EndpointProfile{{EngineType: EngineOllama, IsHealthy: false}}); err == nil {
		t.Fatal("expected error for zero healthy profiles")
	}
	chain, err := BuildFallbackChain([]EndpointProfile{
		{EngineType: EngineOllama, IsHealthy: false},
		{EngineType: EngineVLLM, IsHealthy: true},
	})
	if err != nil || len(chain) != 1 || chain[0].EngineType != EngineVLLM {
		t.Fatalf("unexpected fallback chain: %+v (err=%v)", chain, err)
	}

	// Malformed JSON and unknown format return empty slice gracefully.
	if got := parseModels([]byte("not-json"), "ollama"); len(got) != 0 {
		t.Fatalf("expected empty models for invalid ollama json, got %v", got)
	}
	if got := parseModels([]byte("{}"), "unknown"); len(got) != 0 {
		t.Fatalf("expected empty models for unknown format, got %v", got)
	}
}

func TestEngineRegistry_ValidateListAndBestAvailable(t *testing.T) {
	reg := NewEngineRegistry()

	if _, err := reg.BestAvailable(); err == nil {
		t.Fatal("expected error when registry is empty")
	}

	// Validation errors
	if err := reg.Register(EndpointProfile{BaseURL: "http://127.0.0.1:11434"}); err == nil {
		t.Fatal("expected error for missing engine_type")
	}
	if err := reg.Register(EndpointProfile{EngineType: EngineOllama}); err == nil {
		t.Fatal("expected error for missing base_url")
	}
	if err := reg.Register(EndpointProfile{EngineType: EngineOllama, BaseURL: "not-a-url"}); err == nil {
		t.Fatal("expected error for invalid base_url")
	}

	// Register unhealthy vLLM + healthy Ollama + healthy custom engine
	if err := reg.Register(EndpointProfile{EngineType: EngineVLLM, BaseURL: "http://127.0.0.1:8000", IsHealthy: false}); err != nil {
		t.Fatalf("register vllm: %v", err)
	}
	if err := reg.Register(EndpointProfile{EngineType: EngineOllama, BaseURL: "http://127.0.0.1:11434", IsHealthy: true}); err != nil {
		t.Fatalf("register ollama: %v", err)
	}
	if err := reg.Register(EndpointProfile{EngineType: ProviderEngineType("custom-extra"), BaseURL: "http://127.0.0.1:9999", IsHealthy: true}); err != nil {
		t.Fatalf("register custom-extra: %v", err)
	}

	if got := len(reg.List()); got != 3 {
		t.Fatalf("expected 3 registered profiles, got %d", got)
	}

	best, err := reg.BestAvailable()
	if err != nil || best.EngineType != EngineOllama {
		t.Fatalf("expected healthy EngineOllama over unhealthy vLLM, got %+v (err=%v)", best, err)
	}

	// When only custom-extra is healthy, fallback loop selects it.
	_ = reg.Register(EndpointProfile{EngineType: EngineOllama, BaseURL: "http://127.0.0.1:11434", IsHealthy: false})
	best, err = reg.BestAvailable()
	if err != nil || best.EngineType != ProviderEngineType("custom-extra") {
		t.Fatalf("expected fallback to custom-extra, got %+v (err=%v)", best, err)
	}
}
