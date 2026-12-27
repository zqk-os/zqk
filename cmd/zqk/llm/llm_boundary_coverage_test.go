package llm

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	hfadapter "github.com/zqk-os/zqk/pkg/adapters/huggingface"
	llmpkg "github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errWriter struct {
	err error
}

func (w errWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

func executeLLMCmd(ctx context.Context, args ...string) (string, error) {
	cmd := NewLLMCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	if ctx != nil {
		cmd.SetContext(ctx)
	}
	err := cmd.Execute()
	return buf.String(), err
}

func writeJSONResponse(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func createRichLocalCheckpoint(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	header := []byte(`{"weight":{"dtype":"BF16","shape":[2,2],"data_offsets":[0,8]}}`)
	var stBuf bytes.Buffer
	if err := binary.Write(&stBuf, binary.LittleEndian, uint64(len(header))); err != nil {
		t.Fatalf("write safetensors length: %v", err)
	}
	if _, err := stBuf.Write(header); err != nil {
		t.Fatalf("write safetensors header: %v", err)
	}
	if _, err := stBuf.Write(make([]byte, 8)); err != nil {
		t.Fatalf("write safetensors payload: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "model.safetensors"), stBuf.Bytes(), paths.FilePerm644); err != nil {
		t.Fatalf("write safetensors: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "model-Q4_K_M.gguf"), append([]byte("GGUF"), make([]byte, 64)...), paths.FilePerm644); err != nil {
		t.Fatalf("write gguf: %v", err)
	}
	cfgJSON := `{"model_type":"llama","architectures":["LlamaForCausalLM"],"torch_dtype":"bfloat16","quantization_config":{"quant_method":"awq"}}`
	if err := fileutil.WriteFile(filepath.Join(dir, "config.json"), []byte(cfgJSON), paths.FilePerm644); err != nil {
		t.Fatalf("write config.json: %v", err)
	}
	return dir
}

func createFakeRuntimeBinDir(t *testing.T, names ...string) string {
	t.Helper()
	binDir := t.TempDir()
	for _, name := range names {
		script := []byte("#!/bin/sh\nexit 0\n")
		if err := fileutil.WriteFile(filepath.Join(binDir, name), script, paths.DirPerm755); err != nil {
			t.Fatalf("write fake binary %s: %v", name, err)
		}
	}
	return binDir
}

func parseHostPort(t *testing.T, rawURL string) (string, string) {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse url %q: %v", rawURL, err)
	}
	port := parsed.Port()
	if _, convErr := strconv.Atoi(port); convErr != nil {
		t.Fatalf("invalid port in %q: %v", rawURL, convErr)
	}
	return parsed.Hostname(), port
}

func TestLLMList_TableYAMLAndCancelledContext(t *testing.T) {
	tableOut, err := executeLLMCmd(context.Background(), "list", "--format", "table")
	if err != nil {
		t.Fatalf("llm list table failed: %v", err)
	}
	if !strings.Contains(tableOut, "PROVIDER") || !strings.Contains(tableOut, "(local/none)") {
		t.Fatalf("expected table header and local auth marker, got:\n%s", tableOut)
	}

	yamlOut, err := executeLLMCmd(context.Background(), "list", "--format", "yaml")
	if err != nil {
		t.Fatalf("llm list yaml failed: %v", err)
	}
	var views []ProviderProfileView
	if err := yaml.Unmarshal([]byte(yamlOut), &views); err != nil {
		t.Fatalf("unmarshal list yaml: %v", err)
	}
	if len(views) == 0 {
		t.Fatalf("expected non-empty YAML provider views")
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executeLLMCmd(cancelledCtx, "list"); err == nil {
		t.Fatalf("expected error on cancelled context for llm list")
	}
}

func TestLLMSelect_OverridesTableYAMLAndNegativeBoundaries(t *testing.T) {
	projDir := t.TempDir()
	t.Chdir(projDir)

	cfgDir := filepath.Join(projDir, paths.ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	existingYAML := "project_name: demo\nllm:\n  api_key: secret-1\n  secondary_api_key: secret-2\n"
	cfgPath := filepath.Join(cfgDir, paths.ZqkConfigFileName)
	if err := fileutil.WriteFile(cfgPath, []byte(existingYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write existing config: %v", err)
	}

	out, err := executeLLMCmd(context.Background(),
		"select", "anthropic",
		"--model", "claude-custom",
		"--base-url", "https://example.invalid/v1",
		"--secondary", "ollama",
		"--secondary-model", "qwen-local",
		"--format", "table",
	)
	if err != nil {
		t.Fatalf("llm select with overrides failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Required Auth Env:") || !strings.Contains(out, "Secondary Provider:") {
		t.Fatalf("expected table auth and secondary lines, got:\n%s", out)
	}

	written, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read updated config: %v", err)
	}
	text := string(written)
	if strings.Contains(text, "secret-1") || strings.Contains(text, "secret-2") {
		t.Fatalf("API keys must be stripped from config:\n%s", text)
	}
	if !strings.Contains(text, "project_name: demo") || !strings.Contains(text, "qwen-local") {
		t.Fatalf("expected preserved project_name and secondary model:\n%s", text)
	}

	yamlOut, err := executeLLMCmd(context.Background(), "select", "ollama", "--project-root", projDir, "--format", "yml")
	if err != nil {
		t.Fatalf("llm select yaml failed: %v", err)
	}
	if !strings.Contains(yamlOut, "provider: ollama") {
		t.Fatalf("expected yaml provider output, got:\n%s", yamlOut)
	}
}

func TestLLMSelect_ErrorPaths(t *testing.T) {
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executeLLMCmd(cancelledCtx, "select", "ollama", "--project-root", t.TempDir()); err == nil {
		t.Fatalf("expected cancelled context error")
	}

	// Corrupt existing config/zqk.yaml must fail closed.
	corruptRoot := t.TempDir()
	corruptDir := filepath.Join(corruptRoot, paths.ConfigDir)
	if err := fileutil.MkdirAll(corruptDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir corrupt config dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(corruptDir, paths.ZqkConfigFileName), []byte(":\n  - [bad"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt yaml: %v", err)
	}
	if _, err := executeLLMCmd(context.Background(), "select", "ollama", "--project-root", corruptRoot); err == nil || !strings.Contains(err.Error(), "parse existing") {
		t.Fatalf("expected parse existing error on corrupt yaml, got %v", err)
	}

	// Regular file passed as --project-root causes MkdirAll failure.
	fileAsRoot := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(fileAsRoot, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	if _, err := executeLLMCmd(context.Background(), "select", "ollama", "--project-root", fileAsRoot); err == nil || !strings.Contains(err.Error(), "create config directory") {
		t.Fatalf("expected create config directory error, got %v", err)
	}
}

func TestLLMTest_TableYAMLNoArgsAndFailureBoundaries(t *testing.T) {
	llmpkg.ResetCircuitBreakers()
	t.Cleanup(llmpkg.ResetCircuitBreakers)

	t.Setenv("OPENAI_API_KEY", "test-ephemeral-key")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSONResponse(w, map[string]any{
			"choices": []map[string]any{
				{"finish_reason": "stop", "message": map[string]any{"content": "OK"}},
			},
		})
	}))
	defer srv.Close()

	// Table output with cloud preset (auth env var) and whitespace response (approxTokens < 1).
	tableOut, err := executeLLMCmd(context.Background(),
		"test", "openai",
		"--base-url", srv.URL,
		"--model", "gpt-test",
		"--timeout", "3s",
		"--format", "table",
	)
	if err != nil {
		t.Fatalf("llm test table failed: %v\n%s", err, tableOut)
	}
	if !strings.Contains(tableOut, "Status:         OK") || !strings.Contains(tableOut, "gpt-test") {
		t.Fatalf("expected OK table output with model override, got:\n%s", tableOut)
	}

	// Zero-arg invocation with YAML format.
	yamlOut, err := executeLLMCmd(context.Background(),
		"test",
		"--base-url", srv.URL,
		"--model", "default-override",
		"--format", "yaml",
	)
	if err != nil {
		t.Fatalf("llm test yaml (no args) failed: %v\n%s", err, yamlOut)
	}
	if !strings.Contains(yamlOut, "reachable: true") {
		t.Fatalf("expected reachable: true in YAML output, got:\n%s", yamlOut)
	}

	// Unsupported format returns render error.
	if _, err := executeLLMCmd(context.Background(), "test", "ollama", "--base-url", srv.URL, "--format", "xml"); err == nil || !strings.Contains(err.Error(), "unsupported format") {
		t.Fatalf("expected unsupported format error, got %v", err)
	}

	// Table output on dead endpoint reports FAILED and Error line.
	dead := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	failOut, failErr := executeLLMCmd(context.Background(), "test", "ollama", "--base-url", deadURL, "--timeout", "1s", "--format", "table")
	if failErr == nil {
		t.Fatalf("expected error on dead server")
	}
	if !strings.Contains(failOut, "Status:         FAILED") || !strings.Contains(failOut, "Error:") {
		t.Fatalf("expected FAILED and Error lines in table output, got:\n%s", failOut)
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executeLLMCmd(cancelledCtx, "test", "ollama", "--base-url", srv.URL); err == nil {
		t.Fatalf("expected cancelled context error")
	}
}

func TestLLMInspect_TableYAMLWarningsAndErrors(t *testing.T) {
	ckptDir := createRichLocalCheckpoint(t)
	fakeBinDir := createFakeRuntimeBinDir(t, "vllm")
	t.Setenv("PATH", fakeBinDir)

	tableOut, err := executeLLMCmd(context.Background(), "inspect", ckptDir, "--format", "table")
	if err != nil {
		t.Fatalf("llm inspect table failed: %v\n%s", err, tableOut)
	}
	for _, want := range []string{"Model Type:", "Architectures:", "DType:", "Quantization:", "Warnings:", "installed", "missing"} {
		if !strings.Contains(tableOut, want) {
			t.Errorf("inspect table missing %q in:\n%s", want, tableOut)
		}
	}

	yamlOut, err := executeLLMCmd(context.Background(), "inspect", ckptDir, "--format", "yaml")
	if err != nil {
		t.Fatalf("llm inspect yaml failed: %v", err)
	}
	if !strings.Contains(yamlOut, "model_type: llama") {
		t.Fatalf("expected model_type in inspect yaml:\n%s", yamlOut)
	}

	if _, err := executeLLMCmd(context.Background(), "inspect", "not-a-valid-checkpoint-path"); err == nil || !strings.Contains(err.Error(), "inspect checkpoint") {
		t.Fatalf("expected inspect checkpoint error, got %v", err)
	}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executeLLMCmd(cancelledCtx, "inspect", ckptDir); err == nil {
		t.Fatalf("expected cancelled context error for llm inspect")
	}
}

func TestLLMServe_TableStatesAndErrors(t *testing.T) {
	ckptDir := createRichLocalCheckpoint(t)
	projDir := t.TempDir()
	t.Chdir(projDir)

	// 1. No runtime installed + --register with empty --project-root (falls back to cwd) + warnings.
	emptyBinDir := t.TempDir()
	t.Setenv("PATH", emptyBinDir)
	tableOut, err := executeLLMCmd(context.Background(), "serve", ckptDir, "--register", "--format", "table")
	if err != nil {
		t.Fatalf("llm serve (uninstalled, register) failed: %v\n%s", err, tableOut)
	}
	for _, want := range []string{"Install Runtime:", "Then Start With:", "Config Updated:", "Warning:"} {
		if !strings.Contains(tableOut, want) {
			t.Errorf("serve uninstalled table missing %q in:\n%s", want, tableOut)
		}
	}

	// 2. --start when runtime not installed returns non-nil result AND serveErr.
	startOut, startErr := executeLLMCmd(context.Background(), "serve", ckptDir, "--start", "--register=false", "--format", "table")
	if startErr == nil || !strings.Contains(startErr.Error(), "not installed") {
		t.Fatalf("expected not installed error on --start, got err=%v out=%s", startErr, startOut)
	}

	// 3. Installed runtime (without --start) prints Start Command.
	fakeBinDir := createFakeRuntimeBinDir(t, "vllm")
	t.Setenv("PATH", fakeBinDir)
	installedOut, err := executeLLMCmd(context.Background(), "serve", ckptDir, "--runtime", "vllm", "--register=false", "--format", "table")
	if err != nil {
		t.Fatalf("llm serve (installed) failed: %v\n%s", err, installedOut)
	}
	if !strings.Contains(installedOut, "Start Command:") {
		t.Fatalf("expected Start Command for installed runtime, got:\n%s", installedOut)
	}

	// 4. Server already running at host:port prints already running.
	runningSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			writeJSONResponse(w, map[string]any{"data": []map[string]any{{"id": "served-model-1"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer runningSrv.Close()
	host, port := parseHostPort(t, runningSrv.URL)
	runningOut, err := executeLLMCmd(context.Background(),
		"serve", ckptDir,
		"--host", host,
		"--port", port,
		"--register=false",
		"--format", "table",
	)
	if err != nil {
		t.Fatalf("llm serve (already running) failed: %v\n%s", err, runningOut)
	}
	if !strings.Contains(runningOut, "already running") || !strings.Contains(runningOut, "served-model-1") {
		t.Fatalf("expected already running output, got:\n%s", runningOut)
	}
}

func TestLLMServe_NegativeBoundaries(t *testing.T) {
	ckptDir := createRichLocalCheckpoint(t)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executeLLMCmd(cancelledCtx, "serve", ckptDir); err == nil {
		t.Fatalf("expected cancelled context error for llm serve")
	}

	if _, err := executeLLMCmd(context.Background(), "serve", "not-a-valid-path"); err == nil || !strings.Contains(err.Error(), "prepare local server") {
		t.Fatalf("expected prepare local server error, got %v", err)
	}

	if _, err := executeLLMCmd(context.Background(), "serve", ckptDir, "--runtime", "nonexistent-rt"); err == nil || !strings.Contains(err.Error(), "prepare local server") {
		t.Fatalf("expected prepare local server error for unknown runtime, got %v", err)
	}

	if _, err := executeLLMCmd(context.Background(), "serve", ckptDir, "--register=false", "--format", "xml"); err == nil || !strings.Contains(err.Error(), "unsupported format") {
		t.Fatalf("expected unsupported format error for llm serve, got %v", err)
	}
}

func TestLLMStatus_ReadyListeningNotReadyAndErrors(t *testing.T) {
	llmpkg.ResetCircuitBreakers()
	t.Cleanup(llmpkg.ResetCircuitBreakers)

	// 1. Live READY server rendered in table format + --no-benchmark in yaml.
	readySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			writeJSONResponse(w, map[string]any{"data": []map[string]any{{"id": "ready-model-1"}}})
			return
		}
		writeJSONResponse(w, map[string]any{
			"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]any{"content": "one two"}}},
			"usage":   map[string]any{"completion_tokens": 5},
		})
	}))
	defer readySrv.Close()

	tableOut, err := executeLLMCmd(context.Background(), "status", "huggingface-local", "--base-url", readySrv.URL+"/v1", "--format", "table")
	if err != nil {
		t.Fatalf("llm status ready table failed: %v\n%s", err, tableOut)
	}
	for _, want := range []string{"STATUS:", "READY", "SERVED MODELS:", "ready-model-1", "MESSAGE:"} {
		if !strings.Contains(tableOut, want) {
			t.Errorf("status ready table missing %q in:\n%s", want, tableOut)
		}
	}

	noBenchOut, err := executeLLMCmd(context.Background(), "status", "huggingface-local", "--base-url", readySrv.URL+"/v1", "--no-benchmark", "--format", "yaml")
	if err != nil {
		t.Fatalf("llm status --no-benchmark yaml failed: %v", err)
	}
	if !strings.Contains(noBenchOut, "ready: true") {
		t.Fatalf("expected ready: true in yaml output:\n%s", noBenchOut)
	}

	// 2. Listening (/models 200) but completion fails (500) -> LISTENING (NOT READY) + error.
	halfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			writeJSONResponse(w, map[string]any{"data": []map[string]any{{"id": "half-model"}}})
			return
		}
		http.Error(w, "model loading", http.StatusServiceUnavailable)
	}))
	defer halfSrv.Close()

	halfOut, halfErr := executeLLMCmd(context.Background(), "status", "huggingface-local", "--base-url", halfSrv.URL+"/v1", "--format", "table")
	if halfErr == nil {
		t.Fatalf("expected error when server is listening but not ready")
	}
	if !strings.Contains(halfOut, "LISTENING (NOT READY)") {
		t.Fatalf("expected LISTENING (NOT READY) in table output:\n%s", halfOut)
	}

	// 3. Unsupported format and cancelled context fail closed.
	if _, err := executeLLMCmd(context.Background(), "status", "huggingface-local", "--base-url", readySrv.URL+"/v1", "--no-benchmark", "--format", "xml"); err == nil || !strings.Contains(err.Error(), "unsupported format") {
		t.Fatalf("expected unsupported format error, got %v", err)
	}
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executeLLMCmd(cancelledCtx, "status", "huggingface-local", "--base-url", readySrv.URL+"/v1"); err == nil {
		t.Fatalf("expected cancelled context error for llm status")
	}
}

func TestLLMHelpers_AnnotateAndRenderOutputBoundaries(t *testing.T) {
	bareCmd := &cobra.Command{Use: "probe"}
	annotateModelTimeoutClass(bareCmd)
	if bareCmd.Annotations == nil {
		t.Fatalf("expected annotateModelTimeoutClass to initialize nil Annotations map")
	}

	var buf bytes.Buffer
	if err := renderLLMOutput(&buf, "text", map[string]string{"k": "v"}, func(b *bytes.Buffer) {
		b.WriteString("hello-text")
	}); err != nil {
		t.Fatalf("renderLLMOutput text failed: %v", err)
	}
	if buf.String() != "hello-text" {
		t.Fatalf("unexpected text output %q", buf.String())
	}

	// JSON encode failure on unsupported channel type.
	if err := renderLLMOutput(&buf, "json", make(chan int), func(_ *bytes.Buffer) {}); err == nil {
		t.Fatalf("expected JSON encoding error for channel payload")
	}

	// Writer failure propagates deterministically.
	boom := errors.New("write failure")
	if err := renderLLMOutput(errWriter{err: boom}, "yaml", map[string]string{"a": "b"}, func(_ *bytes.Buffer) {}); !errors.Is(err, boom) {
		t.Fatalf("expected writer error %v, got %v", boom, err)
	}
}

func TestLLMTextRenderers_PinLayout(t *testing.T) {
	t.Parallel()
	var inspect bytes.Buffer
	writeCheckpointInfoText(&inspect, &hfadapter.CheckpointInfo{
		Target:        "org/model",
		Source:        "hub",
		Format:        "safetensors",
		ModelType:     "llama",
		Architectures: []string{"LlamaForCausalLM"},
		DType:         "bfloat16",
		HumanSize:     "14.2 GiB",
		TotalBytes:    15250000000,
		Memory:        hfadapter.MemoryEstimate{EstimatedVRAMHuman: "16 GiB", EstimatedRAMHuman: "18 GiB", Formula: "w*1.2"},
		Mount:         &hfadapter.MountInfo{IsNetworkMount: true, FSType: "nfs", MountPoint: "/mnt/models"},
		Warnings:      []string{"cache smaller than model"},
		Runtimes: []hfadapter.RuntimeCandidate{
			{Name: "vllm", Installed: true, Recommended: true, DefaultPort: 8000, ServeCommand: "vllm serve org/model"},
			{Name: "a-very-long-runtime-name-x", DefaultPort: 11434, InstallHint: "brew install x"},
		},
	})
	const wantInspect = "Target:          org/model (hub)\n" +
		"Format:          safetensors\n" +
		"Model Type:      llama\n" +
		"Architectures:   LlamaForCausalLM\n" +
		"DType:           bfloat16\n" +
		"Disk Size:       14.2 GiB (15250000000 bytes)\n" +
		"Estimated VRAM:  16 GiB\n" +
		"Estimated RAM:   18 GiB\n" +
		"Memory Formula:  w*1.2\n" +
		"Mount:           nfs (network/FUSE at /mnt/models)\n" +
		"\n" +
		"Warnings:\n" +
		"  - cache smaller than model\n" +
		"\n" +
		"Compatible Local Runtimes:\n" +
		"RUNTIME                    STATUS     PORT   COMMAND / INSTALL\n" +
		"vllm                       installed* 8000   vllm serve org/model\n" +
		"a-very-long-runtime-name-x missing    11434  brew install x\n"
	if inspect.String() != wantInspect {
		t.Errorf("inspect text:\n got: %q\nwant: %q", inspect.String(), wantInspect)
	}
	var status bytes.Buffer
	writeEndpointStatusText(&status, &hfadapter.EndpointStatus{
		Provider:     "openai-compatible",
		BaseURL:      "http://127.0.0.1:8000",
		Listening:    true,
		ServedModels: []string{"m1", "m2"},
		LatencyMs:    42,
		TokensPerSec: 12.5,
		BreakerState: "closed",
		Message:      "warming up",
	})
	const wantStatus = "STATUS:          LISTENING (NOT READY)\n" +
		"PROVIDER:        openai-compatible\n" +
		"ENDPOINT:        http://127.0.0.1:8000\n" +
		"SERVED MODELS:   m1, m2\n" +
		"LATENCY:         42ms\n" +
		"SPEED:           12.50 tok/s\n" +
		"BREAKER STATE:   closed\n" +
		"MESSAGE:         warming up\n"
	if status.String() != wantStatus {
		t.Errorf("status text:\n got: %q\nwant: %q", status.String(), wantStatus)
	}
}
