package huggingface

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingReadCloser struct {
	err error
}

func (f failingReadCloser) Read([]byte) (int, error) {
	return 0, f.err
}

func (f failingReadCloser) Close() error {
	return nil
}

func TestInspectCheckpoint_EmptyGGUFAndIndexOnlyDirectories(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	emptyDir := t.TempDir()
	emptyInfo, err := InspectCheckpoint(ctx, emptyDir, InspectOptions{})
	if err != nil {
		t.Fatalf("InspectCheckpoint empty dir: %v", err)
	}
	if emptyInfo.Format != FormatUnknown || len(emptyInfo.Warnings) == 0 {
		t.Fatalf("expected unknown format with warning for empty dir, got %+v", emptyInfo)
	}

	ggufDir := t.TempDir()
	ggufFile := filepath.Join(ggufDir, "coder-Q6_K.gguf")
	if err := fileutil.WriteFile(ggufFile, append([]byte("GGUF"), make([]byte, 32)...), paths.FilePerm600); err != nil {
		t.Fatalf("write gguf in dir: %v", err)
	}
	ggufInfo, err := InspectCheckpoint(ctx, ggufDir, InspectOptions{})
	if err != nil {
		t.Fatalf("InspectCheckpoint gguf dir: %v", err)
	}
	if ggufInfo.Format != FormatGGUF || ggufInfo.Quantization != "Q6_K" {
		t.Fatalf("expected GGUF dir with Q6_K quant, got %+v", ggufInfo)
	}

	idxDir := t.TempDir()
	idxContent := `{"metadata":{"total_size":8192}}`
	if err := fileutil.WriteFile(filepath.Join(idxDir, "model.safetensors.index.json"), []byte(idxContent), paths.FilePerm600); err != nil {
		t.Fatalf("write safetensors index: %v", err)
	}
	cfgContent := `{"model_type":"llama","quantization_config":{"quant_method":"gptq","bits":4}}`
	if err := fileutil.WriteFile(filepath.Join(idxDir, "config.json"), []byte(cfgContent), paths.FilePerm600); err != nil {
		t.Fatalf("write config.json: %v", err)
	}
	tokContent := `{"chat_template":[{"name":"default","template":"{{content}}"}],"model_max_length":4096}`
	if err := fileutil.WriteFile(filepath.Join(idxDir, "tokenizer_config.json"), []byte(tokContent), paths.FilePerm600); err != nil {
		t.Fatalf("write tokenizer_config.json: %v", err)
	}
	idxInfo, err := InspectCheckpoint(ctx, idxDir, InspectOptions{})
	if err != nil {
		t.Fatalf("InspectCheckpoint index-only dir: %v", err)
	}
	if idxInfo.Format != FormatSafetensors || idxInfo.WeightBytes != 8192 || idxInfo.Quantization != "gptq-4bit" || idxInfo.ContextLength != 4096 || !idxInfo.HasChatTemplate {
		t.Fatalf("unexpected index-only checkpoint metadata: %+v", idxInfo)
	}
}

func TestCheckpointParsers_MalformedMetadataAndEstimateMemory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	badJSON := filepath.Join(dir, "bad.json")
	if err := fileutil.WriteFile(badJSON, []byte("{malformed"), paths.FilePerm600); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if _, ok := parseModelConfigJSON(badJSON); ok {
		t.Fatal("expected parseModelConfigJSON to reject malformed JSON")
	}
	if _, ok := parseTokenizerConfigJSON(badJSON); ok {
		t.Fatal("expected parseTokenizerConfigJSON to reject malformed JSON")
	}

	unclosedCard := filepath.Join(dir, "unclosed.md")
	if err := fileutil.WriteFile(unclosedCard, []byte("---\nlicense: mit\nno closing delimiter"), paths.FilePerm600); err != nil {
		t.Fatalf("write unclosed card: %v", err)
	}
	if _, ok := parseModelCardFrontmatter(unclosedCard); ok {
		t.Fatal("expected parseModelCardFrontmatter to reject unclosed frontmatter")
	}

	badYAMLCard := filepath.Join(dir, "badyaml.md")
	if err := fileutil.WriteFile(badYAMLCard, []byte("---\n:\t[\n---\nbody\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write bad yaml card: %v", err)
	}
	if _, ok := parseModelCardFrontmatter(badYAMLCard); ok {
		t.Fatal("expected parseModelCardFrontmatter to reject invalid YAML")
	}

	emptyQuantCfg := hfModelConfig{
		QuantizationConfig: &struct {
			QuantMethod string `json:"quant_method"`
			Bits        int    `json:"bits"`
		}{},
	}
	if got := emptyQuantCfg.effectiveQuantization(); got != "" {
		t.Fatalf("effectiveQuantization() = %q, want empty", got)
	}
	if _, ok := normalizeHubRepoID("https://huggingface.co/%zz/bad"); ok {
		t.Fatal("expected normalizeHubRepoID to reject malformed URL escape")
	}

	est := estimateMemory(
		&CheckpointInfo{ParameterCount: 1_000_000, ContextLength: 2048},
		hfModelConfig{NumHiddenLayers: 4, HiddenSize: 1024},
	)
	if est.WeightBytes <= 0 || !strings.Contains(est.Formula, "bf16/fp16") {
		t.Fatalf("unexpected memory estimate: %+v", est)
	}
}

