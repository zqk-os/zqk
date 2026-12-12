package huggingface

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAdapter_HostedAndLocalDefaults(t *testing.T) {
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "hf_test_hub_token")

	var a Adapter
	if !a.Match("huggingface", "") || !a.Match("hf", "") || !a.Match("huggingface-local", "") {
		t.Fatalf("expected adapter to match huggingface, hf, and huggingface-local")
	}
	if !a.IsPublicCloud("https://router.huggingface.co/v1") {
		t.Fatalf("expected router.huggingface.co to be recognized as public cloud")
	}
	if a.IsPublicCloud("http://127.0.0.1:8000/v1") {
		t.Fatalf("expected loopback endpoint not to be public cloud")
	}

	hostedCfg := &llm.Config{Provider: "hf"}
	a.FillDefaults(hostedCfg)
	if hostedCfg.Provider != ProviderID {
		t.Errorf("provider = %q, want %q", hostedCfg.Provider, ProviderID)
	}
	if hostedCfg.BaseURL != defaultHostedBaseURL {
		t.Errorf("base_url = %q, want %q", hostedCfg.BaseURL, defaultHostedBaseURL)
	}
	if hostedCfg.APIKey != "hf_test_hub_token" {
		t.Errorf("api_key = %q, want fallback HUGGING_FACE_HUB_TOKEN", hostedCfg.APIKey)
	}

	localCfg := &llm.Config{Provider: LocalProviderID}
	a.FillDefaults(localCfg)
	if localCfg.BaseURL != defaultLocalBaseURL {
		t.Errorf("local base_url = %q, want %q", localCfg.BaseURL, defaultLocalBaseURL)
	}
	if localCfg.Timeout != llm.DefaultColdLoadLLMTimeout {
		t.Errorf("local timeout = %s, want %s (cold-load timeout)", localCfg.Timeout, llm.DefaultColdLoadLLMTimeout)
	}
}

