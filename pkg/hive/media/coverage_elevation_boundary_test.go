// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package media

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zqk-os/zqk/pkg/circuitbreaker"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/api_builders"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type covElevStubMediaGenerator struct {
	audioFn func(ctx context.Context, req AudioRequest) (string, error)
	videoFn func(ctx context.Context, req VideoRequest) (string, error)
	pollFn  func(ctx context.Context, jobID string) (string, error)
}

func (s covElevStubMediaGenerator) GenerateAudio(ctx context.Context, req AudioRequest) (string, error) {
	if s.audioFn != nil {
		return s.audioFn(ctx, req)
	}
	return "", nil
}

func (s covElevStubMediaGenerator) GenerateVideo(ctx context.Context, req VideoRequest) (string, error) {
	if s.videoFn != nil {
		return s.videoFn(ctx, req)
	}
	return "", nil
}

func (s covElevStubMediaGenerator) PollStatus(ctx context.Context, jobID string) (string, error) {
	if s.pollFn != nil {
		return s.pollFn(ctx, jobID)
	}
	return "", nil
}

type covElevErrCloseBody struct {
	data     string
	readDone bool
	closeErr error
}

func (b *covElevErrCloseBody) Read(p []byte) (int, error) {
	if b.readDone {
		return 0, errors.New("read after eof")
	}
	b.readDone = true
	n := copy(p, b.data)
	return n, nil
}

func (b *covElevErrCloseBody) Close() error {
	return b.closeErr
}

func covElevInstallMediaBins(t *testing.T, ffmpegScript, ffprobeScript string) {
	t.Helper()
	binDir := t.TempDir()
	if ffmpegScript != "" {
		if err := fileutil.WriteFile(filepath.Join(binDir, "ffmpeg"), []byte(ffmpegScript), paths.FilePerm755); err != nil {
			t.Fatalf("write ffmpeg stub: %v", err)
		}
	}
	if ffprobeScript != "" {
		if err := fileutil.WriteFile(filepath.Join(binDir, "ffprobe"), []byte(ffprobeScript), paths.FilePerm755); err != nil {
			t.Fatalf("write ffprobe stub: %v", err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCoverageElevation_BoundsAndHelperEdges(t *testing.T) {
	t.Parallel()

	// validateMediaPayloadSchema unknown field rejection.
	err := validateMediaPayloadSchema("fal", "https://example.invalid/v", map[string]any{
		"prompt":        "ok",
		"unknown_field": "bad",
	}, map[string]any{
		"prompt": "string",
	})
	if err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("expected unknown field error, got %v", err)
	}

	// parseCommercialScenes with []string slice branch.
	scenes, err := parseCommercialScenes(map[string]any{
		objects.FieldKeyScenes: []string{"intro", "outro"},
	})
	if err != nil || len(scenes) != 2 || scenes[0] != "intro" || scenes[1] != "outro" {
		t.Fatalf("unexpected []string scenes result: scenes=%v err=%v", scenes, err)
	}

	// cryptoRetryJitter with <= 0 returns 0 immediately.
	if got := cryptoRetryJitter(0); got != 0 {
		t.Fatalf("expected 0 jitter for 0, got %v", got)
	}
	if got := cryptoRetryJitter(-10); got != 0 {
		t.Fatalf("expected 0 jitter for -10, got %v", got)
	}

	// writeDigitalAssetYAML error branches (both with errEvent and with empty errEvent).
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())
	missingParent := filepath.Join(t.TempDir(), "no-such-dir", "asset.yaml")
	writeDigitalAssetYAML(logger, "DA-1", "Title", "external", "lin", missingParent, "custom_err_event")
	writeDigitalAssetYAML(logger, "DA-2", "Title", "external", "lin", missingParent, "")
	writeDigitalAssetYAML(logger, "", "", "", "", missingParent, "")
}

func TestCoverageElevation_FalExecuteWithResilienceCloseError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	gen := &FalGenerator{
		apiKey:    "synthetic-key",
		baseURL:   "http://fal.local",
		modelPath: "/m",
		cb:        circuitbreaker.NewCircuitBreaker(),
		client: mockAPIClient{doFn: func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Body:       &covElevErrCloseBody{data: "err", closeErr: errors.New("close failed")},
			}, nil
		}},
	}
	b := api_builders.NewBuilder().SetURL("http://fal.local/m").SetMethod(http.MethodPost).SetClient(gen.client)
	if _, err := gen.executeWithResilience(ctx, b); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestCoverageElevation_ApplyAdvancedCompositingRenameError(t *testing.T) {
	// Missing outDir/video dir causes Rename failure when no audio is present.
	script := "#!/bin/sh\nfor last; do :; done\nprintf 'ok' > \"$last\"\n"
	covElevInstallMediaBins(t, script, "")

	outDir := t.TempDir()
	_, err := ApplyAdvancedCompositing(context.Background(), []string{"clip1.mp4"}, filepath.Join(outDir, "missing.mp3"), outDir)
	if err == nil {
		t.Fatal("expected Rename error when outDir/video does not exist")
	}
}

