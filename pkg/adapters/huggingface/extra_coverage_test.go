// BLI-1797207355113662000-79a83850 coverage elevation past 90%.
package huggingface

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEnsureV1PathAndCloudURLHelpers(t *testing.T) {
	t.Parallel()
	if got := ensureV1Path(""); got != "" {
		t.Fatalf("empty: %q", got)
	}
	if got := ensureV1Path(" http://127.0.0.1:8000 "); got != "http://127.0.0.1:8000/v1" {
		t.Fatalf("append v1: %q", got)
	}
	if got := ensureV1Path("http://127.0.0.1:8000/v1"); got != "http://127.0.0.1:8000/v1" {
		t.Fatalf("already v1: %q", got)
	}
	if got := ensureV1Path("http://127.0.0.1:8000/v1/chat"); got != "http://127.0.0.1:8000/v1/chat" {
		t.Fatalf("contains v1: %q", got)
	}

	if isHuggingFaceCloudURL("") || isHuggingFaceCloudURL("://bad") || isHuggingFaceCloudURL("http://router.huggingface.co") {
		t.Fatal("expected non-https / empty / invalid to be false")
	}
	if !isHuggingFaceCloudURL("https://api-inference.huggingface.co/models/x") {
		t.Fatal("expected inference host")
	}
}