func TestInspectCheckpoint_LocalSafetensors(t *testing.T) {
	dir := t.TempDir()

	// Write a minimal valid .safetensors file with binary header.
	headerJSON := `{"model.embed_tokens.weight":{"dtype":"BF16","shape":[1000,64],"data_offsets":[0,128000]},"__metadata__":{"format":"pt"}}`
	stPath := filepath.Join(dir, "model.safetensors")
	var stBuf bytes.Buffer
	if err := binary.Write(&stBuf, binary.LittleEndian, uint64(len(headerJSON))); err != nil {
		t.Fatalf("write header len: %v", err)
	}
	stBuf.WriteString(headerJSON)
	stBuf.Write(make([]byte, 128000))
	if err := fileutil.WriteFile(stPath, stBuf.Bytes(), paths.FilePerm600); err != nil {
		t.Fatalf("write safetensors: %v", err)
	}

	// Write config.json, tokenizer_config.json, and README.md frontmatter.
	configJSON := `{"model_type":"qwen2","architectures":["Qwen2ForCausalLM"],"torch_dtype":"bfloat16","hidden_size":4096,"num_hidden_layers":32,"num_attention_heads":32,"num_key_value_heads":8,"max_position_embeddings":32768}`
	if err := fileutil.WriteFile(filepath.Join(dir, "config.json"), []byte(configJSON), paths.FilePerm600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}
	tokJSON := `{"tokenizer_class":"Qwen2Tokenizer","chat_template":"{% for m in messages %}{{ m.content }}{% endfor %}","model_max_length":32768}`
	if err := fileutil.WriteFile(filepath.Join(dir, "tokenizer_config.json"), []byte(tokJSON), paths.FilePerm600); err != nil {
		t.Fatalf("write tokenizer_config.json: %v", err)
	}
	readme := "---\nlicense: apache-2.0\npipeline_tag: text-generation\nlibrary_name: transformers\ntags:\n  - vllm\n---\n# Model Card\n"
	if err := fileutil.WriteFile(filepath.Join(dir, "README.md"), []byte(readme), paths.FilePerm600); err != nil {
		t.Fatalf("write README.md: %v", err)
	}

	info, err := InspectCheckpoint(context.Background(), dir, InspectOptions{
		GOOS:   "darwin",
		GOARCH: "arm64",
		LookPathFn: func(name string) (string, error) {
			if name == "mlx_lm.server" {
				return "/usr/local/bin/mlx_lm.server", nil
			}
			return "", errors.New("not found")
		},
		MountOptions: MountOptions{
			StatMountFn: func(string) (RawMountStats, error) {
				return RawMountStats{MountPoint: "/", FSType: "apfs", Source: "/dev/disk3s1", AvailBytes: 100 << 30}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("InspectCheckpoint failed: %v", err)
	}

	if info.Format != FormatSafetensors {
		t.Errorf("format = %q, want safetensors", info.Format)
	}
	if info.ModelType != "qwen2" || info.DType != "bfloat16" {
		t.Errorf("unexpected model_type=%q dtype=%q", info.ModelType, info.DType)
	}
	if !info.HasConfig || !info.HasTokenizer || !info.HasChatTemplate {
		t.Errorf("expected config/tokenizer/chat_template all true: %+v", info)
	}
	if info.License != "apache-2.0" || info.PipelineTag != "text-generation" {
		t.Errorf("unexpected model card metadata: license=%q pipeline=%q", info.License, info.PipelineTag)
	}
	if info.Memory.EstimatedVRAMBytes <= info.WeightBytes || info.Memory.Formula == "" {
		t.Errorf("expected valid memory estimate and formula: %+v", info.Memory)
	}
	if info.Mount != nil && info.Mount.IsNetworkMount {
		t.Errorf("expected local APFS mount not to be flagged as network mount")
	}
	if len(info.Runtimes) == 0 || info.Runtimes[0].Name != "mlx_lm.server" || !info.Runtimes[0].Installed || !info.Runtimes[0].Recommended {
		t.Errorf("expected mlx_lm.server to be installed & recommended on darwin/arm64, got %+v", info.Runtimes)
	}
}

func TestInspectCheckpoint_LocalGGUF(t *testing.T) {
	dir := t.TempDir()
	ggufPath := filepath.Join(dir, "Qwen2.5-Coder-7B-Instruct-Q4_K_M.gguf")
	data := append([]byte("GGUF"), make([]byte, 4096)...)
	if err := fileutil.WriteFile(ggufPath, data, paths.FilePerm600); err != nil {
		t.Fatalf("write gguf: %v", err)
	}

	info, err := InspectCheckpoint(context.Background(), ggufPath, InspectOptions{
		GOOS:   "linux",
		GOARCH: "amd64",
		LookPathFn: func(name string) (string, error) {
			return "", errors.New("not installed")
		},
		MountOptions: MountOptions{
			StatMountFn: func(string) (RawMountStats, error) {
				return RawMountStats{MountPoint: "/", FSType: "ext4"}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("InspectCheckpoint GGUF failed: %v", err)
	}
	if info.Format != FormatGGUF {
		t.Errorf("format = %q, want gguf", info.Format)
	}
	if info.Quantization != "Q4_K_M" {
		t.Errorf("quantization = %q, want Q4_K_M", info.Quantization)
	}
	if len(info.Runtimes) < 2 || info.Runtimes[0].Name != "llama-server" || info.Runtimes[0].Installed {
		t.Errorf("expected llama-server missing with install hint, got %+v", info.Runtimes)
	}
	if info.Runtimes[0].InstallHint == "" {
		t.Errorf("expected non-empty install hint for llama-server")
	}
}

func TestInspectCheckpoint_HubRepoID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/api/models/Qwen/Qwen2.5-Coder-7B-Instruct") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":           "Qwen/Qwen2.5-Coder-7B-Instruct",
			"pipeline_tag": "text-generation",
			"library_name": "transformers",
			"config": map[string]any{
				"model_type":    "qwen2",
				"architectures": []string{"Qwen2ForCausalLM"},
			},
			"safetensors": map[string]any{
				"total":      7615616512,
				"parameters": map[string]int64{"BF16": 7615616512},
			},
			"siblings": []map[string]any{
				{"rfilename": "config.json", "size": 663},
				{"rfilename": "tokenizer_config.json", "size": 7300},
				{"rfilename": "model-00001-of-00004.safetensors", "size": 4880000000},
				{"rfilename": "model-00002-of-00004.safetensors", "size": 4930000000},
			},
		})
	}))
	defer srv.Close()

	info, err := InspectCheckpoint(context.Background(), "Qwen/Qwen2.5-Coder-7B-Instruct", InspectOptions{
		HubAPIBaseURL: srv.URL,
		LookPathFn:    func(string) (string, error) { return "", errors.New("missing") },
	})
	if err != nil {
		t.Fatalf("InspectCheckpoint hub repo failed: %v", err)
	}
	if info.Source != "hub" || info.Format != FormatSafetensors || info.RepoID != "Qwen/Qwen2.5-Coder-7B-Instruct" {
		t.Fatalf("unexpected hub checkpoint info: %+v", info)
	}
	if info.WeightBytes != 9810000000 {
		t.Errorf("weight_bytes = %d, want 9810000000", info.WeightBytes)
	}
}

