package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/circuitbreaker"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/specbuilder"
	"github.com/zqk-os/zqk/pkg/specbuilder/api_builders"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFalGenerator_ErrorAndResiliencePaths(t *testing.T) {
	// Empty API key rejected.
	if _, err := NewFalGenerator("", "", ""); err == nil {
		t.Fatal("expected error for empty apiKey")
	}

	// Default baseURL/modelPath populated.
	defGen, err := NewFalGenerator("k", "", "")
	if err != nil {
		t.Fatalf("NewFalGenerator default failed: %v", err)
	}
	if defGen.baseURL == "" || defGen.modelPath == "" {
		t.Fatalf("expected defaults populated, got baseURL=%q modelPath=%q", defGen.baseURL, defGen.modelPath)
	}
	if _, err := defGen.GenerateAudio(context.Background(), AudioRequest{Prompt: "x"}); err == nil {
		t.Fatal("expected GenerateAudio unsupported error")
	}

	// Circuit breaker open -> immediate error without hitting server.
	cbOpenGen, err := NewFalGenerator("k", "http://127.0.0.1:1", "/model")
	if err != nil {
		t.Fatalf("NewFalGenerator failed: %v", err)
	}
	for i := 0; i < 10; i++ {
		cbOpenGen.cb.RecordFailure()
	}
	if _, err := cbOpenGen.GenerateVideo(context.Background(), VideoRequest{
		Prompt:      "scene",
		ImageURL:    "https://img.example/a.png",
		AspectRatio: "16:9",
		Duration:    "5s",
		AudioURL:    "https://audio.example/a.mp3",
	}); err == nil {
		t.Fatal("expected error when circuit breaker is open")
	}

	// 400 API error in GenerateVideo + malformed JSON decode error.
	mode := "400"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "400":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"bad prompt"}`))
		case "badjson":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{invalid-json`))
		case "poll_badjson":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`not-json`))
		case "poll_400":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`not found`))
		case "poll_failed":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"FAILED","error":"gpu oom"}`))
		case "poll_in_progress":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"IN_PROGRESS"}`))
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`server boom`))
		}
	}))
	defer srv.Close()

	gen, err := NewFalGenerator("test-key", srv.URL, "/m")
	if err != nil {
		t.Fatalf("NewFalGenerator failed: %v", err)
	}
	gen.cb = circuitbreaker.NewCircuitBreaker()

	if _, err := gen.GenerateVideo(context.Background(), VideoRequest{
		Prompt:      "test",
		ImageURL:    "https://example.invalid/i.png",
		AspectRatio: "16:9",
		Duration:    "5s",
		AudioURL:    "https://example.invalid/a.mp3",
	}); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("expected 400 error, got: %v", err)
	}

	mode = "badjson"
	if _, err := gen.GenerateVideo(context.Background(), VideoRequest{Prompt: "test"}); err == nil {
		t.Fatal("expected decode error for malformed JSON")
	}

	mode = "poll_badjson"
	if url, err := gen.PollStatus(context.Background(), "job-1"); err != nil || url != "" {
		t.Fatalf("poll_badjson: got (%q, %v), want (\"\", nil)", url, err)
	}

	mode = "poll_in_progress"
	if url, err := gen.PollStatus(context.Background(), "job-1"); err != nil || url != "" {
		t.Fatalf("poll_in_progress: got (%q, %v), want (\"\", nil)", url, err)
	}

	mode = "poll_400"
	if _, err := gen.PollStatus(context.Background(), "job-1"); err == nil {
		t.Fatal("expected error for poll 404")
	}

	mode = "poll_failed"
	if _, err := gen.PollStatus(context.Background(), "job-1"); err == nil {
		t.Fatal("expected error for poll FAILED status")
	}

	// Context canceled during 500 retry backoff.
	mode = "500"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gen.GenerateVideo(ctx, VideoRequest{Prompt: "canceled"}); err == nil {
		t.Fatal("expected error on canceled context")
	}
}

