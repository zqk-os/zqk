package llm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	llmpkg "github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLLMListCommand(t *testing.T) {
	cmd := NewLLMCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"list", "--format", "json"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("zqk llm list --format json failed: %v", err)
	}

	var views []ProviderProfileView
	if err := json.Unmarshal(out.Bytes(), &views); err != nil {
		t.Fatalf("failed to decode JSON output: %v\noutput=%s", err, out.String())
	}
	if len(views) < 8 {
		t.Fatalf("expected at least 8 provider profiles, got %d", len(views))
	}

	foundAnthropic := false
	foundOllama := false
	for _, v := range views {
		if v.Provider == "anthropic" {
			foundAnthropic = true
			if v.AuthEnvVar != "ANTHROPIC_API_KEY" {
				t.Errorf("anthropic auth_env_var = %q, want ANTHROPIC_API_KEY", v.AuthEnvVar)
			}
		}
		if v.Provider == "ollama" {
			foundOllama = true
		}
	}
	if !foundAnthropic || !foundOllama {
		t.Fatalf("expected both anthropic and ollama profiles, foundAnthropic=%v foundOllama=%v", foundAnthropic, foundOllama)
	}
}

func TestLLMSelectCommand_NeverWritesAPIKeys(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-super-secret-value")

	cmd := NewLLMCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"select", "ollama", "--secondary", "anthropic", "--project-root", tempDir})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("zqk llm select failed: %v", err)
	}

	cfgPath := filepath.Join(tempDir, paths.ConfigDir, paths.ZqkConfigFileName)
	raw, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed reading written config/zqk.yaml: %v", err)
	}
	content := string(raw)
	if !strings.Contains(content, "provider: ollama") {
		t.Errorf("expected primary provider ollama in config:\n%s", content)
	}
	if !strings.Contains(content, "secondary_provider: anthropic") {
		t.Errorf("expected secondary_provider anthropic in config:\n%s", content)
	}
	if strings.Contains(content, "sk-ant-super-secret-value") || strings.Contains(content, "api_key") {
		t.Fatalf("config/zqk.yaml must NEVER contain API keys:\n%s", content)
	}
}

func TestLLMTestCommand_SuccessAndFailClosed(t *testing.T) {
	llmpkg.ResetCircuitBreakers()
	t.Cleanup(llmpkg.ResetCircuitBreakers)

	// 1. Live mock OpenAI-compatible server -> probe succeeds and reports provider, model, latency, tokens/sec, breaker state.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"finish_reason": "stop", "message": map[string]any{"content": "OK"}},
			},
		})
	}))
	defer srv.Close()

	cmd := NewLLMCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"test", "ollama", "--base-url", srv.URL, "--format", "json"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("zqk llm test against mock server failed: %v\noutput=%s", err, out.String())
	}
	var res ProviderProbeResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("failed decoding probe JSON: %v\noutput=%s", err, out.String())
	}
	if !res.Reachable || res.Provider != "ollama" || res.BreakerState != "closed" {
		t.Fatalf("unexpected probe result: %+v", res)
	}

	// 2. Closed server -> probe fails closed with non-zero error (no mock text!).
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadSrv.URL
	deadSrv.Close()

	failCmd := NewLLMCmd()
	var failOut bytes.Buffer
	failCmd.SetOut(&failOut)
	failCmd.SetErr(&failOut)
	failCmd.SetArgs([]string{"test", "ollama", "--base-url", deadURL, "--timeout", "1s", "--format", "json"})

	err := failCmd.Execute()
	if err == nil {
		t.Fatalf("expected non-zero error when provider is unreachable, got nil (output=%s)", failOut.String())
	}
	if strings.Contains(failOut.String(), "[mock-fallback]") {
		t.Fatalf("must not emit mock fallback text on failure: %s", failOut.String())
	}
}
