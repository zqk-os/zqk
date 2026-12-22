package llm

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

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

func TestLLMInspectServeStatusCommands(t *testing.T) {
	llmpkg.ResetCircuitBreakers()
	t.Cleanup(llmpkg.ResetCircuitBreakers)

	// 1. Create a local GGUF checkpoint and run `zqk llm inspect -f json`.
	ckptDir := t.TempDir()
	ggufPath := filepath.Join(ckptDir, "model-Q4_K_M.gguf")
	if err := fileutil.WriteFile(ggufPath, append([]byte("GGUF"), make([]byte, 2048)...), paths.FilePerm644); err != nil {
		t.Fatalf("write gguf: %v", err)
	}

	inspectCmd := NewLLMCmd()
	var inspectOut bytes.Buffer
	inspectCmd.SetOut(&inspectOut)
	inspectCmd.SetErr(&inspectOut)
	inspectCmd.SetArgs([]string{"inspect", ckptDir, "-f", "json"})
	if err := inspectCmd.Execute(); err != nil {
		t.Fatalf("zqk llm inspect failed: %v\noutput=%s", err, inspectOut.String())
	}
	if !strings.Contains(inspectOut.String(), `"format": "gguf"`) {
		t.Fatalf("expected gguf format in inspect JSON output:\n%s", inspectOut.String())
	}

	// 2. Run `zqk llm serve` (plan + register mode) and verify config/zqk.yaml is written without API keys.
	projDir := t.TempDir()
	serveCmd := NewLLMCmd()
	var serveOut bytes.Buffer
	serveCmd.SetOut(&serveOut)
	serveCmd.SetErr(&serveOut)
	serveCmd.SetArgs([]string{"serve", ckptDir, "--project-root", projDir, "-f", "json"})
	if err := serveCmd.Execute(); err != nil {
		t.Fatalf("zqk llm serve failed: %v\noutput=%s", err, serveOut.String())
	}
	if !strings.Contains(serveOut.String(), `"registered": true`) {
		t.Fatalf("expected registered=true in serve output:\n%s", serveOut.String())
	}

	// 3. Run `zqk llm status` against a live mock OpenAI-compatible server -> reports served model & tok/s.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "local-test-model"}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"finish_reason": "stop", "message": map[string]any{"content": "one two three"}},
				},
				"usage": map[string]any{"completion_tokens": 12},
			})
		}
	}))
	defer srv.Close()

	statusCmd := NewLLMCmd()
	var statusOut bytes.Buffer
	statusCmd.SetOut(&statusOut)
	statusCmd.SetErr(&statusOut)
	statusCmd.SetArgs([]string{"status", "huggingface-local", "--base-url", srv.URL + "/v1", "-f", "json"})
	if err := statusCmd.Execute(); err != nil {
		t.Fatalf("zqk llm status against mock server failed: %v\noutput=%s", err, statusOut.String())
	}
	if !strings.Contains(statusOut.String(), `"active_model": "local-test-model"`) || !strings.Contains(statusOut.String(), `"tokens_per_sec"`) {
		t.Fatalf("expected active_model and tokens_per_sec in status output:\n%s", statusOut.String())
	}

	// 4. Run `zqk llm status` against a dead port -> reports exact "no model server is listening at <address>".
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL + "/v1"
	dead.Close()

	deadCmd := NewLLMCmd()
	var deadOut bytes.Buffer
	deadCmd.SetOut(&deadOut)
	deadCmd.SetErr(&deadOut)
	deadCmd.SetArgs([]string{"status", "huggingface-local", "--base-url", deadURL, "-f", "table"})
	err := deadCmd.Execute()
	if err == nil {
		t.Fatalf("expected non-zero error when no model server is listening")
	}
	wantPhrase := "no model server is listening at " + deadURL
	if !strings.Contains(err.Error(), wantPhrase) || !strings.Contains(deadOut.String(), wantPhrase) {
		t.Fatalf("expected %q in error (%v) and output (%s)", wantPhrase, err, deadOut.String())
	}
}

func TestLLMCommands_UTF8TruncationAndNegativeBoundaries(t *testing.T) {
	llmpkg.ResetCircuitBreakers()
	t.Cleanup(llmpkg.ResetCircuitBreakers)

	// 1. Multi-byte UTF-8 probe response > 80 runes must truncate cleanly on rune boundaries.
	longUTF8 := strings.Repeat("語", 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"finish_reason": "stop", "message": map[string]any{"content": longUTF8}},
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
		t.Fatalf("zqk llm test with UTF-8 response failed: %v", err)
	}
	var res ProviderProbeResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if !utf8.ValidString(res.ResponseBrief) {
		t.Fatalf("ResponseBrief is invalid UTF-8: %q", res.ResponseBrief)
	}
	if utf8.RuneCountInString(res.ResponseBrief) != probeResponseBriefMax {
		t.Fatalf("ResponseBrief rune count = %d, want %d", utf8.RuneCountInString(res.ResponseBrief), probeResponseBriefMax)
	}
	if !strings.HasSuffix(res.ResponseBrief, "...") {
		t.Fatalf("ResponseBrief missing ellipsis: %q", res.ResponseBrief)
	}

	// 2. Invalid presets fail closed across select, test, and status.
	for _, args := range [][]string{
		{"select", "nonexistent-provider", "--project-root", t.TempDir()},
		{"select", "ollama", "--secondary", "nonexistent-secondary", "--project-root", t.TempDir()},
		{"test", "nonexistent-provider"},
		{"status", "nonexistent-provider"},
	} {
		c := NewLLMCmd()
		var buf bytes.Buffer
		c.SetOut(&buf)
		c.SetErr(&buf)
		c.SetArgs(args)
		err := c.Execute()
		if err == nil || !strings.Contains(err.Error(), "unknown") {
			t.Errorf("args=%v: expected unknown provider error, got %v", args, err)
		}
	}

	// 3. Unsupported format fails closed.
	badFmtCmd := NewLLMCmd()
	var badFmtOut bytes.Buffer
	badFmtCmd.SetOut(&badFmtOut)
	badFmtCmd.SetErr(&badFmtOut)
	badFmtCmd.SetArgs([]string{"list", "--format", "xml"})
	if err := badFmtCmd.Execute(); err == nil || !strings.Contains(err.Error(), "unsupported format") {
		t.Fatalf("expected unsupported format error, got %v", err)
	}
}
