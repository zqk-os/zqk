package media

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

const (
	defaultAudioPrompt   = "Cinematic epic background music, intense and powerful"
	defaultSceneDuration = "5"
	audioPollMaxAttempts = 30
	audioPollInterval    = 5 * time.Second
	videoPollMaxAttempts = 60
	videoPollInterval    = 10 * time.Second
	assetDownloadTimeout = 5 * time.Minute
	digitalAssetKind     = "digital_asset"
)

// ParseVisualPlan reads a YAML/JSON visual_plan object.
func ParseVisualPlan(path string) (map[string]any, error) {
	b, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read visual plan: %w", err)
	}
	var plan map[string]any
	if err := yaml.Unmarshal(b, &plan); err != nil {
		return nil, fmt.Errorf("failed to unmarshal visual plan: %w", err)
	}
	return plan, nil
}

// DownloadAsset downloads a file from the given URL to the destPath.
func DownloadAsset(url, destPath string) error {
	if err := fileutil.EnsureDir(filepath.Dir(destPath)); err != nil {
		return err
	}

	out, err := fileutil.Create(destPath)
	if err != nil {
		return err
	}
	defer out.Close()

	client := &http.Client{Timeout: assetDownloadTimeout}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("bad status downloading asset: %s", resp.Status)
	}

	_, err = io.Copy(out, resp.Body)
	return err
}

type commercialGenerators struct {
	audio MediaGenerator
	video MediaGenerator
	tts   MediaGenerator
}

type sceneInputs struct {
	id        string
	visual    string
	voiceover string
	imageURL  string
}

func parseCommercialScenes(plan map[string]any) ([]any, error) {
	if scenesRaw, ok := plan[objects.FieldKeyScenes].([]any); ok {
		return scenesRaw, nil
	}
	sceneStrs, okStr := plan[objects.FieldKeyScenes].([]string)
	if !okStr {
		return nil, fmt.Errorf("visual_plan is missing scenes array or it is invalid")
	}
	scenesRaw := make([]any, 0, len(sceneStrs))
	for _, s := range sceneStrs {
		scenesRaw = append(scenesRaw, s)
	}
	return scenesRaw, nil
}

func initCommercialGenerators(ctx context.Context, logger *logging.EventLogger) (commercialGenerators, error) {
	audioGen, err := NewMubertGenerator(ctx)
	if err != nil {
		return commercialGenerators{}, fmt.Errorf("failed to init audio generator: %w", err)
	}

	videoGen, err := NewFalGenerator(
		zqkenv.FalAPIKey().Get(),
		config.LLMFalBaseURL().OrDefault(""),
		zqkenv.FalModelPath().Get(),
	)
	if err != nil {
		return commercialGenerators{}, fmt.Errorf("failed to init video generator: %w", err)
	}

	var ttsGen MediaGenerator
	ttsInstance, err := NewOpenAITTSGenerator()
	if err != nil {
		logging.FluentEvent(logger).Error("tts_init_failed", err).Log()
	} else {
		ttsGen = ttsInstance
	}

	return commercialGenerators{
		audio: audioGen,
		video: videoGen,
		tts:   ttsGen,
	}, nil
}

func writeDigitalAssetYAML(logger *logging.EventLogger, id, title, sourceType, lineage, destPath, errEvent string) {
	asset, err := newDigitalAssetBuilder().
		SetID(id).
		SetField(objects.FieldKeyTitle, title).
		SetField(objects.FieldKeySourceType, sourceType).
		SetField(objects.FieldKeyLineage, lineage).
		Build()
	if err != nil {
		logging.LogSwallowedError(err)
		return
	}

	assetBytes, err := yaml.Marshal(asset)
	if err != nil {
		logging.LogSwallowedError(err)
		return
	}

	if writeErr := fileutil.WriteSecureFile(destPath, assetBytes); writeErr != nil {
		if errEvent != "" {
			logging.FluentEvent(logger).Error(errEvent, writeErr).Log()
			return
		}
		logging.LogSwallowedError(writeErr)
	}
}

