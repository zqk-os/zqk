package huggingface

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func writeHTTPBody(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	if _, err := w.Write([]byte(body)); err != nil {
		t.Errorf("http write failed: %v", err)
	}
}

func writeTestSafetensors(t *testing.T, dst string, headerJSON string) {
	t.Helper()
	buf := make([]byte, 8+len(headerJSON))
	binary.LittleEndian.PutUint64(buf[:8], uint64(len(headerJSON)))
	copy(buf[8:], headerJSON)
	if err := fileutil.WriteFile(dst, buf, paths.FilePerm600); err != nil {
		t.Fatalf("write safetensors %s: %v", dst, err)
	}
}

func parseTestServerHostPort(t *testing.T, rawURL string) (string, int) {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse url %q: %v", rawURL, err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatalf("parse port %q: %v", parsed.Port(), err)
	}
	return parsed.Hostname(), port
}

func TestProbeEndpointStatus_CompletionAndErrorPaths(t *testing.T) {
	t.Parallel()

	t.Run("openai_usage_tokens", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				writeHTTPBody(t, w, `{"data":[{"id":"demo-model"}]}`)
			case "/v1/chat/completions":
				writeHTTPBody(t, w, `{"choices":[{"message":{"content":"1 2 3"}}],"usage":{"completion_tokens":12}}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cfg := &llm.Config{
			Provider: LocalProviderID,
			BaseURL:  srv.URL + "/v1",
			APIKey:   "test-key",
		}
		st := ProbeEndpointStatus(context.Background(), cfg, StatusProbeOptions{})
		if !st.Listening || !st.Ready || st.CompletionTokens != 12 || st.ActiveModel != "demo-model" {
			t.Fatalf("unexpected ready status: %+v", st)
		}
	})

	t.Run("openai_choice_fallback_and_empty_choices", func(t *testing.T) {
		t.Parallel()
		mode := "choice"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				writeHTTPBody(t, w, `{"data":[{"id":"m1"}]}`)
				return
			}
			if mode == "choice" {
				writeHTTPBody(t, w, `{"choices":[{"message":{"content":"hello world tokens"}}]}`)
				return
			}
			writeHTTPBody(t, w, `{"choices":[]}`)
		}))
		defer srv.Close()

		cfg := &llm.Config{Provider: LocalProviderID, BaseURL: srv.URL + "/v1", ChatModel: "m1"}
		st1 := ProbeEndpointStatus(context.Background(), cfg, StatusProbeOptions{HTTPClient: srv.Client()})
		if !st1.Ready || st1.CompletionTokens <= 0 {
			t.Fatalf("expected estimated choice tokens, got %+v", st1)
		}
		mode = "empty"
		st2 := ProbeEndpointStatus(context.Background(), cfg, StatusProbeOptions{HTTPClient: srv.Client()})
		if !st2.Ready || st2.CompletionTokens != 1 {
			t.Fatalf("expected fallback 1 token on empty choices, got %+v", st2)
		}
	})

	t.Run("openai_http_error_and_malformed_json", func(t *testing.T) {
		t.Parallel()
		failMode := "http500"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				writeHTTPBody(t, w, `{"data":[{"id":"m-err"}]}`)
				return
			}
			if failMode == "http500" {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			writeHTTPBody(t, w, `{not-json`)
		}))
		defer srv.Close()

		cfg := &llm.Config{Provider: LocalProviderID, BaseURL: srv.URL + "/v1", ChatModel: "m-err"}
		st1 := ProbeEndpointStatus(context.Background(), cfg, StatusProbeOptions{HTTPClient: srv.Client()})
		if st1.Ready || !strings.Contains(st1.Error, "HTTP 500") {
			t.Fatalf("expected HTTP 500 failure, got %+v", st1)
		}
		failMode = "badjson"
		st2 := ProbeEndpointStatus(context.Background(), cfg, StatusProbeOptions{HTTPClient: srv.Client()})
		if st2.Ready || !strings.Contains(st2.Error, "decoding") {
			t.Fatalf("expected decode failure, got %+v", st2)
		}
	})
}

func TestProbeEndpointStatus_NegativeBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("skip_benchmark_models_error", func(t *testing.T) {
		t.Parallel()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		cfg := &llm.Config{Provider: LocalProviderID, BaseURL: srv.URL + "/v1"}
		st := ProbeEndpointStatus(context.Background(), cfg, StatusProbeOptions{
			SkipBenchmark: true,
			HTTPClient:    srv.Client(),
		})
		if st.Listening || st.Ready || st.Error == "" {
			t.Fatalf("expected non-ready status with error, got %+v", st)
		}
	})

	t.Run("connection_refused_on_chat_probe", func(t *testing.T) {
		t.Parallel()
		client := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/models") {
					return nil, errors.New("temporary models glitch")
				}
				return nil, syscall.ECONNREFUSED
			}),
		}
		cfg := &llm.Config{Provider: LocalProviderID, BaseURL: "http://127.0.0.1:1/v1", ChatModel: "m"}
		st := ProbeEndpointStatus(context.Background(), cfg, StatusProbeOptions{HTTPClient: client})
		if st.Listening || st.Ready || !strings.Contains(st.Message, "no model server is listening") {
			t.Fatalf("expected not-listening status, got %+v", st)
		}
	})

	t.Run("nil_config_and_non_openai_fail_closed", func(t *testing.T) {
		t.Parallel()
		refuseClient := &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return nil, syscall.ECONNREFUSED
			}),
		}
		stNil := ProbeEndpointStatus(context.Background(), nil, StatusProbeOptions{
			SkipBenchmark: true,
			HTTPClient:    refuseClient,
		})
		if stNil == nil {
			t.Fatal("expected non-nil status for nil cfg")
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		stNonOAI := ProbeEndpointStatus(ctx, &llm.Config{
			Provider: llm.AnthropicProviderID,
			BaseURL:  "",
			APIKey:   "",
		}, StatusProbeOptions{HTTPClient: refuseClient})
		if stNonOAI.Ready {
			t.Fatalf("expected non-OpenAI canceled probe not ready: %+v", stNonOAI)
		}
	})
}

func TestInspectCheckpoint_HubAndLocalBoundaryPaths(t *testing.T) {
	t.Run("empty_and_invalid_targets", func(t *testing.T) {
		if _, err := InspectCheckpoint(context.Background(), "   ", InspectOptions{}); err == nil {
			t.Fatal("expected error for blank target")
		}
		if _, err := InspectCheckpoint(context.Background(), "not-a-valid-path-or-repo", InspectOptions{}); err == nil {
			t.Fatal("expected error for invalid target")
		}
	})

	t.Run("single_files_and_mixed_dir", func(t *testing.T) {
		dir := t.TempDir()
		stFile := filepath.Join(dir, "single.safetensors")
		writeTestSafetensors(t, stFile, `{"w":{"dtype":"F16","shape":[4,8]}}`)
		stInfo, err := InspectCheckpoint(context.Background(), stFile, InspectOptions{})
		if err != nil || stInfo.Format != FormatSafetensors || stInfo.ParameterCount != 32 {
			t.Fatalf("single safetensors inspect failed: info=%+v err=%v", stInfo, err)
		}

		badGGUF := filepath.Join(dir, "model-Q4_K_M.gguf")
		if err := fileutil.WriteFile(badGGUF, []byte("NOPE"), paths.FilePerm600); err != nil {
			t.Fatalf("write bad gguf: %v", err)
		}
		ggufInfo, err := InspectCheckpoint(context.Background(), badGGUF, InspectOptions{})
		if err != nil || ggufInfo.Format != FormatGGUF || ggufInfo.Quantization != "Q4_K_M" || len(ggufInfo.Warnings) == 0 {
			t.Fatalf("single gguf inspect failed: info=%+v err=%v", ggufInfo, err)
		}

		mixedDir := filepath.Join(dir, "mixed")
		if err := fileutil.MkdirAll(filepath.Join(mixedDir, "subdir"), paths.DirPerm750); err != nil {
			t.Fatalf("mkdir mixed: %v", err)
		}
		writeTestSafetensors(t, filepath.Join(mixedDir, "a.safetensors"), `{"w":{"dtype":"BF16","shape":[2,2]}}`)
		if err := fileutil.WriteFile(filepath.Join(mixedDir, "b.gguf"), []byte("GGUF1234"), paths.FilePerm600); err != nil {
			t.Fatalf("write gguf in mixed: %v", err)
		}
		if err := os.Symlink(stFile, filepath.Join(mixedDir, "link.safetensors")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(mixedDir, "tokenizer.json"), []byte(`{}`), paths.FilePerm600); err != nil {
			t.Fatalf("write tokenizer.json: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(mixedDir, "README.md"), []byte("---\nlicense: apache-2.0\npipeline_tag: text-generation\nlibrary_name: transformers\ntags:\n  - code\n---\n# Card\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write README: %v", err)
		}
		mixedInfo, err := InspectCheckpoint(context.Background(), mixedDir, InspectOptions{
			MountOptions: MountOptions{
				StatMountFn: func(string) (RawMountStats, error) {
					return RawMountStats{MountPoint: "/mnt/hf", FSType: "fuse.xet", Source: "hf://bucket", AvailBytes: 10}, nil
				},
			},
		})
		if err != nil || !mixedInfo.HasTokenizer || mixedInfo.License != "apache-2.0" || len(mixedInfo.Warnings) < 2 {
			t.Fatalf("mixed dir inspect failed: info=%+v err=%v", mixedInfo, err)
		}
	})
}

func TestInspectCheckpoint_HubBoundaryPaths(t *testing.T) {
	t.Run("hub_gguf_safetensors_and_errors", func(t *testing.T) {
		cacheRoot := t.TempDir()
		snapDir := filepath.Join(cacheRoot, "hub", "models--org--gguf-model", "snapshots", "rev1")
		if err := fileutil.MkdirAll(snapDir, paths.DirPerm750); err != nil {
			t.Fatalf("mkdir snap: %v", err)
		}
		t.Setenv("HF_XET_CACHE", "")
		t.Setenv("HF_HUB_CACHE", cacheRoot)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/models/org/not-found":
				http.NotFound(w, r)
			case "/api/models/org/gated":
				http.Error(w, "denied", http.StatusForbidden)
			case "/api/models/org/server-err":
				http.Error(w, "err", http.StatusBadGateway)
			case "/api/models/org/bad-json":
				writeHTTPBody(t, w, "{bad")
			case "/api/models/org/gguf-model":
				writeHTTPBody(t, w, `{"pipeline_tag":"text-generation","siblings":[{"rfilename":"model-Q5_K_M.gguf","lfs":{"size":2048}},{"rfilename":"config.json","size":10},{"rfilename":"tokenizer.json","size":20}],"gguf":{"total":1000000,"context_length":8192,"architecture":"llama"}}`)
			case "/api/models/org/param-only":
				writeHTTPBody(t, w, `{"safetensors":{"total":1000000,"parameters":{"BF16":1000000}}}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		opts := InspectOptions{HubAPIBaseURL: srv.URL, HTTPClient: srv.Client(), AuthToken: "tok"}
		for _, badRepo := range []string{"org/not-found", "org/gated", "org/server-err", "org/bad-json"} {
			if _, err := InspectCheckpoint(context.Background(), badRepo, opts); err == nil {
				t.Fatalf("expected error for hub repo %s", badRepo)
			}
		}

		ggufHub, err := InspectCheckpoint(context.Background(), "org/gguf-model", opts)
		if err != nil || ggufHub.Format != FormatGGUF || ggufHub.ContextLength != 8192 || ggufHub.LocalCachePath != snapDir {
			t.Fatalf("unexpected gguf hub info: %+v err=%v", ggufHub, err)
		}
		paramHub, err := InspectCheckpoint(context.Background(), "org/param-only", opts)
		if err != nil || paramHub.Format != FormatSafetensors || paramHub.WeightBytes <= 0 {
			t.Fatalf("unexpected param-only hub info: %+v err=%v", paramHub, err)
		}
	})
}

func TestLocalServerAdapter_PrepareServeAndConfigErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestSafetensors(t, filepath.Join(dir, "model.safetensors"), `{"w":{"dtype":"F16","shape":[2,2]}}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			writeHTTPBody(t, w, `{"data":[{"id":"served-model"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	host, port := parseTestServerHostPort(t, srv.URL)

	var adapter LocalServerAdapter
	projRoot := t.TempDir()
	cfgPath := filepath.Join(projRoot, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm750); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte("llm:\n  api_key: secret\n"), paths.FilePerm600); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	res, err := adapter.PrepareOrServe(context.Background(), dir, LocalServeOptions{
		Runtime:         "text-generation-inference",
		Host:            host,
		Port:            port,
		Start:           true,
		Register:        true,
		ProjectRoot:     projRoot,
		Registry:        llm.NewEngineRegistry(),
		ReadinessClient: srv.Client(),
		InspectOptions: InspectOptions{
			GOOS:   "linux",
			GOARCH: "amd64",
			LookPathFn: func(bin string) (string, error) {
				if bin == "text-generation-launcher" {
					return "/usr/local/bin/text-generation-launcher", nil
				}
				return "", errors.New("not found")
			},
		},
	})
	if err != nil || !res.AlreadyRunning || !res.Registered || res.ModelID != "served-model" {
		t.Fatalf("PrepareOrServe already running failed: res=%+v err=%v", res, err)
	}

	rawCfg, err := fileutil.ReadFile(cfgPath)
	if err != nil || strings.Contains(string(rawCfg), "secret") {
		t.Fatalf("expected api_key stripped from config, got %q err=%v", string(rawCfg), err)
	}

	if err := fileutil.WriteFile(cfgPath, []byte(":::bad-yaml\n\t["), paths.FilePerm600); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, err := registerLocalProviderInConfig(projRoot, res.BaseURL, "m"); err == nil {
		t.Fatal("expected yaml unmarshal error")
	}

	if got := deriveLocalModelID(nil); got != defaultLocalModel {
		t.Fatalf("deriveLocalModelID(nil) = %q", got)
	}
	if got := deriveLocalModelID(&CheckpointInfo{}); got != defaultLocalModel {
		t.Fatalf("deriveLocalModelID(empty) = %q", got)
	}
}

func TestLocalServerAdapter_StartDetachedAndTimeout(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	pid, err := startDetachedServerProcess(exe, []string{"-test.run=^$"})
	if err != nil || pid <= 0 {
		t.Fatalf("startDetachedServerProcess failed: pid=%d err=%v", pid, err)
	}

	dir := t.TempDir()
	writeTestSafetensors(t, filepath.Join(dir, "model.safetensors"), `{"w":{"dtype":"F16","shape":[2,2]}}`)

	var adapter LocalServerAdapter
	_, startErr := adapter.PrepareOrServe(context.Background(), dir, LocalServeOptions{
		Runtime:         "vllm",
		Host:            "127.0.0.1",
		Port:            1,
		Start:           true,
		ColdLoadTimeout: 20 * time.Millisecond,
		ReadinessClient: &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return nil, syscall.ECONNREFUSED
			}),
		},
		StartProcessFn: func(string, []string) (int, error) {
			return 4242, nil
		},
		InspectOptions: InspectOptions{
			GOOS:   "linux",
			GOARCH: "amd64",
			LookPathFn: func(bin string) (string, error) {
				if bin == "vllm" {
					return "/usr/bin/vllm", nil
				}
				return "", errors.New("missing")
			},
		},
	})
	if startErr == nil || !strings.Contains(startErr.Error(), "did not become ready") {
		t.Fatalf("expected readiness timeout error, got %v", startErr)
	}

	if _, _, ok := parseSafetensorsHeader(filepath.Join(dir, "missing.safetensors")); ok {
		t.Fatal("expected false for missing safetensors file")
	}
	shortPath := filepath.Join(dir, "short.safetensors")
	if err := fileutil.WriteFile(shortPath, []byte("123"), paths.FilePerm600); err != nil {
		t.Fatalf("write short: %v", err)
	}
	if _, _, ok := parseSafetensorsHeader(shortPath); ok {
		t.Fatal("expected false for truncated safetensors file")
	}
}