func covElevMediaTestEnv(t *testing.T) (context.Context, *logging.EventLogger, string) {
	t.Helper()
	return context.Background(), logging.NewEventLogger(pkgctx.NewSystemContext()), t.TempDir()
}

func TestCoverageElevation_SynthesizeSceneVoiceoverBranches(t *testing.T) {
	ctx, logger, outDir := covElevMediaTestEnv(t)

	// 1. TTS GenerateAudio returns error -> swallowed, returns default duration.
	errTTS := covElevStubMediaGenerator{
		audioFn: func(context.Context, AudioRequest) (string, error) {
			return "", errors.New("tts failed")
		},
	}
	dest, dur, err := synthesizeSceneVoiceover(ctx, logger, 0, "hello", outDir, errTTS)
	if err != nil || dest != "" || dur != defaultSceneDuration {
		t.Fatalf("err TTS: got dest=%q dur=%q err=%v", dest, dur, err)
	}

	// 2. TTS returns HTTP URL that downloads cleanly + ffprobe returns duration.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte("fake-mp3")); err != nil {
			t.Errorf("write fake-mp3: %v", err)
		}
	}))
	defer srv.Close()

	covElevInstallMediaBins(t, "", "#!/bin/sh\nprintf '3.75\\n'\n")
	httpTTS := covElevStubMediaGenerator{
		audioFn: func(context.Context, AudioRequest) (string, error) {
			return srv.URL + "/vo.mp3", nil
		},
	}
	dest, dur, err = synthesizeSceneVoiceover(ctx, logger, 1, "line two", outDir, httpTTS)
	if err != nil || !strings.HasSuffix(dest, "scene_2_vo.mp3") || dur != "3.75" {
		t.Fatalf("http TTS: got dest=%q dur=%q err=%v", dest, dur, err)
	}

	// 3. TTS returns malformed HTTP URL -> DownloadAsset error propagated.
	badURLTTS := covElevStubMediaGenerator{
		audioFn: func(context.Context, AudioRequest) (string, error) {
			return "://bad-url", nil
		},
	}
	if _, _, err := synthesizeSceneVoiceover(ctx, logger, 2, "line three", outDir, badURLTTS); err == nil || !strings.Contains(err.Error(), "download TTS audio") {
		t.Fatalf("expected TTS download error, got %v", err)
	}

	// 4. renderCommercialScene propagates synthesizeSceneVoiceover error immediately.
	if _, _, err := renderCommercialScene(ctx, logger, 0, map[string]any{
		"visual":    "sunrise",
		"voiceover": "narrate",
	}, "plan-1", outDir, commercialGenerators{tts: badURLTTS}); err == nil {
		t.Fatal("expected renderCommercialScene to propagate TTS download error")
	}
}

