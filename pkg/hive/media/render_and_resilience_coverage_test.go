package media

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/specbuilder/api_builders"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestNewMubertGenerator_ConfigAndAuthPaths(t *testing.T) {
	ctx := context.Background()

	// Missing credentials should fail fast with ErrInvalidConfig.
	t.Setenv(zqkenv.MubertCompanyID().Key, "")
	t.Setenv(zqkenv.MubertLicToken().Key, "")
	if _, err := NewMubertGenerator(ctx); err == nil {
		t.Fatalf("expected ErrInvalidConfig when Mubert credentials are empty")
	}

	// Auth success + GenerateAudio success against local httptest server.
	var failAuth bool
	var failTrack bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/service/customers"):
			if failAuth {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"bad_token"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"id":"cust-1","access":{"token":"acc-tok-1"}}}`))
		case strings.HasSuffix(r.URL.Path, "/public/tracks"):
			if failTrack {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"bad_prompt"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"id":"track-job-42"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := config.Get()
	origMubert := cfg.LLM.MubertBaseURL
	u := srv.URL
	cfg.LLM.MubertBaseURL = &u
	t.Cleanup(func() { cfg.LLM.MubertBaseURL = origMubert })

	t.Setenv(zqkenv.MubertCompanyID().Key, "company-1")
	t.Setenv(zqkenv.MubertLicToken().Key, "lic-tok-1")

	gen, err := NewMubertGenerator(ctx)
	if err != nil {
		t.Fatalf("NewMubertGenerator failed: %v", err)
	}
	if gen.customerID != "cust-1" || gen.accessToken != "acc-tok-1" {
		t.Fatalf("unexpected auth state: customerID=%q accessToken=%q", gen.customerID, gen.accessToken)
	}

	jobID, err := gen.GenerateAudio(ctx, AudioRequest{Prompt: "cinematic synthwave"})
	if err != nil || jobID != "track-job-42" {
		t.Fatalf("expected track-job-42, got %q err=%v", jobID, err)
	}

	failTrack = true
	if _, err := gen.GenerateAudio(ctx, AudioRequest{Prompt: "fail"}); err == nil {
		t.Fatalf("expected GenerateAudio error on 400 response")
	}

	failAuth = true
	if _, err := NewMubertGenerator(ctx); err == nil {
		t.Fatalf("expected NewMubertGenerator auth failure on 401")
	}
}

func TestFalGenerator_ResilienceAndErrorBranches(t *testing.T) {
	statusCode := http.StatusInternalServerError
	body := `{"status":"FAILED","error":"boom"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statusCode)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	gen, err := NewFalGenerator("fal-key", srv.URL+"/", "fal-ai/kling")
	if err != nil {
		t.Fatalf("NewFalGenerator failed: %v", err)
	}

	// 500 response with pre-cancelled context hits retry ctx.Done() immediately without sleeping.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	b := api_builders.NewBuilder().SetURL(srv.URL + "/retry").SetMethod(http.MethodGet).SetClient(gen.client)
	if _, err := gen.executeWithResilience(cancelCtx, b); err == nil {
		t.Fatalf("expected context canceled error from executeWithResilience")
	}

	// 429 response with cancelled context also exits immediately.
	statusCode = http.StatusTooManyRequests
	if _, err := gen.executeWithResilience(cancelCtx, b); err == nil {
		t.Fatalf("expected context canceled error on 429")
	}

	// PollStatus: FAILED, IN_PROGRESS, and unexpected payload.
	ctx := context.Background()
	statusCode = http.StatusOK
	body = `{"status":"IN_PROGRESS"}`
	if url, err := gen.PollStatus(ctx, "job-1"); err != nil || url != "" {
		t.Fatalf("expected empty URL for IN_PROGRESS, got %q err=%v", url, err)
	}

	body = `{"status":"FAILED"}`
	if _, err := gen.PollStatus(ctx, "job-1"); err == nil {
		t.Fatalf("expected error for FAILED status")
	}

	body = `{"unexpected":true}`
	if _, err := gen.PollStatus(ctx, "job-1"); err == nil {
		t.Fatalf("expected error for unexpected status payload")
	}

	// fetchFinalResult: invalid JSON and missing video URL.
	body = `not-json`
	if _, err := gen.fetchFinalResult(ctx, "fal-ai/kling", "job-1"); err == nil {
		t.Fatalf("expected JSON decode error from fetchFinalResult")
	}
	body = `{"video":{"url":""}}`
	if _, err := gen.fetchFinalResult(ctx, "fal-ai/kling", "job-1"); err == nil {
		t.Fatalf("expected missing video URL error from fetchFinalResult")
	}

	// Open circuit breaker refuses requests immediately.
	for i := 0; i < 10; i++ {
		gen.cb.RecordFailure()
	}
	if _, err := gen.executeWithResilience(ctx, b); err == nil {
		t.Fatalf("expected open circuit breaker error")
	}
}

