package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func installFakeFFmpeg(t *testing.T, scriptBody string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub test")
	}
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "ffmpeg")
	if err := fileutil.WriteFile(binPath, []byte(scriptBody), paths.DirPerm755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	return binDir
}

func TestApplyAdvancedCompositing_DeterministicPaths(t *testing.T) {
	ctx := context.Background()

	t.Run("empty video list returns error", func(t *testing.T) {
		if _, err := ApplyAdvancedCompositing(ctx, nil, "", t.TempDir()); err == nil || !strings.Contains(err.Error(), "no videos to composite") {
			t.Fatalf("expected empty videos error, got %v", err)
		}
	})

	t.Run("nonexistent outDir fails concat_list create", func(t *testing.T) {
		missingDir := filepath.Join(t.TempDir(), "does-not-exist")
		if _, err := ApplyAdvancedCompositing(ctx, []string{"clip1.mp4"}, "", missingDir); err == nil {
			t.Fatalf("expected error for missing outDir")
		}
	})

	t.Run("concat failure surfaces wrapped error", func(t *testing.T) {
		t.Setenv("PATH", installFakeFFmpeg(t, "#!/bin/sh\necho 'concat boom' >&2\nexit 1\n"))
		outDir := t.TempDir()
		if _, err := ApplyAdvancedCompositing(ctx, []string{"clip1.mp4"}, "", outDir); err == nil || !strings.Contains(err.Error(), "ffmpeg concat failed") {
			t.Fatalf("expected concat error, got %v", err)
		}
	})

	t.Run("happy path with audio merge", func(t *testing.T) {
		script := "#!/bin/sh\n" +
			"for last; do :; done\n" +
			"printf 'video-bytes' > \"$last\"\n"
		t.Setenv("PATH", installFakeFFmpeg(t, script))
		outDir := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(outDir, "video"), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		audioPath := filepath.Join(outDir, "track.mp3")
		if err := fileutil.WriteFile(audioPath, []byte("mp3"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}

		got, err := ApplyAdvancedCompositing(ctx, []string{"clip1.mp4", "clip2.mp4"}, audioPath, outDir)
		if err != nil {
			t.Fatalf("ApplyAdvancedCompositing failed: %v", err)
		}
		if !strings.HasSuffix(got, filepath.Join("video", "animatic_v4.mp4")) {
			t.Fatalf("unexpected output path: %q", got)
		}
		if _, err := fileutil.Stat(got); err != nil {
			t.Fatalf("expected output video at %q: %v", got, err)
		}
	})

	t.Run("no audio renames composited video into video subdir", func(t *testing.T) {
		script := "#!/bin/sh\n" +
			"for last; do :; done\n" +
			"printf 'composited' > \"$last\"\n"
		t.Setenv("PATH", installFakeFFmpeg(t, script))
		outDir := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(outDir, "video"), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}

		got, err := ApplyAdvancedCompositing(ctx, []string{"clip1.mp4"}, filepath.Join(outDir, "missing.mp3"), outDir)
		if err != nil {
			t.Fatalf("ApplyAdvancedCompositing without audio failed: %v", err)
		}
		if data, err := fileutil.ReadFile(got); err != nil || string(data) != "composited" {
			t.Fatalf("unexpected renamed output: %q err=%v", string(data), err)
		}
	})

	t.Run("logo overlay and amix fallbacks succeed when primary filter_complex fails", func(t *testing.T) {
		script := "#!/bin/sh\n" +
			"for arg in \"$@\"; do\n" +
			"  if [ \"$arg\" = \"-filter_complex\" ]; then\n" +
			"    echo 'filter_complex unsupported' >&2\n" +
			"    exit 1\n" +
			"  fi\n" +
			"done\n" +
			"for last; do :; done\n" +
			"printf 'fallback-ok' > \"$last\"\n"
		t.Setenv("PATH", installFakeFFmpeg(t, script))
		outDir := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(outDir, "video"), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		audioPath := filepath.Join(outDir, "track.mp3")
		if err := fileutil.WriteFile(audioPath, []byte("mp3"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}

		got, err := ApplyAdvancedCompositing(ctx, []string{"clip1.mp4"}, audioPath, outDir)
		if err != nil {
			t.Fatalf("expected fallback path to succeed, got %v", err)
		}
		if data, err := fileutil.ReadFile(got); err != nil || string(data) != "fallback-ok" {
			t.Fatalf("unexpected fallback output: %q err=%v", string(data), err)
		}
	})

	t.Run("composite fallback failure surfaces wrapped error", func(t *testing.T) {
		script := "#!/bin/sh\n" +
			"for arg in \"$@\"; do\n" +
			"  if [ \"$arg\" = \"concat\" ]; then\n" +
			"    for last; do :; done\n" +
			"    printf 'stitched' > \"$last\"\n" +
			"    exit 0\n" +
			"  fi\n" +
			"done\n" +
			"echo 'composite fail' >&2\n" +
			"exit 1\n"
		t.Setenv("PATH", installFakeFFmpeg(t, script))
		outDir := t.TempDir()
		if _, err := ApplyAdvancedCompositing(ctx, []string{"clip1.mp4"}, "", outDir); err == nil || !strings.Contains(err.Error(), "ffmpeg composite fallback failed") {
			t.Fatalf("expected composite fallback failure, got %v", err)
		}
	})

	t.Run("audio merge fallback failure surfaces wrapped error", func(t *testing.T) {
		script := "#!/bin/sh\n" +
			"for arg in \"$@\"; do\n" +
			"  if [ \"$arg\" = \"aac\" ]; then\n" +
			"    echo 'audio merge fail' >&2\n" +
			"    exit 1\n" +
			"  fi\n" +
			"done\n" +
			"for last; do :; done\n" +
			"printf 'step-ok' > \"$last\"\n"
		t.Setenv("PATH", installFakeFFmpeg(t, script))
		outDir := t.TempDir()
		audioPath := filepath.Join(outDir, "track.mp3")
		if err := fileutil.WriteFile(audioPath, []byte("mp3"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if _, err := ApplyAdvancedCompositing(ctx, []string{"clip1.mp4"}, audioPath, outDir); err == nil || !strings.Contains(err.Error(), "ffmpeg fallback merge failed") {
			t.Fatalf("expected fallback merge failure, got %v", err)
		}
	})
}

func TestOpenAITTSGenerator_DeterministicPaths(t *testing.T) {
	ctx := context.Background()

	t.Run("missing API key returns ErrInvalidConfig", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "")
		if _, err := NewOpenAITTSGenerator(); err != ErrInvalidConfig {
			t.Fatalf("expected ErrInvalidConfig, got %v", err)
		}
	})

	t.Run("GenerateAudio success, HTTP error, GenerateVideo unsupported, PollStatus", func(t *testing.T) {
		var statusCode int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/audio/speech" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(statusCode)
			if statusCode == http.StatusOK {
				_, _ = w.Write([]byte("ID3-fake-mp3"))
			} else {
				_, _ = w.Write([]byte("bad request"))
			}
		}))
		defer srv.Close()

		t.Setenv("OPENAI_API_KEY", "test-key")

		gen, err := NewOpenAITTSGenerator()
		if err != nil {
			t.Fatalf("NewOpenAITTSGenerator failed: %v", err)
		}
		gen.baseURL = srv.URL

		statusCode = http.StatusOK
		uri, err := gen.GenerateAudio(ctx, AudioRequest{Prompt: "hello world"})
		if err != nil {
			t.Fatalf("GenerateAudio failed: %v", err)
		}
		if !strings.HasPrefix(uri, "file://") {
			t.Fatalf("expected file:// URI, got %q", uri)
		}
		mp3Path := strings.TrimPrefix(uri, "file://")
		defer func() { _ = fileutil.Remove(mp3Path) }()
		if data, err := fileutil.ReadFile(mp3Path); err != nil || string(data) != "ID3-fake-mp3" {
			t.Fatalf("unexpected MP3 content: %q err=%v", string(data), err)
		}

		statusCode = http.StatusBadRequest
		if _, err := gen.GenerateAudio(ctx, AudioRequest{Prompt: "fail"}); err == nil || !strings.Contains(err.Error(), "API returned 400") {
			t.Fatalf("expected 400 error, got %v", err)
		}

		if _, err := gen.GenerateVideo(ctx, VideoRequest{Prompt: "vid"}); err == nil || !strings.Contains(err.Error(), "does not support video generation") {
			t.Fatalf("expected unsupported video error, got %v", err)
		}

		polled, err := gen.PollStatus(ctx, uri)
		if err != nil || polled != uri {
			t.Fatalf("unexpected PollStatus result: %q err=%v", polled, err)
		}
	})
}