func TestParseSafetensorsHeader_CorruptAndEdgeHeaders(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	zeroLen := filepath.Join(dir, "zero.safetensors")
	if err := fileutil.WriteFile(zeroLen, make([]byte, 8), paths.FilePerm600); err != nil {
		t.Fatalf("write zero header len: %v", err)
	}
	if _, _, ok := parseSafetensorsHeader(zeroLen); ok {
		t.Fatal("expected false for zero header length")
	}

	truncBuf := make([]byte, 12)
	binary.LittleEndian.PutUint64(truncBuf[:8], 200)
	truncPath := filepath.Join(dir, "trunc.safetensors")
	if err := fileutil.WriteFile(truncPath, truncBuf, paths.FilePerm600); err != nil {
		t.Fatalf("write truncated safetensors: %v", err)
	}
	if _, _, ok := parseSafetensorsHeader(truncPath); ok {
		t.Fatal("expected false for truncated header bytes")
	}

	badHeaderPath := filepath.Join(dir, "badjson.safetensors")
	writeTestSafetensors(t, badHeaderPath, "{invalid")
	if _, _, ok := parseSafetensorsHeader(badHeaderPath); ok {
		t.Fatal("expected false for invalid header JSON")
	}

	mixedHeaderPath := filepath.Join(dir, "mixed.safetensors")
	writeTestSafetensors(t, mixedHeaderPath, `{"not_tensor":"skip","scalar":{"dtype":"F16","shape":[]},"weight":{"dtype":"BF16","shape":[4,4]}}`)
	dtype, params, ok := parseSafetensorsHeader(mixedHeaderPath)
	if !ok || dtype != "bf16" || params != 16 {
		t.Fatalf("parseSafetensorsHeader mixed = (%q, %d, %v), want (bf16, 16, true)", dtype, params, ok)
	}
}

func TestFetchHubModelResponse_DefaultBaseAndErrorBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	defaultBaseClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if !strings.HasPrefix(req.URL.String(), defaultHubAPIBaseURL+"/api/models/org/demo") {
				return nil, errors.New("unexpected URL: " + req.URL.String())
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"org/demo","safetensors":{"total":100}}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	resp, err := fetchHubModelResponse(ctx, "org/demo", InspectOptions{HTTPClient: defaultBaseClient})
	if err != nil || resp.ID != "org/demo" {
		t.Fatalf("default base URL fetch failed: resp=%+v err=%v", resp, err)
	}

	if _, err := fetchHubModelResponse(ctx, "org/demo", InspectOptions{HubAPIBaseURL: "http://\x7fbad"}); err == nil {
		t.Fatal("expected request build error for control char URL")
	}

	errClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("network unreachable")
		}),
	}
	if _, err := fetchHubModelResponse(ctx, "org/demo", InspectOptions{HubAPIBaseURL: "https://example.invalid", HTTPClient: errClient}); err == nil {
		t.Fatal("expected transport error from Hub API")
	}

	badBodyClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       failingReadCloser{err: errors.New("stream truncated")},
				Header:     make(http.Header),
			}, nil
		}),
	}
	if _, err := fetchHubModelResponse(ctx, "org/demo", InspectOptions{HubAPIBaseURL: "https://example.invalid", HTTPClient: badBodyClient}); err == nil {
		t.Fatal("expected body read error from Hub API")
	}
}

