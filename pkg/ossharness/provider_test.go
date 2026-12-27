package ossharness

import (
	"errors"
	"testing"
)

func TestParseProvider(t *testing.T) {
	t.Parallel()
	cases := map[string]Provider{
		"":                  ProviderOllama,
		"ollama":            ProviderOllama,
		" OLLAMA ":          ProviderOllama,
		"openai-compatible": ProviderOpenAICompatible,
		"openai":            ProviderOpenAICompatible,
		"vllm":              ProviderOpenAICompatible,
		"llama-server":      ProviderOpenAICompatible,
		"lmstudio":          ProviderOpenAICompatible,
	}
	for raw, want := range cases {
		got, err := ParseProvider(raw)
		if err != nil {
			t.Fatalf("ParseProvider(%q) error: %v", raw, err)
		}
		if got != want {
			t.Fatalf("ParseProvider(%q) = %q, want %q", raw, got, want)
		}
	}
	if _, err := ParseProvider("huggingface-hub"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("ParseProvider(huggingface-hub) err = %v, want ErrUnknownProvider", err)
	}
}

func TestResolveEndpoint_Ollama(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw, env, wantRoot, wantAPI string
	}{
		{"", "", "http://127.0.0.1:11434", "http://127.0.0.1:11434/v1"},
		{"", "0.0.0.0:11500", "http://127.0.0.1:11500", "http://127.0.0.1:11500/v1"},
		{"", "gpu-box:11434", "http://gpu-box:11434", "http://gpu-box:11434/v1"},
		{"http://10.0.0.5:11434/v1/", "", "http://10.0.0.5:11434", "http://10.0.0.5:11434/v1"},
		{"https://ollama.lan", "ignored:1", "https://ollama.lan", "https://ollama.lan/v1"},
	}
	for _, tc := range cases {
		root, api, err := ResolveEndpoint(ProviderOllama, tc.raw, tc.env)
		if err != nil {
			t.Fatalf("ResolveEndpoint(ollama, %q, %q) error: %v", tc.raw, tc.env, err)
		}
		if root != tc.wantRoot || api != tc.wantAPI {
			t.Fatalf("ResolveEndpoint(ollama, %q, %q) = (%q, %q), want (%q, %q)", tc.raw, tc.env, root, api, tc.wantRoot, tc.wantAPI)
		}
	}
}

func TestResolveEndpoint_OpenAICompatible(t *testing.T) {
	t.Parallel()
	root, api, err := ResolveEndpoint(ProviderOpenAICompatible, "http://vllm.lan:8000", "")
	if err != nil {
		t.Fatalf("ResolveEndpoint error: %v", err)
	}
	if root != "http://vllm.lan:8000" || api != "http://vllm.lan:8000/v1" {
		t.Fatalf("got (%q, %q)", root, api)
	}
	_, api, err = ResolveEndpoint(ProviderOpenAICompatible, "https://gw.example.com/openai/v1", "")
	if err != nil || api != "https://gw.example.com/openai/v1" {
		t.Fatalf("custom path: api=%q err=%v", api, err)
	}
}

func TestResolveEndpoint_FailClosed(t *testing.T) {
	t.Parallel()
	if _, _, err := ResolveEndpoint(ProviderOpenAICompatible, "", ""); !errors.Is(err, ErrEndpointRequired) {
		t.Fatalf("missing endpoint err = %v, want ErrEndpointRequired", err)
	}
	for _, bad := range []string{"ftp://host:21", "http://", "://nohost", "file:///etc/passwd"} {
		if _, _, err := ResolveEndpoint(ProviderOpenAICompatible, bad, ""); !errors.Is(err, ErrInvalidEndpoint) {
			t.Fatalf("ResolveEndpoint(%q) err = %v, want ErrInvalidEndpoint", bad, err)
		}
	}
	if _, _, err := ResolveEndpoint(Provider("bogus"), "http://x", ""); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("bogus provider err = %v, want ErrUnknownProvider", err)
	}
}

func TestSanitizeSeatID(t *testing.T) {
	t.Parallel()
	got, err := SanitizeSeatID(" OSS Ollama_1 ")
	if err != nil || got != "oss-ollama-1" {
		t.Fatalf("SanitizeSeatID = %q, %v", got, err)
	}
	for _, bad := range []string{"", "  ", "../..", "---"} {
		if _, err := SanitizeSeatID(bad); !errors.Is(err, ErrInvalidSeat) {
			t.Fatalf("SanitizeSeatID(%q) err = %v, want ErrInvalidSeat", bad, err)
		}
	}
	if DefaultSeatID(ProviderOllama) != "oss-ollama" || DefaultSeatID(ProviderOpenAICompatible) != "oss-openai-compatible" {
		t.Fatalf("unexpected default seats %q %q", DefaultSeatID(ProviderOllama), DefaultSeatID(ProviderOpenAICompatible))
	}
}