func TestCoverageElevation_StitchCommercialVideosErrors(t *testing.T) {
	ctx := context.Background()
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())

	// 1. writeConcatListFile fails on nonexistent outDir.
	missingDir := filepath.Join(t.TempDir(), "nope")
	if err := stitchCommercialVideos(ctx, logger, []string{"a.mp4"}, "", missingDir, "p1"); err == nil {
		t.Fatal("expected writeConcatListFile error")
	}

	// 2. ffmpeg concat fails.
	covElevInstallMediaBins(t, "#!/bin/sh\nprintf 'concat err\\n' >&2\nexit 1\n", "")
	if err := stitchCommercialVideos(ctx, logger, []string{"a.mp4"}, "", t.TempDir(), "p1"); err == nil || !strings.Contains(err.Error(), "ffmpeg concat failed") {
		t.Fatalf("expected concat error, got %v", err)
	}

	// 3. ffmpeg audio merge fails when audioDest exists.
	mergeFailScript := "#!/bin/sh\nfor a in \"$@\"; do if [ \"$a\" = \"aac\" ]; then printf 'merge err\\n' >&2; exit 1; fi; done\nfor last; do :; done\nprintf 'vid' > \"$last\"\n"
	covElevInstallMediaBins(t, mergeFailScript, "")
	outDir := t.TempDir()
	audioPath := filepath.Join(outDir, "soundtrack.mp3")
	if err := fileutil.WriteFile(audioPath, []byte("mp3"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if err := stitchCommercialVideos(ctx, logger, []string{"a.mp4"}, audioPath, outDir, "p1"); err == nil || !strings.Contains(err.Error(), "ffmpeg merge audio failed") {
		t.Fatalf("expected merge audio error, got %v", err)
	}

	// 4. Rename fails when audioDest missing and stitched_video.mp4 was not created.
	covElevInstallMediaBins(t, "#!/bin/sh\nexit 0\n", "")
	if err := stitchCommercialVideos(ctx, logger, []string{"a.mp4"}, filepath.Join(outDir, "missing.mp3"), t.TempDir(), "p1"); err == nil {
		t.Fatal("expected Rename error when stitched_video.mp4 is absent")
	}
}

func TestCoverageElevation_RenderSceneAndPollFailureBranches(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	logger := logging.NewEventLogger(pkgctx.NewSystemContext())

	t.Run("soundtrack_poll_error", func(t *testing.T) {
		t.Parallel()
		audioGen := covElevStubMediaGenerator{
			audioFn: func(context.Context, AudioRequest) (string, error) { return "audio-job-1", nil },
			pollFn:  func(context.Context, string) (string, error) { return "", errors.New("poll failed") },
		}
		dest := generateAndDownloadSoundtrack(ctx, logger, audioGen, map[string]any{}, t.TempDir())
		if !strings.HasSuffix(dest, "soundtrack.mp3") {
			t.Fatalf("unexpected soundtrack dest: %q", dest)
		}
	})

	t.Run("soundtrack_download_error", func(t *testing.T) {
		t.Parallel()
		audioGen := covElevStubMediaGenerator{
			audioFn: func(context.Context, AudioRequest) (string, error) { return "audio-job-2", nil },
			pollFn:  func(context.Context, string) (string, error) { return "://bad-audio-url", nil },
		}
		dest := generateAndDownloadSoundtrack(ctx, logger, audioGen, map[string]any{}, t.TempDir())
		if !strings.HasSuffix(dest, "soundtrack.mp3") {
			t.Fatalf("unexpected soundtrack dest: %q", dest)
		}
	})

	t.Run("video_poll_error_via_render_scene", func(t *testing.T) {
		t.Parallel()
		videoGen := covElevStubMediaGenerator{
			videoFn: func(context.Context, VideoRequest) (string, error) { return "vid-job-err", nil },
			pollFn:  func(context.Context, string) (string, error) { return "", errors.New("video poll err") },
		}
		_, _, err := renderCommercialScene(ctx, logger, 0, "dramatic sky", "plan-err", t.TempDir(), commercialGenerators{video: videoGen})
		if err == nil || !strings.Contains(err.Error(), "failed to poll video") {
			t.Fatalf("expected video poll error, got %v", err)
		}
	})

	t.Run("video_poll_pending_then_download_error", func(t *testing.T) {
		t.Parallel()
		var polls atomic.Int32
		videoGen := covElevStubMediaGenerator{
			pollFn: func(context.Context, string) (string, error) {
				if polls.Add(1) == 1 {
					return "", nil
				}
				return "://bad-video-url", nil
			},
		}
		err := pollAndDownloadSceneVideo(ctx, logger, 0, "vid-job-dl", filepath.Join(t.TempDir(), "raw.mp4"), videoGen)
		if err == nil || !strings.Contains(err.Error(), "failed to download video") {
			t.Fatalf("expected video download error, got %v", err)
		}
	})
}

func TestCoverageElevation_RenderSceneVoiceoverFFmpegMergeFail(t *testing.T) {
	ctx, logger, outDir := covElevMediaTestEnv(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte("raw-video-bytes")); err != nil {
			t.Errorf("write raw-video-bytes: %v", err)
		}
	}))
	defer srv.Close()

	voFile := filepath.Join(outDir, "vo.mp3")
	if err := fileutil.WriteFile(voFile, []byte("mp3"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	covElevInstallMediaBins(t, "#!/bin/sh\nprintf 'vo merge boom\\n' >&2\nexit 1\n", "#!/bin/sh\nprintf '4.0\\n'\n")

	gens := commercialGenerators{
		tts: covElevStubMediaGenerator{
			audioFn: func(context.Context, AudioRequest) (string, error) { return "file://" + voFile, nil },
		},
		video: covElevStubMediaGenerator{
			videoFn: func(context.Context, VideoRequest) (string, error) { return "vid-merge-fail", nil },
			pollFn:  func(context.Context, string) (string, error) { return srv.URL + "/raw.mp4", nil },
		},
	}
	_, _, err := renderCommercialScene(ctx, logger, 0, map[string]any{
		"visual":    "city skyline",
		"voiceover": "narration",
	}, "plan-vo-fail", outDir, gens)
	if err == nil || !strings.Contains(err.Error(), "ffmpeg merge voiceover failed") {
		t.Fatalf("expected ffmpeg merge voiceover error, got %v", err)
	}
}