func TestFindLocalHFCacheSnapshot_UnsetHomeAndNonDirSnapshot(t *testing.T) {
	t.Setenv("HF_XET_CACHE", "")
	t.Setenv("HF_HUB_CACHE", "")
	t.Setenv("HF_HOME", "")
	t.Setenv("HOME", "")

	if got := findLocalHFCacheSnapshot("org/model"); got != "" {
		t.Fatalf("expected empty snapshot with unset cache/home env, got %q", got)
	}

	cacheRoot := t.TempDir()
	t.Setenv("HF_HUB_CACHE", cacheRoot)
	snapParent := filepath.Join(cacheRoot, "hub", "models--org--fileonly", "snapshots")
	if err := fileutil.MkdirAll(snapParent, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll snapshots: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(snapParent, "not-a-dir.txt"), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write non-dir entry: %v", err)
	}
	if got := findLocalHFCacheSnapshot("org/fileonly"); got != "" {
		t.Fatalf("expected empty snapshot when snapshots dir has only files, got %q", got)
	}
}

func newVLLMTestFixtures(t *testing.T) (string, func(string) (string, error), *http.Client) {
	t.Helper()
	dir := t.TempDir()
	writeTestSafetensors(t, filepath.Join(dir, "model.safetensors"), `{"w":{"dtype":"F16","shape":[2,2]}}`)
	lookPath := func(bin string) (string, error) {
		if bin == "vllm" {
			return "/usr/bin/vllm", nil
		}
		return "", errors.New("missing")
	}
	downClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("down")
		}),
	}
	return dir, lookPath, downClient
}

func TestLocalServerAdapter_ErrorAndDefaultBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var adapter LocalServerAdapter

	if _, err := adapter.PrepareOrServe(ctx, "   ", LocalServeOptions{}); err == nil {
		t.Fatal("expected inspect error for blank target")
	}

	dir, vllmLookPath, downClient := newVLLMTestFixtures(t)
	if _, err := adapter.PrepareOrServe(ctx, dir, LocalServeOptions{Runtime: "unknown-runtime"}); err == nil {
		t.Fatal("expected error for unknown requested runtime")
	}

	host, port, bin, args := resolveLocalServeCommand(RuntimeCandidate{Name: "vllm", DefaultPort: 8000}, LocalServeOptions{})
	if host != "127.0.0.1" || port != 8000 || bin != "vllm" || len(args) != 0 {
		t.Fatalf("default resolve = (%q, %d, %q, %v), want (127.0.0.1, 8000, vllm, [])", host, port, bin, args)
	}

	missLookPath := func(string) (string, error) { return "", errors.New("missing") }
	if _, err := adapter.PrepareOrServe(ctx, dir, LocalServeOptions{
		Start:           true,
		ReadinessClient: downClient,
		InspectOptions:  InspectOptions{GOOS: "linux", GOARCH: "amd64", LookPathFn: missLookPath},
	}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("expected not installed error, got %v", err)
	}

	if _, err := adapter.PrepareOrServe(ctx, dir, LocalServeOptions{
		Runtime:         "vllm",
		Start:           true,
		ReadinessClient: downClient,
		StartProcessFn:  func(string, []string) (int, error) { return 0, errors.New("spawn failed") },
		InspectOptions:  InspectOptions{GOOS: "linux", GOARCH: "amd64", LookPathFn: vllmLookPath},
	}); err == nil || !strings.Contains(err.Error(), "spawn failed") {
		t.Fatalf("expected spawn error, got %v", err)
	}
}

