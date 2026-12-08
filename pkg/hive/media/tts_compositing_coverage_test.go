package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestOpenAITTSGenerator_FullLifecycle(t *testing.T) {
	ctx := context.Background()

	t.Run("missing_api_key_returns_invalid_config", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "")
		if _, err := NewOpenAITTSGenerator(); err != ErrInvalidConfig {
			t.Fatalf("expected ErrInvalidConfig, got %v", err)
		}
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/audio/speech" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") == "Bearer bad-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("invalid key"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("FAKE-MP3-BYTES"))
	}))
	defer srv.Close()

	t.Setenv("OPENAI_BASE_URL", srv.URL)

	t.Run("generate_audio_success_video_error_and_poll", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "test-key")
		gen, err := NewOpenAITTSGenerator()
		if err != nil {
			t.Fatalf("NewOpenAITTSGenerator: %v", err)
		}
		gen.baseURL = srv.URL
		url, err := gen.GenerateAudio(ctx, AudioRequest{Prompt: "hello world"})
		if err != nil {
			t.Fatalf("GenerateAudio failed: %v", err)
		}
		if !strings.HasPrefix(url, "file://") {
			t.Fatalf("expected file:// URL, got %q", url)
		}
		localPath := strings.TrimPrefix(url, "file://")
		t.Cleanup(func() { _ = fileutil.Remove(localPath) })
		raw, err := fileutil.ReadFile(localPath)
		if err != nil || string(raw) != "FAKE-MP3-BYTES" {
			t.Fatalf("unexpected mp3 content: err=%v data=%q", err, string(raw))
		}

		if _, err := gen.GenerateVideo(ctx, VideoRequest{Prompt: "x"}); err == nil {
			t.Fatal("expected GenerateVideo unsupported error")
		}
		polled, err := gen.PollStatus(ctx, url)
		if err != nil || polled != url {
			t.Fatalf("expected PollStatus to echo jobID, got %q err=%v", polled, err)
		}
	})

	t.Run("generate_audio_http_401_returns_generation_failed", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "bad-key")
		gen, err := NewOpenAITTSGenerator()
		if err != nil {
			t.Fatalf("NewOpenAITTSGenerator: %v", err)
		}
		gen.baseURL = srv.URL
		if _, err := gen.GenerateAudio(ctx, AudioRequest{Prompt: "fail"}); err == nil {
			t.Fatal("expected GenerateAudio error on 401")
		}
	})
}

func installFakeFFmpegFilterComplex(t *testing.T, failFilterComplex bool) {
	t.Helper()
	binDir := t.TempDir()
	script := "#!/bin/sh\n"
	if failFilterComplex {
		script += `for arg in "$@"; do if [ "$arg" = "-filter_complex" ]; then echo "filter_complex disabled" >&2; exit 1; fi; done` + "\n"
	}
	script += `last=""; for arg in "$@"; do last="$arg"; done; mkdir -p "$(dirname "$last")"; echo "fake-mp4" > "$last"; exit 0` + "\n"
	ffmpegPath := filepath.Join(binDir, "ffmpeg")
	if err := fileutil.WriteFile(ffmpegPath, []byte(script), paths.FilePerm755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestApplyAdvancedCompositing_PathsAndFallbacks(t *testing.T) {
	ctx := context.Background()

	if _, err := ApplyAdvancedCompositing(ctx, nil, "", t.TempDir()); err == nil {
		t.Fatal("expected error for empty videoFiles")
	}

	if _, err := ApplyAdvancedCompositing(ctx, []string{"v1.mp4"}, "", filepath.Join(t.TempDir(), "no-such-dir")); err == nil {
		t.Fatal("expected error when outDir does not exist")
	}

	t.Run("happy_path_with_audio", func(t *testing.T) {
		installFakeFFmpegFilterComplex(t, false)
		outDir := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(outDir, "video")); err != nil {
			t.Fatal(err)
		}
		v1 := filepath.Join(outDir, "clip1.mp4")
		audio := filepath.Join(outDir, "track.mp3")
		if err := fileutil.WriteFile(v1, []byte("clip"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(audio, []byte("mp3"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		out, err := ApplyAdvancedCompositing(ctx, []string{v1}, audio, outDir)
		if err != nil {
			t.Fatalf("ApplyAdvancedCompositing with audio failed: %v", err)
		}
		if !strings.HasSuffix(out, "animatic_v4.mp4") {
			t.Fatalf("unexpected output path: %q", out)
		}
	})

	t.Run("fallback_composite_and_fallback_audio_merge", func(t *testing.T) {
		installFakeFFmpegFilterComplex(t, true)
		outDir := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(outDir, "video")); err != nil {
			t.Fatal(err)
		}
		v1 := filepath.Join(outDir, "clip1.mp4")
		audio := filepath.Join(outDir, "track.mp3")
		if err := fileutil.WriteFile(v1, []byte("clip"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(audio, []byte("mp3"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		if _, err := ApplyAdvancedCompositing(ctx, []string{v1}, audio, outDir); err != nil {
			t.Fatalf("ApplyAdvancedCompositing fallback failed: %v", err)
		}
	})

	t.Run("without_audio_renames_composited_video", func(t *testing.T) {
		installFakeFFmpegFilterComplex(t, false)
		outDir := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(outDir, "video")); err != nil {
			t.Fatal(err)
		}
		v1 := filepath.Join(outDir, "clip1.mp4")
		if err := fileutil.WriteFile(v1, []byte("clip"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		out, err := ApplyAdvancedCompositing(ctx, []string{v1}, filepath.Join(outDir, "missing.mp3"), outDir)
		if err != nil {
			t.Fatalf("ApplyAdvancedCompositing without audio failed: %v", err)
		}
		if _, statErr := fileutil.Stat(out); statErr != nil {
			t.Fatalf("expected renamed animatic at %s: %v", out, statErr)
		}
	})
}

func TestParseVisualPlanAndDownloadAsset(t *testing.T) {
	if _, err := ParseVisualPlan(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("expected error for missing visual plan")
	}

	badYAML := filepath.Join(t.TempDir(), "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":::bad"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseVisualPlan(badYAML); err == nil {
		t.Fatal("expected unmarshal error for bad yaml")
	}

	goodYAML := filepath.Join(t.TempDir(), "plan.yaml")
	if err := fileutil.WriteFile(goodYAML, []byte("title: Demo\nscenes:\n  - scene-1\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	plan, err := ParseVisualPlan(goodYAML)
	if err != nil || plan["title"] != "Demo" {
		t.Fatalf("unexpected plan: %#v err=%v", plan, err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			_, _ = w.Write([]byte("asset-bytes"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "nested", "asset.bin")
	if err := DownloadAsset(srv.URL+"/ok", dest); err != nil {
		t.Fatalf("DownloadAsset failed: %v", err)
	}
	if raw, err := fileutil.ReadFile(dest); err != nil || string(raw) != "asset-bytes" {
		t.Fatalf("unexpected downloaded asset: err=%v raw=%q", err, string(raw))
	}
	if err := DownloadAsset(srv.URL+"/missing", filepath.Join(t.TempDir(), "404.bin")); err == nil {
		t.Fatal("expected error on 404 DownloadAsset")
	}
}
