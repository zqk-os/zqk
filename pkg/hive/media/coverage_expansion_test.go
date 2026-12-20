package media

import (
	"context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/circuitbreaker"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/specbuilder"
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