func TestMubertGenerator_AuthGenerateAndPollErrors(t *testing.T) {
	mode := "auth_400"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "auth_400":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`unauthorized`))
		case "auth_badjson":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{bad`))
		case "gen_400":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`bad audio req`))
		case "gen_badjson":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{bad`))
		case "poll_400":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`err`))
		case "poll_badjson":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{bad`))
		case "poll_pending":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"generations":[{"status":"processing"}]}}`))
		case "poll_done":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"generations":[{"status":"done","url":"https://cdn.example/track.mp3"}]}}`))
		}
	}))
	defer srv.Close()

	apiClient, _ := specbuilder.NewBuilder().WithSpec(specbuilder.APISpec{Name: "test", BaseURL: srv.URL}).Build()
	m := &MubertGenerator{
		companyID:   "cid",
		licenseTok:  "ltok",
		customerID:  "cust",
		accessToken: "at",
		baseURL:     srv.URL,
		client:      apiClient,
		logger:      logging.NewEventLogger(pkgctx.NewSystemContext()),
	}

	if err := m.authenticate(context.Background()); err == nil {
		t.Fatal("expected auth 401 error")
	}
	mode = "auth_badjson"
	if err := m.authenticate(context.Background()); err == nil {
		t.Fatal("expected auth decode error")
	}

	mode = "gen_400"
	if _, err := m.GenerateAudio(context.Background(), AudioRequest{Prompt: "upbeat", Style: "electronic"}); err == nil {
		t.Fatal("expected GenerateAudio 400 error")
	}
	mode = "gen_badjson"
	if _, err := m.GenerateAudio(context.Background(), AudioRequest{Prompt: "upbeat"}); err == nil {
		t.Fatal("expected GenerateAudio decode error")
	}

	mode = "poll_400"
	if _, err := m.PollStatus(context.Background(), "track-1"); err == nil {
		t.Fatal("expected PollStatus 500 error")
	}
	mode = "poll_badjson"
	if _, err := m.PollStatus(context.Background(), "track-1"); err == nil {
		t.Fatal("expected PollStatus decode error")
	}
	mode = "poll_pending"
	if url, err := m.PollStatus(context.Background(), "track-1"); err != nil || url != "" {
		t.Fatalf("poll_pending: got (%q, %v), want (\"\", nil)", url, err)
	}
	mode = "poll_done"
	if url, err := m.PollStatus(context.Background(), "track-1"); err != nil || url != "https://cdn.example/track.mp3" {
		t.Fatalf("poll_done: got (%q, %v), want track URL", url, err)
	}
}

func TestOpenAITTSGenerator_SuccessAndErrorPaths(t *testing.T) {
	mode := "400"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "400" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`rate limited`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("fake-mp3-bytes"))
	}))
	defer srv.Close()

	apiClient, _ := specbuilder.NewBuilder().WithSpec(specbuilder.APISpec{Name: "test", BaseURL: srv.URL}).Build()
	o := &OpenAITTSGenerator{
		apiKey:  "sk-test",
		baseURL: srv.URL,
		client:  apiClient,
	}

	if _, err := o.GenerateAudio(context.Background(), AudioRequest{Prompt: "hello"}); err == nil {
		t.Fatal("expected 429 error from OpenAITTSGenerator")
	}

	mode = "200"
	outPath, err := o.GenerateAudio(context.Background(), AudioRequest{Prompt: "hello"})
	if err != nil {
		t.Fatalf("GenerateAudio happy path failed: %v", err)
	}
	localPath := strings.TrimPrefix(outPath, "file://")
	t.Cleanup(func() { _ = fileutil.Remove(localPath) })
	data, err := fileutil.ReadFile(localPath)
	if err != nil || string(data) != "fake-mp3-bytes" {
		t.Fatalf("unexpected audio output: %q, err=%v", string(data), err)
	}
}

type mockAPIClient struct {
	doFn func(req *http.Request) (*http.Response, error)
}

func (m mockAPIClient) Do(req *http.Request) (*http.Response, error) {
	return m.doFn(req)
}

type errCloseReadCloser struct {
	err error
}

func (e errCloseReadCloser) Read([]byte) (int, error) { return 0, e.err }
func (e errCloseReadCloser) Close() error             { return nil }

func TestFalMubertOpenAI_FailClosedErrorBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Fal: empty request_id, 400 with failing body reader, PollStatus read failure & open CB, fetchFinalResult open CB.
	falEmptyReqID := &FalGenerator{
		apiKey:    "k",
		baseURL:   "http://fal.local",
		modelPath: "/m",
		cb:        circuitbreaker.NewCircuitBreaker(),
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString(`{}`))}, nil
		}},
	}
	if _, err := falEmptyReqID.GenerateVideo(ctx, VideoRequest{Prompt: "p"}); err == nil || !strings.Contains(err.Error(), "no request_id") {
		t.Fatalf("expected empty request_id error, got %v", err)
	}

	falBadBody := &FalGenerator{
		apiKey:    "k",
		baseURL:   "http://fal.local",
		modelPath: "/m",
		cb:        circuitbreaker.NewCircuitBreaker(),
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadRequest, Body: errCloseReadCloser{err: errors.New("body boom")}}, nil
		}},
	}
	if _, err := falBadBody.GenerateVideo(ctx, VideoRequest{Prompt: "p"}); err == nil || !strings.Contains(err.Error(), "failed to read body") {
		t.Fatalf("expected body read fallback error, got %v", err)
	}

	falPollReadErr := &FalGenerator{
		apiKey:    "k",
		baseURL:   "http://fal.local",
		modelPath: "/m",
		cb:        circuitbreaker.NewCircuitBreaker(),
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: errCloseReadCloser{err: errors.New("status read err")}}, nil
		}},
	}
	if _, err := falPollReadErr.PollStatus(ctx, "job-1"); err == nil || !strings.Contains(err.Error(), "failed to read status body") {
		t.Fatalf("expected status read error, got %v", err)
	}

	for i := 0; i < 10; i++ {
		falPollReadErr.cb.RecordFailure()
	}
	if _, err := falPollReadErr.PollStatus(ctx, "job-1"); err == nil {
		t.Fatal("expected PollStatus error when circuit breaker is open")
	}
	if _, err := falPollReadErr.fetchFinalResult(ctx, "/m", "job-1"); err == nil {
		t.Fatal("expected fetchFinalResult error when circuit breaker is open")
	}

	// Fal executeWithResilience: transport error with canceled ctx, and 500 with body read error + canceled ctx.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	falNetErr := &FalGenerator{
		apiKey: "k", baseURL: "http://fal.local", modelPath: "/m",
		cb: circuitbreaker.NewCircuitBreaker(),
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial tcp refused")
		}},
	}
	bNet := api_builders.NewBuilder().SetURL("http://fal.local/m").SetMethod(http.MethodPost).SetClient(falNetErr.client)
	if _, err := falNetErr.executeWithResilience(canceledCtx, bNet); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on transport retry, got %v", err)
	}

	fal500ReadErr := &FalGenerator{
		apiKey: "k", baseURL: "http://fal.local", modelPath: "/m",
		cb: circuitbreaker.NewCircuitBreaker(),
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: errCloseReadCloser{err: errors.New("500 body err")}}, nil
		}},
	}
	b500 := api_builders.NewBuilder().SetURL("http://fal.local/m").SetMethod(http.MethodPost).SetClient(fal500ReadErr.client)
	if _, err := fal500ReadErr.executeWithResilience(canceledCtx, b500); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on 500 body-err retry, got %v", err)
	}
}

func TestMubertAndOpenAI_FailClosedErrorBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Mubert: transport errors on authenticate, GenerateAudio, PollStatus; empty track ID; empty generations.
	mNetErr := &MubertGenerator{
		companyID: "c", licenseTok: "l", baseURL: "http://mubert.local",
		logger: logging.NewEventLogger(pkgctx.NewSystemContext()),
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return nil, errors.New("mubert unreachable")
		}},
	}
	if err := mNetErr.authenticate(ctx); err == nil {
		t.Fatal("expected authenticate transport error")
	}
	if _, err := mNetErr.GenerateAudio(ctx, AudioRequest{Prompt: "epic"}); err == nil {
		t.Fatal("expected GenerateAudio transport error")
	}
	if _, err := mNetErr.PollStatus(ctx, "t-1"); err == nil {
		t.Fatal("expected PollStatus transport error")
	}

	mEmpty := &MubertGenerator{
		companyID: "c", licenseTok: "l", baseURL: "http://mubert.local",
		logger: logging.NewEventLogger(pkgctx.NewSystemContext()),
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString(`{"data":{"id":"","generations":[]}}`))}, nil
		}},
	}
	if _, err := mEmpty.GenerateAudio(ctx, AudioRequest{Prompt: "epic"}); err == nil || !strings.Contains(err.Error(), "no track id") {
		t.Fatalf("expected empty track id error, got %v", err)
	}
	if url, err := mEmpty.PollStatus(ctx, "t-1"); err != nil || url != "" {
		t.Fatalf("expected empty url for empty generations, got (%q, %v)", url, err)
	}

	// OpenAI TTS: transport error and body read failure.
	oNetErr := &OpenAITTSGenerator{
		apiKey: "sk", baseURL: "http://openai.local",
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return nil, errors.New("tts unreachable")
		}},
	}
	if _, err := oNetErr.GenerateAudio(ctx, AudioRequest{Prompt: "hi"}); err == nil {
		t.Fatal("expected OpenAI TTS transport error")
	}
	oBodyErr := &OpenAITTSGenerator{
		apiKey: "sk", baseURL: "http://openai.local",
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: errCloseReadCloser{err: errors.New("tts read err")}}, nil
		}},
	}
	if _, err := oBodyErr.GenerateAudio(ctx, AudioRequest{Prompt: "hi"}); err == nil {
		t.Fatal("expected OpenAI TTS body read error")
	}
}

func TestOpenAITTSGenerator_CreateTempFailure(t *testing.T) {
	// Serial: overrides TMPDIR via t.Setenv.
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "nonexistent-tmp-dir"))
	o := &OpenAITTSGenerator{
		apiKey: "sk", baseURL: "http://openai.local",
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString("mp3"))}, nil
		}},
	}
	if _, err := o.GenerateAudio(context.Background(), AudioRequest{Prompt: "hello"}); err == nil {
		t.Fatal("expected CreateTemp failure when TMPDIR does not exist")
	}
}

func TestFalGenerator_ExecuteWithResilience_ExhaustsRetries(t *testing.T) {
	t.Parallel()

	t.Run("transport_error_exhausted", func(t *testing.T) {
		t.Parallel()
		var attempts atomic.Int32
		gen := &FalGenerator{
			apiKey: "k", baseURL: "http://fal.local", modelPath: "/m",
			cb: circuitbreaker.NewCircuitBreaker(),
			client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
				attempts.Add(1)
				return nil, errors.New("transient dial error")
			}},
		}
		b := api_builders.NewBuilder().SetURL("http://fal.local/m").SetMethod(http.MethodPost).SetClient(gen.client)
		if _, err := gen.executeWithResilience(context.Background(), b); err == nil {
			t.Fatal("expected error after exhausting retries")
		}
		if attempts.Load() != 3 {
			t.Fatalf("expected 3 attempts, got %d", attempts.Load())
		}
	})

	t.Run("http_500_exhausted", func(t *testing.T) {
		t.Parallel()
		var attempts atomic.Int32
		gen := &FalGenerator{
			apiKey: "k", baseURL: "http://fal.local", modelPath: "/m",
			cb: circuitbreaker.NewCircuitBreaker(),
			client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
				attempts.Add(1)
				return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(bytes.NewBufferString("err"))}, nil
			}},
		}
		b := api_builders.NewBuilder().SetURL("http://fal.local/m").SetMethod(http.MethodPost).SetClient(gen.client)
		resp, err := gen.executeWithResilience(context.Background(), b)
		if err != nil {
			t.Fatalf("expected final 500 response returned without error, got %v", err)
		}
		if resp.StatusCode != http.StatusInternalServerError || attempts.Load() != 3 {
			t.Fatalf("expected 500 after 3 attempts, got status=%d attempts=%d", resp.StatusCode, attempts.Load())
		}
	})
}
