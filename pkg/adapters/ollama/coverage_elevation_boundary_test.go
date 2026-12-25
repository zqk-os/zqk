package ollama

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestParseHostPort_BoundaryInputs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		raw      string
		wantHost string
		wantPort string
	}{
		{
			name:     "blank string",
			raw:      "   ",
			wantHost: "",
			wantPort: "",
		},
		{
			name:     "bare host and port without scheme",
			raw:      "127.0.0.1:11434",
			wantHost: "127.0.0.1",
			wantPort: "11434",
		},
		{
			name:     "bare host without port or scheme",
			raw:      "ollama.internal",
			wantHost: "ollama.internal",
			wantPort: "",
		},
		{
			name:     "malformed url control byte triggers parse error",
			raw:      "http://bad\x7fhost:11434",
			wantHost: "",
			wantPort: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotHost, gotPort := parseHostPort(tc.raw)
			if gotHost != tc.wantHost || gotPort != tc.wantPort {
				t.Fatalf("parseHostPort(%q) = (%q, %q), want (%q, %q)", tc.raw, gotHost, gotPort, tc.wantHost, tc.wantPort)
			}
		})
	}
}

func TestAdapter_DetectDisabledAndTestDefaultGuards(t *testing.T) {
	var a Adapter

	t.Run("disabledLocal returns true for LLM_DISABLE_LOCAL_OLLAMA", func(t *testing.T) {
		t.Setenv(zqkenv.DisableLocalOllama().Name(), "")
		t.Setenv("LLM_DISABLE_LOCAL_OLLAMA", "1")
		if !disabledLocal() {
			t.Fatal("expected disabledLocal() true when LLM_DISABLE_LOCAL_OLLAMA=1")
		}
		if a.Detect(&llm.Config{}) {
			t.Fatal("expected Detect false when LLM_DISABLE_LOCAL_OLLAMA=1")
		}

		t.Setenv("LLM_DISABLE_LOCAL_OLLAMA", "true")
		if !disabledLocal() {
			t.Fatal("expected disabledLocal() true when LLM_DISABLE_LOCAL_OLLAMA=true")
		}
	})

	t.Run("Detect returns false in test when neither disabled nor explicitly enabled", func(t *testing.T) {
		t.Setenv("LLM_DISABLE_LOCAL_OLLAMA", "")
		t.Setenv(zqkenv.DisableLocalOllama().Name(), "")
		t.Setenv("LLM_ENABLE_LOCAL_OLLAMA", "")
		t.Setenv(zqkenv.ForceLocalOllama().Name(), "")
		t.Setenv("FORCE_LOCAL_OLLAMA", "")

		if a.Detect(&llm.Config{}) {
			t.Fatal("expected Detect false in test environment without opt-in flags")
		}
	})
}

func TestAdapter_FillDefaultsEmptyEnvAndModelClassificationBoundaries(t *testing.T) {
	t.Setenv("OLLAMA_HOST", "")
	t.Setenv("OLLAMA_MODEL", "")
	t.Setenv("OLLAMA_EMBED_MODEL", "")

	cfg := &llm.Config{}
	var a Adapter
	a.FillDefaults(cfg)

	if cfg.BaseURL != defaultBaseURL {
		t.Fatalf("BaseURL = %q, want %q", cfg.BaseURL, defaultBaseURL)
	}
	if cfg.ChatModel != defaultChat {
		t.Fatalf("ChatModel = %q, want %q", cfg.ChatModel, defaultChat)
	}
	if cfg.EmbedModel != defaultEmbed {
		t.Fatalf("EmbedModel = %q, want %q", cfg.EmbedModel, defaultEmbed)
	}
	if cfg.APIKey != dummyAPIKey {
		t.Fatalf("APIKey = %q, want %q", cfg.APIKey, dummyAPIKey)
	}
	if cfg.Timeout != defaultTimeout {
		t.Fatalf("Timeout = %v, want %v", cfg.Timeout, defaultTimeout)
	}
	if cfg.Provider != id {
		t.Fatalf("Provider = %q, want %q", cfg.Provider, id)
	}

	role, ok := a.ClassifyModel("Qwen2.5Coder:14b")
	if !ok || role != llm.ModelRoleCodeDraft {
		t.Fatalf("ClassifyModel(Qwen2.5Coder:14b) = (%q, %v), want (%q, true)", role, ok, llm.ModelRoleCodeDraft)
	}
}

func TestAdapter_MatchHostWithoutPortAndNormalizeHTTPS(t *testing.T) {
	t.Setenv("OLLAMA_HOST", "ollama.lan")

	var a Adapter
	if !a.Match("", "http://ollama.lan:22434/v1") {
		t.Fatal("expected Match true when OLLAMA_HOST omits port and hostname matches")
	}
	if a.Match("", "http://other.lan:22434/v1") {
		t.Fatal("expected Match false for unrelated host and non-default port")
	}
	if got := normalizeBaseURL("https://ollama.lan:11434"); got != "https://ollama.lan:11434/v1" {
		t.Fatalf("normalizeBaseURL https = %q, want https://ollama.lan:11434/v1", got)
	}
}