func TestDetectMount_NetworkMountCacheWarning(t *testing.T) {
	const modelSize = 14 * 1024 * 1024 * 1024 // 14 GiB
	const smallCache = 4 * 1024 * 1024 * 1024 // 4 GiB

	info := DetectMount("/mnt/hf-bucket/model", modelSize, MountOptions{
		CacheSizeBytesOverride: smallCache,
		StatMountFn: func(string) (RawMountStats, error) {
			return RawMountStats{
				MountPoint: "/mnt/hf-bucket",
				FSType:     "fuse.xet",
				Source:     "hf://org/model",
				AvailBytes: 100 << 30,
			}, nil
		},
	})
	if !info.IsNetworkMount {
		t.Fatalf("expected fuse.xet to be detected as network/FUSE mount")
	}
	if !info.CacheSmallerThanModel {
		t.Fatalf("expected CacheSmallerThanModel=true when cache (4 GiB) < model (14 GiB)")
	}
	if len(info.Warnings) == 0 || !strings.Contains(info.Warnings[0], "network I/O rather than local disk") {
		t.Fatalf("expected clear network I/O cache warning, got %v", info.Warnings)
	}
}

func TestLocalServerAdapter_StartAndRegister(t *testing.T) {
	dir := t.TempDir()
	projectRoot := t.TempDir()
	ggufPath := filepath.Join(dir, "tiny-Q4_K_M.gguf")
	if err := fileutil.WriteFile(ggufPath, append([]byte("GGUF"), make([]byte, 512)...), paths.FilePerm600); err != nil {
		t.Fatalf("write gguf: %v", err)
	}

	// Spin up a mock OpenAI-compatible server to simulate readiness.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "tiny-Q4_K_M.gguf"}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	// Parse port from mock server.
	parts := strings.Split(strings.TrimPrefix(srv.URL, "http://"), ":")
	host := parts[0]
	var port int
	_, _ = json.Marshal(parts)
	for _, ch := range parts[1] {
		port = port*10 + int(ch-'0')
	}

	reg := llm.NewEngineRegistry()
	res, err := (LocalServerAdapter{}).PrepareOrServe(context.Background(), ggufPath, LocalServeOptions{
		Host:            host,
		Port:            port,
		Start:           true,
		Register:        true,
		ProjectRoot:     projectRoot,
		Registry:        reg,
		ColdLoadTimeout: 5 * time.Second,
		InspectOptions: InspectOptions{
			LookPathFn: func(name string) (string, error) {
				if name == "llama-server" {
					return "/usr/local/bin/llama-server", nil
				}
				return "", errors.New("not found")
			},
		},
	})
	if err != nil {
		t.Fatalf("PrepareOrServe failed: %v", err)
	}
	if !res.AlreadyRunning || !res.Registered {
		t.Fatalf("expected AlreadyRunning=true and Registered=true, got %+v", res)
	}
	prof, ok := reg.Get(llm.EngineHuggingFaceLocal)
	if !ok || prof.BaseURL != res.BaseURL {
		t.Fatalf("expected EngineHuggingFaceLocal registered in registry, got ok=%v prof=%+v", ok, prof)
	}
	rawCfg, err := fileutil.ReadFile(filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName))
	if err != nil {
		t.Fatalf("read written zqk.yaml: %v", err)
	}
	if !strings.Contains(string(rawCfg), "provider: huggingface-local") {
		t.Errorf("expected huggingface-local in config/zqk.yaml:\n%s", string(rawCfg))
	}
}

func TestProbeEndpointStatus_ReadyAndNotListening(t *testing.T) {
	llm.ResetCircuitBreakers()
	t.Cleanup(llm.ResetCircuitBreakers)

	// 1. Live server returning /models and /chat/completions with usage.completion_tokens.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "Qwen/Qwen2.5-Coder-7B-Instruct"}},
			})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"finish_reason": "stop", "message": map[string]any{"content": "1 2 3 4 5 6 7 8 9 10"}},
				},
				"usage": map[string]any{"completion_tokens": 20},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := &llm.Config{
		Provider: LocalProviderID,
		BaseURL:  srv.URL + "/v1",
		Timeout:  5 * time.Second,
	}
	st := ProbeEndpointStatus(context.Background(), cfg, StatusProbeOptions{})
	if !st.Listening || !st.Ready {
		t.Fatalf("expected listening & ready status, got %+v", st)
	}
	if st.ActiveModel != "Qwen/Qwen2.5-Coder-7B-Instruct" {
		t.Errorf("active_model = %q, want Qwen/Qwen2.5-Coder-7B-Instruct", st.ActiveModel)
	}
	if st.CompletionTokens != 20 || st.TokensPerSec <= 0 {
		t.Errorf("expected completion_tokens=20 and tokens_per_sec>0, got %+v", st)
	}

	// 2. Dead server -> exact clear message "no model server is listening at <address>".
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL + "/v1"
	dead.Close()

	deadSt := ProbeEndpointStatus(context.Background(), &llm.Config{
		Provider: LocalProviderID,
		BaseURL:  deadURL,
		Timeout:  2 * time.Second,
	}, StatusProbeOptions{})
	if deadSt.Listening || deadSt.Ready {
		t.Fatalf("expected not listening, got %+v", deadSt)
	}
	wantMsg := "no model server is listening at " + deadURL
	if deadSt.Message != wantMsg {
		t.Errorf("message = %q, want %q", deadSt.Message, wantMsg)
	}
}