func generateAndDownloadSoundtrack(ctx context.Context, logger *logging.EventLogger, audioGen MediaGenerator, plan map[string]any, outDir string) string {
	audioPromptStr := defaultAudioPrompt
	if ap := objects.GetString(plan, "audio_prompt"); ap != "" {
		audioPromptStr = ap
	}

	logging.FluentEvent(logger).Info("composer_request_audio").Prompt(audioPromptStr).Log()
	audioTaskID, err := audioGen.GenerateAudio(ctx, AudioRequest{Prompt: audioPromptStr})
	var audioURL string
	if err != nil {
		logging.FluentEvent(logger).Error("composer_audio_failed", err).Log()
	} else {
		for i := 0; i < audioPollMaxAttempts; i++ {
			time.Sleep(audioPollInterval)
			url, pollErr := audioGen.PollStatus(ctx, audioTaskID)
			if pollErr != nil {
				logging.FluentEvent(logger).Error("composer_audio_polling_failed", pollErr).Log()
				break
			}
			if url != "" {
				audioURL = url
				break
			}
		}
	}

	audioDest := filepath.Join(outDir, "soundtrack.mp3")
	if audioURL != "" {
		logging.FluentEvent(logger).Info("composer_audio_downloading").String("url", audioURL).Log()
		if err := DownloadAsset(audioURL, audioDest); err != nil {
			logging.FluentEvent(logger).Error("composer_audio_download_failed", err).Log()
		}
	}
	return audioDest
}

func extractSceneInputs(idx int, sceneRaw any) sceneInputs {
	inputs := sceneInputs{
		id: fmt.Sprintf("scene-%d", idx),
	}
	if sceneMap, ok := sceneRaw.(map[string]any); ok {
		inputs.visual = objects.GetString(sceneMap, "visual")
		inputs.voiceover = objects.GetString(sceneMap, "voiceover")
		inputs.imageURL = objects.GetString(sceneMap, "image_url")
		if inputs.imageURL == "" {
			inputs.imageURL = objects.GetString(sceneMap, "seed_image")
		}
		if id := objects.GetString(sceneMap, objects.FieldKeyID); id != "" {
			inputs.id = id
		}
		return inputs
	}
	if sceneStr, ok := sceneRaw.(string); ok {
		inputs.visual = sceneStr
	}
	return inputs
}

func synthesizeSceneVoiceover(ctx context.Context, logger *logging.EventLogger, idx int, voiceover, outDir string, ttsGen MediaGenerator) (string, string, error) {
	duration := defaultSceneDuration
	if voiceover == "" || ttsGen == nil {
		return "", duration, nil
	}

	logging.FluentEvent(logger).Info("composer_request_tts").Scene(idx + 1).Log()
	ttsURL, ttsErr := ttsGen.GenerateAudio(ctx, AudioRequest{Prompt: voiceover})
	if ttsErr != nil {
		logging.LogSwallowedError(ttsErr)
		ttsURL = ""
	}
	if ttsURL == "" {
		return "", duration, nil
	}

	var ttsDest string
	if strings.HasPrefix(ttsURL, "file://") {
		ttsDest = strings.TrimPrefix(ttsURL, "file://")
	} else {
		ttsDest = filepath.Join(outDir, fmt.Sprintf("scene_%d_vo.mp3", idx+1))
		if err := DownloadAsset(ttsURL, ttsDest); err != nil {
			return "", "", fmt.Errorf("failed to download TTS audio for scene %d: %w", idx+1, err)
		}
	}

	// Dynamic pacing: measure TTS duration with ffprobe
	cmd := execwrap.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", ttsDest)
	if out, probeErr := cmd.Output(); probeErr == nil {
		if durStr := strings.TrimSpace(string(out)); durStr != "" {
			duration = durStr
		}
	}
	return ttsDest, duration, nil
}