func TestComposer_ParseDownloadAndRenderGuards(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	t.Run("ParseVisualPlan valid, missing file, and invalid YAML", func(t *testing.T) {
		if _, err := ParseVisualPlan(filepath.Join(dir, "missing.yaml")); err == nil || !strings.Contains(err.Error(), "failed to read visual plan") {
			t.Fatalf("expected missing file error, got %v", err)
		}

		badPath := filepath.Join(dir, "bad.yaml")
		if err := fileutil.WriteFile(badPath, []byte("scenes: [\nunclosed"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if _, err := ParseVisualPlan(badPath); err == nil || !strings.Contains(err.Error(), "failed to unmarshal visual plan") {
			t.Fatalf("expected unmarshal error, got %v", err)
		}

		goodPath := filepath.Join(dir, "good.yaml")
		if err := fileutil.WriteFile(goodPath, []byte("scenes:\n  - scene_1\n"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		plan, err := ParseVisualPlan(goodPath)
		if err != nil || plan["scenes"] == nil {
			t.Fatalf("expected valid plan, got plan=%v err=%v", plan, err)
		}
	})

	t.Run("DownloadAsset success, non-200 status, and network error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ok" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("asset-payload"))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		dest := filepath.Join(dir, "nested", "asset.bin")
		if err := DownloadAsset(srv.URL+"/ok", dest); err != nil {
			t.Fatalf("DownloadAsset ok failed: %v", err)
		}
		if data, err := fileutil.ReadFile(dest); err != nil || string(data) != "asset-payload" {
			t.Fatalf("unexpected asset data: %q err=%v", string(data), err)
		}

		if err := DownloadAsset(srv.URL+"/missing", filepath.Join(dir, "fail.bin")); err == nil || !strings.Contains(err.Error(), "bad status downloading asset") {
			t.Fatalf("expected bad status error, got %v", err)
		}

		if err := DownloadAsset("http://127.0.0.1:1/unreachable", filepath.Join(dir, "netfail.bin")); err == nil {
			t.Fatalf("expected network error")
		}
	})

	t.Run("RenderCommercial guard errors", func(t *testing.T) {
		if err := RenderCommercial(ctx, filepath.Join(dir, "nope.yaml"), dir); err == nil || !strings.Contains(err.Error(), "failed to parse visual plan") {
			t.Fatalf("expected parse error, got %v", err)
		}

		noScenes := filepath.Join(dir, "noscenes.yaml")
		if err := fileutil.WriteFile(noScenes, []byte("title: empty\n"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if err := RenderCommercial(ctx, noScenes, dir); err == nil || !strings.Contains(err.Error(), "missing scenes array") {
			t.Fatalf("expected missing scenes error, got %v", err)
		}

		withScenes := filepath.Join(dir, "withscenes.yaml")
		if err := fileutil.WriteFile(withScenes, []byte("scenes:\n  - s1\n"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("MUBERT_API_KEY", "")
		t.Setenv("MUBERT_PAT", "")
		t.Setenv("FAL_KEY", "")
		if err := RenderCommercial(ctx, withScenes, dir); err == nil {
			t.Fatalf("expected generator init error without API keys")
		}
	})
}

func TestFalAndMubert_UnsupportedAndConfigGuards(t *testing.T) {
	ctx := context.Background()

	if _, err := NewFalGenerator("", "", ""); err != ErrInvalidConfig {
		t.Fatalf("expected ErrInvalidConfig for empty FAL key, got %v", err)
	}
	falGen, err := NewFalGenerator("test-fal-key", "http://127.0.0.1:1", "")
	if err != nil {
		t.Fatalf("NewFalGenerator failed: %v", err)
	}
	if _, err := falGen.GenerateAudio(ctx, AudioRequest{Prompt: "audio"}); err == nil {
		t.Fatalf("expected FalGenerator.GenerateAudio unsupported error")
	}

	mub := &MubertGenerator{}
	if _, err := mub.GenerateVideo(ctx, VideoRequest{Prompt: "video"}); err == nil {
		t.Fatalf("expected MubertGenerator.GenerateVideo unsupported error")
	}

	var pollBody string
	mubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(pollBody))
	}))
	defer mubSrv.Close()

	mub.baseURL = mubSrv.URL
	pollBody = `{"data":{"generations":[{"status":"done","url":"https://cdn.example.com/track.mp3"}]}}`
	if asset, err := mub.PollStatus(ctx, "job-1"); err != nil || asset != "https://cdn.example.com/track.mp3" {
		t.Fatalf("expected completed track URL, got %q err=%v", asset, err)
	}

	pollBody = `{"data":{"generations":[{"status":"processing","url":""}]}}`
	if asset, err := mub.PollStatus(ctx, "job-1"); err != nil || asset != "" {
		t.Fatalf("expected empty asset while processing, got %q err=%v", asset, err)
	}

	pollBody = `not-json`
	if _, err := mub.PollStatus(ctx, "job-1"); err == nil {
		t.Fatalf("expected JSON decode error")
	}
}