func TestParseByteSizeAndCacheBytes(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"", 0, false},
		{"1073741824", 1073741824, true},
		{"10G", 10 * 1024 * 1024 * 1024, true},
		{"10GiB", 10 * 1024 * 1024 * 1024, true},
		{"512M", 512 * 1024 * 1024, true},
		{"512MiB", 512 * 1024 * 1024, true},
		{"2TB", 2 * 1000 * 1000 * 1000 * 1000, true},
		{"1TIB", 1024 * 1024 * 1024 * 1024, true},
		{"100KB", 100 * 1000, true},
		{"8KIB", 8 * 1024, true},
		{"12B", 12, true},
		{"nope", 0, false},
		{"-5", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseByteSize(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("parseByteSize(%q)=(%d,%v) want (%d,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}

	if got := resolveLocalCacheBytes(42, "", nil); got != 42 {
		t.Fatalf("override: %d", got)
	}
	t.Setenv("HF_XET_CACHE_SIZE", "")
	t.Setenv("ZQK_HF_CACHE_MAX_BYTES", "")
	t.Setenv("HF_CACHE_SIZE_BYTES", "2G")
	if got := resolveLocalCacheBytes(0, "", nil); got != 2*1024*1024*1024 {
		t.Fatalf("env bytes: %d", got)
	}
	t.Setenv("HF_CACHE_SIZE_BYTES", "")
	if got := resolveLocalCacheBytes(0, "", nil); got != 0 {
		t.Fatalf("empty path: %d", got)
	}
	dir := t.TempDir()
	got := resolveLocalCacheBytes(0, filepath.Join(dir, "missing", "nested"), func(string) (RawMountStats, error) {
		return RawMountStats{AvailBytes: 99}, nil
	})
	if got != 99 {
		t.Fatalf("statFn avail: %d", got)
	}
}

func TestAdapterMatchFillDefaultsEnvBranches(t *testing.T) {
	var a Adapter
	if a.ID() != ProviderID {
		t.Fatalf("id %q", a.ID())
	}
	if !a.Match("", "https://router.huggingface.co/v1") {
		t.Fatal("match cloud url")
	}
	if a.Match("other", "http://localhost") {
		t.Fatal("should not match")
	}

	t.Setenv("HF_TOKEN", "hf_from_token")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "")
	if ResolveHFToken() != "hf_from_token" {
		t.Fatal("HF_TOKEN")
	}
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HUGGING_FACE_HUB_TOKEN", "")
	if ResolveHFToken() != "" {
		t.Fatal("empty token")
	}

	t.Setenv("HF_LOCAL_BASE_URL", "http://127.0.0.1:9000")
	t.Setenv("HF_LOCAL_MODEL", "env-local-model")
	local := &llm.Config{Provider: "hf-local"}
	a.FillDefaults(local)
	if local.BaseURL != "http://127.0.0.1:9000/v1" || local.ChatModel != "env-local-model" {
		t.Fatalf("local env defaults: %+v", local)
	}
	local2 := &llm.Config{Provider: LocalProviderID, BaseURL: "http://127.0.0.1:9001/", ChatModel: "x", APIKey: "k"}
	a.FillDefaults(local2)
	if local2.BaseURL != "http://127.0.0.1:9001/v1" {
		t.Fatalf("ensure v1 on provided base: %q", local2.BaseURL)
	}

	t.Setenv("HF_INFERENCE_BASE_URL", "https://router.huggingface.co/custom")
	t.Setenv("HF_MODEL", "env-hosted-model")
	t.Setenv("HF_TOKEN", "tok")
	hosted := &llm.Config{Provider: "huggingface"}
	a.FillDefaults(hosted)
	if hosted.BaseURL != "https://router.huggingface.co/custom" || hosted.ChatModel != "env-hosted-model" || hosted.APIKey != "tok" {
		t.Fatalf("hosted env: %+v", hosted)
	}
	a.FillDefaults(nil) // nil guard
}

func TestCheckpointHelperBranches(t *testing.T) {
	t.Parallel()
	for _, q := range []string{"q2", "q3", "q4", "int4", "awq", "q5", "q6", "q8", "fp8"} {
		if bytesPerParamForDType("", q) <= 0 {
			t.Fatalf("quant %q", q)
		}
	}
	for _, dt := range []string{"f32", "f16", "bf16", "fp8", "i4", "mystery"} {
		if bytesPerParamForDType(dt, "") <= 0 {
			t.Fatalf("dtype %q", dt)
		}
	}

	cfg := hfModelConfig{TorchDType: "bfloat16", DType: "float32", MaxPositionEmbeddings: 0, MaxSequenceLength: 2048}
	if cfg.effectiveDType() != "bfloat16" {
		t.Fatal("torch dtype")
	}
	cfg.TorchDType = ""
	if cfg.effectiveDType() != "float32" {
		t.Fatal("fallback dtype")
	}
	if cfg.effectiveContextLength() != 2048 {
		t.Fatal("seq len")
	}
	cfg.MaxPositionEmbeddings = 4096
	if cfg.effectiveContextLength() != 4096 {
		t.Fatal("max pos")
	}

	if cfg.effectiveQuantization() != "" {
		t.Fatal("nil quant")
	}
	cfg.QuantizationConfig = &struct {
		QuantMethod string `json:"quant_method"`
		Bits        int    `json:"bits"`
	}{QuantMethod: "awq", Bits: 4}
	if cfg.effectiveQuantization() != "awq-4bit" {
		t.Fatalf("method+bits: %q", cfg.effectiveQuantization())
	}
	cfg.QuantizationConfig.Bits = 0
	if cfg.effectiveQuantization() != "awq" {
		t.Fatalf("method only: %q", cfg.effectiveQuantization())
	}
	cfg.QuantizationConfig.QuantMethod = ""
	cfg.QuantizationConfig.Bits = 8
	if cfg.effectiveQuantization() != "int8" {
		t.Fatalf("bits only: %q", cfg.effectiveQuantization())
	}

	id, ok := normalizeHubRepoID("")
	if ok || id != "" {
		t.Fatal("empty repo")
	}
	if _, ok := normalizeHubRepoID("/abs"); ok {
		t.Fatal("abs")
	}
	if _, ok := normalizeHubRepoID("org/model"); !ok {
		t.Fatal("plain repo")
	}
	if got, ok := normalizeHubRepoID("https://huggingface.co/org/model/tree/main"); !ok || got != "org/model" {
		t.Fatalf("url repo: %q %v", got, ok)
	}
	if _, ok := normalizeHubRepoID("http://huggingface.co/onlyone"); ok {
		t.Fatal("short url")
	}

	if strutil.FormatBytesIEC(-1) != "0 B" {
		t.Fatal("neg bytes")
	}
	if strutil.FormatBytesIEC(512) != "512 B" {
		t.Fatal("B")
	}
	if strutil.FormatBytesIEC(2048) == "" || strutil.FormatBytesIEC(3*1024*1024) == "" || strutil.FormatBytesIEC(2*1024*1024*1024) == "" || strutil.FormatBytesIEC(2*1024*1024*1024*1024) == "" {
		t.Fatal("format ladder")
	}
	if formatCommandLine([]string{"bin", "arg with space", "plain"}) == "" {
		t.Fatal("cmdline")
	}

	if deriveLocalModelID(nil) != defaultLocalModel {
		t.Fatal("nil info")
	}
	if deriveLocalModelID(&CheckpointInfo{RepoID: "a/b"}) != "a/b" {
		t.Fatal("repo id")
	}
	if deriveLocalModelID(&CheckpointInfo{LocalPath: "/tmp/foo"}) != "foo" {
		t.Fatal("local base")
	}
	if maxContextOrDefault(0) != 32768 || maxContextOrDefault(10) != 10 {
		t.Fatal("max context")
	}
	if estimateTokensFromText("") != 1 || estimateTokensFromText("one two three") < 3 {
		t.Fatal("tokens")
	}
	if displayAddress("", "") != "configured endpoint" {
		t.Fatal("display empty")
	}
	if displayAddress("", "hf") != "hf" {
		t.Fatal("display provider")
	}
	if displayAddress("http://x", "hf") != "http://x" {
		t.Fatal("display url")
	}
}

func TestResolveDefaultHFCacheAndLocalSnapshot(t *testing.T) {
	t.Setenv("HF_XET_CACHE", "")
	t.Setenv("HF_HUB_CACHE", "")
	t.Setenv("HF_HOME", t.TempDir())
	cache := resolveDefaultHFCacheDir()
	if cache == "" {
		t.Fatal("expected HF_HOME cache")
	}
	repo := "org/model"
	snapRoot := filepath.Join(cache, "hub", "models--org--model", "snapshots", "abcd")
	if err := fileutil.MkdirAll(snapRoot, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if got := findLocalHFCacheSnapshot(repo); got != snapRoot {
		t.Fatalf("snapshot=%q want %q", got, snapRoot)
	}
	if got := findLocalHFCacheSnapshot("missing/repo"); got != "" {
		t.Fatalf("missing: %q", got)
	}
}

func TestOverrideHostPortArgsAndWaitReady(t *testing.T) {
	t.Parallel()
	args := overrideHostPortArgs("vllm", []string{"serve", "--host", "0.0.0.0", "--port", "8000"}, "127.0.0.1", 9001)
	foundHost, foundPort := false, false
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--host" && args[i+1] == "127.0.0.1" {
			foundHost = true
		}
		if args[i] == "--port" && args[i+1] == "9001" {
			foundPort = true
		}
	}
	if !foundHost || !foundPort {
		t.Fatalf("override args: %#v", args)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	models, err := waitForServerReady(ctx, srv.Client(), srv.URL, time.Second)
	if err != nil || len(models) == 0 {
		t.Fatalf("ready: %v %v", models, err)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel2()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(bad.Close)
	if _, err := waitForServerReady(ctx2, bad.Client(), bad.URL, 150*time.Millisecond); err == nil {
		t.Fatal("expected timeout")
	}
}

func TestStartDetachedServerProcessMissingBinary(t *testing.T) {
	t.Parallel()
	if _, err := startDetachedServerProcess(filepath.Join(t.TempDir(), "no-such-bin"), []string{"--help"}); err == nil {
		t.Fatal("expected missing binary error")
	}
}

func TestSafetensorsIndexGGUFAndFrontmatterHelpers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	idxPath := filepath.Join(dir, "model.safetensors.index.json")
	if err := fileutil.WriteFile(idxPath, []byte(`{"metadata":{"total_size":12345}}`), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if size, ok := parseSafetensorsIndex(idxPath); !ok || size != 12345 {
		t.Fatalf("index size=%d ok=%v", size, ok)
	}
	if _, ok := parseSafetensorsIndex(filepath.Join(dir, "missing.json")); ok {
		t.Fatal("missing index")
	}
	badIdx := filepath.Join(dir, "bad.index.json")
	if err := fileutil.WriteFile(badIdx, []byte(`{`), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseSafetensorsIndex(badIdx); ok {
		t.Fatal("bad json")
	}

	ggufPath := filepath.Join(dir, "model.gguf")
	if err := fileutil.WriteFile(ggufPath, []byte("GGUF\x00\x00"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if !hasGGUFMagic(ggufPath) {
		t.Fatal("gguf magic")
	}
	if hasGGUFMagic(filepath.Join(dir, "nope.gguf")) {
		t.Fatal("missing gguf")
	}
	short := filepath.Join(dir, "short.gguf")
	if err := fileutil.WriteFile(short, []byte("GG"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if hasGGUFMagic(short) {
		t.Fatal("short gguf")
	}
	if q := inferGGUFQuantFromFilename("model-Q4_K_M.gguf"); q == "" {
		t.Fatal("infer quant")
	}

	cardPath := filepath.Join(dir, "README.md")
	if err := fileutil.WriteFile(cardPath, []byte("---\nlicense: mit\n---\nbody\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseModelCardFrontmatter(cardPath); !ok {
		t.Fatal("frontmatter")
	}
	if _, ok := parseModelCardFrontmatter(filepath.Join(dir, "missing.md")); ok {
		t.Fatal("missing card")
	}
	noFM := filepath.Join(dir, "nofm.md")
	if err := fileutil.WriteFile(noFM, []byte("no frontmatter"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, ok := parseModelCardFrontmatter(noFM); ok {
		t.Fatal("no fm")
	}
}

func TestSelectRuntimeCandidateFallback(t *testing.T) {
	t.Parallel()
	if _, ok := selectRuntimeCandidate(nil, ""); ok {
		t.Fatal("empty candidates")
	}
	cands := []RuntimeCandidate{
		{Name: "llama.cpp", Recommended: false},
		{Name: "vllm", Recommended: true},
	}
	got, ok := selectRuntimeCandidate(cands, "vLLM")
	if !ok || got.Name != "vllm" {
		t.Fatalf("requested: %+v %v", got, ok)
	}
	got, ok = selectRuntimeCandidate(cands, "")
	if !ok || got.Name != "vllm" {
		t.Fatalf("recommended: %+v %v", got, ok)
	}
	got, ok = selectRuntimeCandidate([]RuntimeCandidate{{Name: "only"}}, "")
	if !ok || got.Name != "only" {
		t.Fatalf("first: %+v %v", got, ok)
	}
	if _, ok := selectRuntimeCandidate(cands, "missing"); ok {
		t.Fatal("missing requested")
	}

	lookMiss := func(string) (string, error) { return "", errNotFoundForTest }
	_ = detectCompatibleRuntimes(FormatSafetensors, "", lookMiss, "darwin", "arm64")
	_ = detectCompatibleRuntimes(FormatGGUF, "llama.cpp", lookMiss, "linux", "amd64")
}

type notFoundError struct{}

func (notFoundError) Error() string { return "not found" }

var errNotFoundForTest error = notFoundError{}

func TestProbeEndpointStatusSkipBenchmark(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"served-model"}]}`))
	}))
	t.Cleanup(srv.Close)

	st := ProbeEndpointStatus(context.Background(), &llm.Config{
		Provider:  LocalProviderID,
		BaseURL:   srv.URL,
		ChatModel: defaultLocalModel,
		APIKey:    localDummyAPIKey,
	}, StatusProbeOptions{SkipBenchmark: true, HTTPClient: srv.Client()})
	if st == nil || !st.Listening || !st.Ready || st.ActiveModel != "served-model" {
		t.Fatalf("skip bench status: %+v", st)
	}

	dead := ProbeEndpointStatus(context.Background(), &llm.Config{
		Provider: ProviderID,
		BaseURL:  "http://127.0.0.1:1",
	}, StatusProbeOptions{SkipBenchmark: true, HTTPClient: &http.Client{Timeout: 200 * time.Millisecond}})
	if dead == nil || dead.Listening {
		t.Fatalf("dead endpoint: %+v", dead)
	}

	_ = ProbeEndpointStatus(context.Background(), nil, StatusProbeOptions{SkipBenchmark: true, HTTPClient: srv.Client()})
}

func TestPrepareOrServeStartAndRegister(t *testing.T) {
	dir := t.TempDir()
	ggufPath := filepath.Join(dir, "model-Q4_K_M.gguf")
	if err := fileutil.WriteFile(ggufPath, append([]byte("GGUF"), make([]byte, 64)...), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	var hits int
	ready := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		// Fail the initial AlreadyRunning probe, then succeed for waitForServerReady.
		if hits < 2 {
			http.Error(w, "warming", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"local-ready"}]}`))
	}))
	t.Cleanup(ready.Close)

	u := strings.TrimPrefix(ready.URL, "http://")
	host, portStr, _ := strings.Cut(u, ":")
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	proj := t.TempDir()
	started := false
	res, err := (LocalServerAdapter{}).PrepareOrServe(context.Background(), ggufPath, LocalServeOptions{
		Host:            host,
		Port:            port,
		Start:           true,
		Register:        true,
		ProjectRoot:     proj,
		ColdLoadTimeout: 2 * time.Second,
		ReadinessClient: ready.Client(),
		StartProcessFn: func(binary string, args []string) (int, error) {
			started = true
			return 4242, nil
		},
		InspectOptions: InspectOptions{
			GOOS:   "linux",
			GOARCH: "amd64",
			LookPathFn: func(name string) (string, error) {
				if name == "llama-server" {
					return "/usr/bin/llama-server", nil
				}
				return "", errNotFoundForTest
			},
			MountOptions: MountOptions{
				StatMountFn: func(string) (RawMountStats, error) {
					return RawMountStats{MountPoint: "/", FSType: "ext4", AvailBytes: 1 << 30}, nil
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("PrepareOrServe: %v", err)
	}
	if !started {
		t.Fatalf("expected StartProcessFn to run: %+v", res)
	}
	if !res.Started || res.PID != 4242 {
		t.Fatalf("started result: %+v", res)
	}
	if res.ModelID != "local-ready" {
		t.Fatalf("model id: %+v", res)
	}
}