func TestRenderCommercial_EndToEndAndGuards(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	// Missing visual plan path.
	if err := RenderCommercial(ctx, filepath.Join(tmp, "missing.yaml"), tmp); err == nil {
		t.Fatalf("expected error for missing visual plan")
	}

	// Invalid scenes field.
	badPlan := filepath.Join(tmp, "bad_plan.yaml")
	if err := fileutil.WriteFile(badPlan, []byte("id: plan-bad\nscenes: not-a-list\n"), 0o600); err != nil {
		t.Fatalf("write bad plan: %v", err)
	}
	if err := RenderCommercial(ctx, badPlan, tmp); err == nil {
		t.Fatalf("expected error for invalid scenes field")
	}

	// Stub ffmpeg & ffprobe in temp bin dir on PATH.
	binDir := filepath.Join(tmp, "bin")
	if err := fileutil.MkdirAll(binDir, 0o750); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	ffmpegStub := filepath.Join(binDir, "ffmpeg")
	ffmpegScript := "#!/bin/sh\nfor last; do :; done\nmkdir -p \"$(dirname \"$last\")\"\necho stub-mp4 > \"$last\"\nexit 0\n"
	if err := fileutil.WriteFile(ffmpegStub, []byte(ffmpegScript), 0o700); err != nil {
		t.Fatalf("write ffmpeg stub: %v", err)
	}
	ffprobeStub := filepath.Join(binDir, "ffprobe")
	ffprobeScript := "#!/bin/sh\necho 4.5\nexit 0\n"
	if err := fileutil.WriteFile(ffprobeStub, []byte(ffprobeScript), 0o700); err != nil {
		t.Fatalf("write ffprobe stub: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Local httptest server mocking Mubert, Fal, OpenAI TTS, and video download.
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/service/customers"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"id":"c1","access":{"token":"t1"}}}`))
		case strings.HasSuffix(r.URL.Path, "/public/tracks"):
			// Return 400 so soundtrack generation logs failure and skips 5s poll loop,
			// exercising the audio-fallback + Rename branch deterministically.
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"skip_audio"}`))
		case strings.HasSuffix(r.URL.Path, "/audio/speech"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("fake-mp3-audio-bytes"))
		case strings.HasSuffix(r.URL.Path, "/requests/vid-job-1/status"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"COMPLETED"}`))
		case strings.HasSuffix(r.URL.Path, "/requests/vid-job-1"):
			w.WriteHeader(http.StatusOK)
			resp := map[string]any{"video": map[string]string{"url": srvURL + "/assets/scene1.mp4"}}
			_ = json.NewEncoder(w).Encode(resp)
		case strings.HasSuffix(r.URL.Path, "/assets/scene1.mp4"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("fake-mp4-video-bytes"))
		case strings.Contains(r.URL.Path, "fal-ai/kling"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"request_id":"vid-job-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cfg := config.Get()
	origMubert, origFal, origOpenAI := cfg.LLM.MubertBaseURL, cfg.LLM.FalBaseURL, cfg.LLM.OpenAIBaseURL
	mURL := srv.URL
	fURL := srv.URL + "/"
	oURL := srv.URL + "/audio/speech"
	cfg.LLM.MubertBaseURL = &mURL
	cfg.LLM.FalBaseURL = &fURL
	cfg.LLM.OpenAIBaseURL = &oURL
	t.Cleanup(func() {
		cfg.LLM.MubertBaseURL = origMubert
		cfg.LLM.FalBaseURL = origFal
		cfg.LLM.OpenAIBaseURL = origOpenAI
	})

	t.Setenv(zqkenv.MubertCompanyID().Key, "co-1")
	t.Setenv(zqkenv.MubertLicToken().Key, "lic-1")
	t.Setenv(zqkenv.FalAPIKey().Key, "fal-secret")
	t.Setenv(zqkenv.FalModelPath().Key, "fal-ai/kling")
	t.Setenv(zqkenv.OpenAIAPIKey().Key, "openai-secret")

	// Valid plan with 1 rich scene (image_url + voiceover + visual) and 1 blank scene (skipped).
	outDir := filepath.Join(tmp, "out")
	if err := fileutil.MkdirAll(outDir, 0o750); err != nil {
		t.Fatalf("mkdir out: %v", err)
	}
	planPath := filepath.Join(tmp, "plan.yaml")
	planYAML := fmt.Sprintf(`id: plan-demo-1
audio_prompt: Epic orchestral score
scenes:
  - id: s1
    visual: Cinematic sunrise over mountains
    voiceover: Welcome to the future.
    image_url: %s/seed.png
  - id: s2
    visual: ""
`, srv.URL)
	if err := fileutil.WriteFile(planPath, []byte(planYAML), 0o600); err != nil {
		t.Fatalf("write plan: %v", err)
	}

	if err := RenderCommercial(ctx, planPath, outDir); err != nil {
		t.Fatalf("RenderCommercial failed: %v", err)
	}

	for _, expected := range []string{
		"final_commercial.mp4",
		"digital_asset_seed_1.yaml",
		"digital_asset_scene_1.yaml",
		"digital_asset_final.yaml",
	} {
		if _, err := fileutil.Stat(filepath.Join(outDir, expected)); err != nil {
			t.Errorf("expected artifact %s to exist: %v", expected, err)
		}
	}
}