func pollAndDownloadSceneVideo(ctx context.Context, logger *logging.EventLogger, idx int, taskID, rawVideoDest string, videoGen MediaGenerator) error {
	var vURL string
	for j := 0; j < videoPollMaxAttempts; j++ {
		time.Sleep(videoPollInterval)
		url, err := videoGen.PollStatus(ctx, taskID)
		if err != nil {
			return fmt.Errorf("failed to poll video for scene %d: %w", idx+1, err)
		}
		if url != "" {
			vURL = url
			break
		}
		logging.FluentEvent(logger).Info("composer_video_rendering").Scene(idx + 1).Log()
	}

	if vURL == "" {
		return fmt.Errorf("timeout waiting for video scene %d", idx+1)
	}
	if err := DownloadAsset(vURL, rawVideoDest); err != nil {
		return fmt.Errorf("failed to download video for scene %d: %w", idx+1, err)
	}
	return nil
}

func renderCommercialScene(ctx context.Context, logger *logging.EventLogger, idx int, sceneRaw any, planID, outDir string, gens commercialGenerators) (string, bool, error) {
	inputs := extractSceneInputs(idx, sceneRaw)
	if inputs.visual == "" {
		return "", false, nil
	}

	if inputs.imageURL != "" {
		writeDigitalAssetYAML(
			logger,
			fmt.Sprintf("digital_asset-seed-%s-%s", planID, inputs.id),
			fmt.Sprintf("Seed Image for %s", inputs.id),
			"external",
			fmt.Sprintf("seed_image_for: %s, scene: %s", planID, inputs.id),
			filepath.Join(outDir, fmt.Sprintf("digital_asset_seed_%d.yaml", idx+1)),
			"",
		)
	}

	ttsDest, duration, err := synthesizeSceneVoiceover(ctx, logger, idx, inputs.voiceover, outDir, gens.tts)
	if err != nil {
		return "", false, err
	}

	logging.FluentEvent(logger).Info("composer_request_video").Scene(idx+1).String("visual", inputs.visual).Log()
	taskID, err := gens.video.GenerateVideo(ctx, VideoRequest{
		Prompt:      inputs.visual,
		ImageURL:    inputs.imageURL,
		AspectRatio: "16:9",
		Duration:    duration,
	})
	if err != nil {
		return "", false, fmt.Errorf("failed to generate video for scene %d: %w", idx+1, err)
	}

	rawVideoDest := filepath.Join(outDir, fmt.Sprintf("scene_%d_raw.mp4", idx+1))
	if err := pollAndDownloadSceneVideo(ctx, logger, idx, taskID, rawVideoDest, gens.video); err != nil {
		return "", false, err
	}

	finalSceneDest := rawVideoDest
	if ttsDest != "" {
		mergedDest := filepath.Join(outDir, fmt.Sprintf("scene_%d.mp4", idx+1))
		// Remove -shortest to avoid truncating video if voiceover is slightly shorter
		mergeCmd := execwrap.CommandContext(ctx, "ffmpeg", "-y", "-i", rawVideoDest, "-i", ttsDest, "-c:v", "copy", "-c:a", "aac", mergedDest)
		if out, mergeErr := mergeCmd.CombinedOutput(); mergeErr != nil {
			logging.FluentEvent(logger).Error("composer_ffmpeg_merge_vo_failed", mergeErr).Output(string(out)).Log()
			return "", false, fmt.Errorf("ffmpeg merge voiceover failed for scene %d: %w", idx+1, mergeErr)
		}
		finalSceneDest = mergedDest
	}

	logging.FluentEvent(logger).Info("composer_video_downloaded").Scene(idx + 1).Dest(finalSceneDest).Log()
	writeDigitalAssetYAML(
		logger,
		fmt.Sprintf("digital_asset-video-%s-%s", planID, inputs.id),
		fmt.Sprintf("Generated Video for %s", inputs.id),
		"ai_generated",
		fmt.Sprintf("generated_from: %s, scene: %s", planID, inputs.id),
		filepath.Join(outDir, fmt.Sprintf("digital_asset_scene_%d.yaml", idx+1)),
		"composer_asset_write_failed",
	)
	return finalSceneDest, true, nil
}