func TestLocalServerAdapter_RegisterAndDefaultTimeoutBoundaries(t *testing.T) {
	t.Parallel()
	dir, vllmLookPath, downClient := newVLLMTestFixtures(t)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var adapter LocalServerAdapter
	if _, err := adapter.PrepareOrServe(canceledCtx, dir, LocalServeOptions{
		Runtime:         "vllm",
		Start:           true,
		ColdLoadTimeout: 0,
		ReadinessClient: downClient,
		StartProcessFn:  func(string, []string) (int, error) { return 999, nil },
		InspectOptions:  InspectOptions{GOOS: "linux", GOARCH: "amd64", LookPathFn: vllmLookPath},
	}); err == nil || !strings.Contains(err.Error(), "did not become ready") {
		t.Fatalf("expected readiness cancel error with default timeout, got %v", err)
	}

	res, err := adapter.PrepareOrServe(context.Background(), dir, LocalServeOptions{
		Runtime:         "vllm",
		Start:           false,
		Register:        false,
		ReadinessClient: downClient,
		InspectOptions:  InspectOptions{GOOS: "linux", GOARCH: "amd64", LookPathFn: vllmLookPath},
	})
	if err != nil || res.Registered {
		t.Fatalf("expected clean dry-run PrepareOrServe without registration: res=%+v err=%v", res, err)
	}

	fileAsRoot := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(fileAsRoot, []byte("file"), paths.FilePerm600); err != nil {
		t.Fatalf("write fileAsRoot: %v", err)
	}
	if _, err := adapter.PrepareOrServe(context.Background(), dir, LocalServeOptions{
		Runtime:         "vllm",
		Start:           false,
		Register:        true,
		ProjectRoot:     fileAsRoot,
		ReadinessClient: downClient,
		InspectOptions:  InspectOptions{GOOS: "linux", GOARCH: "amd64", LookPathFn: vllmLookPath},
	}); err == nil {
		t.Fatal("expected config registration error when ProjectRoot is a regular file")
	}

	cfgDirAsFileRoot := t.TempDir()
	cfgPathAsDir := filepath.Join(cfgDirAsFileRoot, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.MkdirAll(cfgPathAsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cfgPathAsDir: %v", err)
	}
	if _, err := registerLocalProviderInConfig(cfgDirAsFileRoot, "http://127.0.0.1:8000/v1", "m"); err == nil {
		t.Fatal("expected write error when config file path is a directory")
	}
}

func TestDetectMount_SourceHintWarmCacheAndStatFailure(t *testing.T) {
	t.Parallel()

	info := DetectMount("/mnt/bucket/model", 1024, MountOptions{
		CacheSizeBytesOverride: 4096,
		StatMountFn: func(string) (RawMountStats, error) {
			return RawMountStats{
				MountPoint: "/mnt/bucket",
				FSType:     "",
				Source:     "hf://org/repo",
				AvailBytes: 4096,
			}, nil
		},
	})
	if !info.IsNetworkMount || info.CacheSmallerThanModel || len(info.Warnings) == 0 {
		t.Fatalf("expected network mount via source hint with warm-cache warning, got %+v", info)
	}
	if !strings.Contains(info.Warnings[0], "network/fuse at /mnt/bucket") {
		t.Fatalf("expected fallback network/fuse mount label, got %q", info.Warnings[0])
	}

	existingDir := t.TempDir()
	if got := resolveLocalCacheBytes(0, existingDir, func(string) (RawMountStats, error) {
		return RawMountStats{}, errors.New("statfs failed")
	}); got != 0 {
		t.Fatalf("resolveLocalCacheBytes on stat error = %d, want 0", got)
	}

	missingPath := filepath.Join(t.TempDir(), "definitely-missing-mount-target")
	if _, err := statPathMount(missingPath); err == nil {
		t.Fatal("expected statPathMount error for nonexistent path")
	}
}

func TestProbeEndpointStatus_BreakerOpenAndHTTPBoundaries(t *testing.T) {
	llm.ResetCircuitBreakers()
	t.Cleanup(llm.ResetCircuitBreakers)

	endpoint := "http://127.0.0.1:59999/v1"
	cb := llm.GetCircuitBreaker(endpoint)
	for i := 0; i < 10 && cb.Allow() == nil; i++ {
		cb.RecordFailure()
	}
	if cb.Allow() == nil {
		t.Fatal("expected circuit breaker to open after consecutive failures")
	}

	okModelsClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{not-json-models`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	stOpen := ProbeEndpointStatus(context.Background(), &llm.Config{
		Provider: LocalProviderID,
		BaseURL:  endpoint,
	}, StatusProbeOptions{HTTPClient: okModelsClient})
	if !stOpen.Listening || stOpen.Ready || stOpen.Error == "" {
		t.Fatalf("expected listening=true ready=false with open breaker error, got %+v", stOpen)
	}

	if _, _, err := probeModelsDetailed(context.Background(), okModelsClient, "http://\x7fbad", ""); err == nil {
		t.Fatal("expected request error for invalid models URL")
	}
	if _, err := probeOpenAIChatUsage(context.Background(), okModelsClient, &llm.Config{BaseURL: "http://\x7fbad"}); err == nil {
		t.Fatal("expected request error for invalid chat URL")
	}

	readErrClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       failingReadCloser{err: errors.New("read failed")},
				Header:     make(http.Header),
			}, nil
		}),
	}
	if _, _, err := probeModelsDetailed(context.Background(), readErrClient, "http://127.0.0.1:1/v1", ""); err == nil {
		t.Fatal("expected body read error from probeModelsDetailed")
	}
	if _, err := probeOpenAIChatUsage(context.Background(), readErrClient, &llm.Config{BaseURL: "http://127.0.0.1:1/v1"}); err == nil {
		t.Fatal("expected body read error from probeOpenAIChatUsage")
	}
}