func stitchCommercialVideos(ctx context.Context, logger *logging.EventLogger, videoFiles []string, audioDest, outDir, planID string) error {
	if len(videoFiles) == 0 {
		return fmt.Errorf("no videos generated")
	}

	listPath := filepath.Join(outDir, "concat_list.txt")
	if err := writeConcatListFile(listPath, videoFiles); err != nil {
		return err
	}

	stitchedVideo := filepath.Join(outDir, "stitched_video.mp4")
	ffmpegConcat := execwrap.CommandContext(ctx, "ffmpeg", "-y", "-f", "concat", "-safe", "0", "-i", listPath, "-c", "copy", stitchedVideo)
	if out, err := ffmpegConcat.CombinedOutput(); err != nil {
		logging.FluentEvent(logger).Error("composer_ffmpeg_concat_failed", err).Output(string(out)).Log()
		return fmt.Errorf("ffmpeg concat failed: %w", err)
	}

	finalVideo := filepath.Join(outDir, "final_commercial.mp4")
	if _, err := fileutil.Stat(audioDest); err == nil {
		ffmpegMerge := execwrap.CommandContext(ctx, "ffmpeg", "-y", "-i", stitchedVideo, "-i", audioDest, "-c:v", "copy", "-c:a", "aac", finalVideo)
		if out, mergeErr := ffmpegMerge.CombinedOutput(); mergeErr != nil {
			logging.FluentEvent(logger).Error("composer_ffmpeg_merge_failed", mergeErr).Output(string(out)).Log()
			return fmt.Errorf("ffmpeg merge audio failed: %w", mergeErr)
		}
	} else if err := fileutil.Rename(stitchedVideo, finalVideo); err != nil {
		return err
	}

	writeDigitalAssetYAML(
		logger,
		fmt.Sprintf("digital_asset-commercial-%s", planID),
		"Final Rendered Commercial",
		"ai_generated",
		fmt.Sprintf("stitched_from: %s", planID),
		filepath.Join(outDir, "digital_asset_final.yaml"),
		"composer_final_asset_write_failed",
	)
	logging.FluentEvent(logger).Info("composer_commercial_complete").Dest(finalVideo).Log()
	return nil
}

// RenderCommercial processes the script, fetches assets, and stitches the final video.
func RenderCommercial(ctx context.Context, planPath, outDir string) error {
	logger := logging.GetLoggerFromContext(ctx)
	plan, err := ParseVisualPlan(planPath)
	if err != nil {
		return fmt.Errorf("failed to parse visual plan: %w", err)
	}

	scenesRaw, err := parseCommercialScenes(plan)
	if err != nil {
		return err
	}

	logging.FluentEvent(logger).Info("composer_visual_plan_parsed").Int("sceneCount", len(scenesRaw)).Log()
	sampleMediaMetric(map[string]any{
		objects.FieldKeyKind:   "composer_event",
		"action":               "render_commercial",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
		"sceneCount":           len(scenesRaw),
	})

	gens, err := initCommercialGenerators(ctx, logger)
	if err != nil {
		return err
	}

	audioDest := generateAndDownloadSoundtrack(ctx, logger, gens.audio, plan, outDir)
	planID := objects.GetString(plan, objects.FieldKeyID)

	var videoFiles []string
	for i, sceneRaw := range scenesRaw {
		sceneDest, ok, sceneErr := renderCommercialScene(ctx, logger, i, sceneRaw, planID, outDir, gens)
		if sceneErr != nil {
			return sceneErr
		}
		if ok {
			videoFiles = append(videoFiles, sceneDest)
		}
	}

	if err := stitchCommercialVideos(ctx, logger, videoFiles, audioDest, outDir, planID); err != nil {
		return err
	}

	sampleMediaMetric(map[string]any{
		objects.FieldKeyKind:   "composer_event",
		"action":               "render_commercial",
		objects.FieldKeyStatus: objects.ObjectStatusCompleted,
	})
	return nil
}

func newDigitalAssetBuilder() instance_builders.InstanceBuilder {
	return instance_builders.NewForKind(digitalAssetKind, objects.DefaultSchemaVersion)
}
