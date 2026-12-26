package media

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"time"

	"github.com/zqk-os/zqk/packs/interface/bldr_v2"
	"github.com/zqk-os/zqk/pkg/circuitbreaker"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder"
	"github.com/zqk-os/zqk/pkg/specbuilder/api_builders"
)

// FalGenerator implements the MediaGenerator interface for the VEED/Fal.ai API.
type FalGenerator struct {
	apiKey    string
	baseURL   string
	modelPath string
	client    specbuilder.APIClient
	cb        *circuitbreaker.DefaultCircuitBreaker
}

// NewFalGenerator creates a new instance.
func NewFalGenerator(apiKey, baseURL, modelPath string) (*FalGenerator, error) {
	if apiKey == "" {
		return nil, ErrInvalidConfig
	}

	if baseURL == "" {
		baseURL = "https://queue.fal.run"
	}
	if modelPath == "" {
		modelPath = "/fal-ai/minimax-video"
	}

	apiClient, err := buildMediaSpecClient("FAL AI", "https://fal.run")
	if err != nil {
		return nil, err
	}

	return &FalGenerator{
		apiKey:    apiKey,
		baseURL:   baseURL,
		modelPath: modelPath,
		client:    apiClient,
		cb:        circuitbreaker.NewCircuitBreaker(),
	}, nil
}

// GenerateAudio is not natively supported by this specific Fal.ai video endpoint block.
func (v *FalGenerator) GenerateAudio(ctx context.Context, req AudioRequest) (string, error) {
	return "", fmt.Errorf("fal generator does not support audio-only generation in this context")
}

func buildFalVideoPayload(endpoint string, req VideoRequest) ([]byte, error) {
	payload := map[string]any{
		"prompt": req.Prompt,
	}
	if req.ImageURL != "" {
		payload["image_url"] = req.ImageURL
	}
	if req.AspectRatio != "" {
		payload["aspect_ratio"] = req.AspectRatio
	}
	if req.Duration != "" {
		payload["duration"] = req.Duration
	}
	if req.AudioURL != "" {
		payload["audio_url"] = req.AudioURL
	}

	schema := map[string]any{
		"prompt":       "string",
		"image_url":    "string",
		"aspect_ratio": "string",
		"duration":     "string",
		"audio_url":    "string",
	}
	if err := validateMediaPayloadSchema("fal", endpoint, payload, schema); err != nil {
		return nil, err
	}
	return json.Marshal(payload)
}

func decodeFalVideoRequestID(resp *http.Response) (string, error) {
	if resp.StatusCode >= 400 {
		err := fmt.Errorf("API returned %d: %s", resp.StatusCode, readMediaErrorBodyString(resp.Body))
		return "", fmt.Errorf("%w: %v", ErrGenerationFailed, err)
	}

	var result struct {
		RequestID string `json:"request_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode veed/fal response: %v", err)
	}
	if result.RequestID == "" {
		return "", fmt.Errorf("%w: no request_id returned", ErrGenerationFailed)
	}
	return result.RequestID, nil
}

// GenerateVideo creates a new video asset using Fal.ai async queue.
func (v *FalGenerator) GenerateVideo(ctx context.Context, req VideoRequest) (string, error) {
	url := v.baseURL + v.modelPath
	body, err := buildFalVideoPayload(url, req)
	if err != nil {
		return "", err
	}

	logger := logging.GetLoggerFromContext(ctx)
	logging.FluentEvent(logger).Info("fal_generate_video_start").URL(url).Log()

	sampleMediaMetric(map[string]any{
		objects.FieldKeyKind:             "ai_interaction",
		bldr_v2.APISpecFieldTargetSystem: "fal",
		bldr_v2.APISpecFieldEndpoint:     url,
		"action":                         "generate_video",
		objects.FieldKeyStatus:           "started",
	})

	builder := api_builders.NewBuilder().
		SetURL(url).
		SetMethod(http.MethodPost).
		AddHeader("Content-Type", "application/json").
		AddHeader("Authorization", "Key "+v.apiKey).
		SetBody(body).
		SetClient(v.client).
		SetLogger(logger)

	resp, err := v.executeWithResilience(ctx, builder)
	if err != nil {
		logging.FluentEvent(logger).Error("fal_generate_video_failure", err).Log()
		return "", fmt.Errorf("%w: %v", ErrGenerationFailed, err)
	}
	defer resp.Body.Close()

	requestID, err := decodeFalVideoRequestID(resp)
	if err != nil {
		logging.FluentEvent(logger).Error("fal_generate_video_failure", err).Log()
		return "", err
	}

	sampleMediaMetric(map[string]any{
		objects.FieldKeyKind:             "ai_interaction",
		bldr_v2.APISpecFieldTargetSystem: "fal",
		bldr_v2.APISpecFieldEndpoint:     url,
		"action":                         "generate_video",
		objects.FieldKeyStatus:           "success",
		"job_id":                         requestID,
	})

	logging.FluentEvent(logger).Info("fal_generate_video_success").Log()
	return requestID, nil
}

func (v *FalGenerator) executeAuthorizedGet(ctx context.Context, logger *logging.EventLogger, url, failureEvent string) (*http.Response, error) {
	builder := api_builders.NewBuilder().
		SetURL(url).
		SetMethod(http.MethodGet).
		AddHeader("Authorization", "Key "+v.apiKey).
		SetClient(v.client).
		SetLogger(logger)

	resp, err := v.executeWithResilience(ctx, builder)
	if err != nil {
		logging.FluentEvent(logger).Error(failureEvent, err).Log()
		return nil, err
	}
	return resp, nil
}

func (v *FalGenerator) PollStatus(ctx context.Context, jobID string) (string, error) {
	// Fal status endpoint: https://queue.fal.run/fal-ai/luma-dream-machine/requests/{request_id}/status
	modelPath := v.modelPath
	url := v.baseURL + modelPath + "/requests/" + jobID + "/status"

	logger := logging.GetLoggerFromContext(ctx)
	logging.FluentEvent(logger).Info("fal_poll_status_start").URL(url).Log()

	resp, err := v.executeAuthorizedGet(ctx, logger, url, "fal_poll_status_failure")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		err := fmt.Errorf("failed to poll status, got HTTP %d", resp.StatusCode)
		logging.FluentEvent(logger).Error("fal_poll_status_failure", err).Log()
		return "", err
	}

	// To handle Fal's structure cleanly:
	// If it's completed, we hit a different endpoint or extract the URL.
	// For simplicity in the mock, we assume the status payload returns the result if done.
	bodyBytes, err := readBoundedPayload(resp.Body, maxMediaStatusBodyBytes)
	if err != nil {
		logging.FluentEvent(logger).Error("fal_poll_status_read_failure", err).Log()
		return "", fmt.Errorf("failed to read status body: %w", err)
	}

	// A naive check for completion
	var generic map[string]any
	if err := json.Unmarshal(bodyBytes, &generic); err != nil {
		logging.FluentEvent(logger).Error("fal_poll_status_unmarshal_failure", err).JobID(jobID).Log()
		// Ignore the unmarshal error to keep polling
		return "", nil
	}

	if status, ok := generic[objects.FieldKeyStatus].(string); ok {
		if status == "COMPLETED" {
			logging.FluentEvent(logger).Info("fal_poll_status_completed").Log()
			// Actually need to fetch the final result from the result endpoint:
			// GET /requests/{request_id}
			return v.fetchFinalResult(ctx, modelPath, jobID)
		}
		if status == "FAILED" {
			err := fmt.Errorf("video generation failed upstream")
			logging.FluentEvent(logger).Error("fal_poll_status_failure", err).Log()
			return "", err
		}
		// Still processing
		logging.FluentEvent(logger).Info("fal_poll_status_processing").Log()
		return "", nil
	}

	err = fmt.Errorf("unexpected status payload format")
	logging.FluentEvent(logger).Error("fal_poll_status_failure", err).Log()
	return "", err
}

func (v *FalGenerator) fetchFinalResult(ctx context.Context, modelPath, jobID string) (string, error) {
	url := v.baseURL + modelPath + "/requests/" + jobID

	logger := logging.GetLoggerFromContext(ctx)
	logging.FluentEvent(logger).Info("fal_fetch_final_result_start").URL(url).Log()

	resp, err := v.executeAuthorizedGet(ctx, logger, url, "fal_fetch_final_result_failure")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var final struct {
		Video struct {
			URL string `json:"url"`
		} `json:"video"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&final); err != nil {
		logging.FluentEvent(logger).Error("fal_fetch_final_result_failure", err).Log()
		return "", err
	}

	if final.Video.URL != "" {
		logging.FluentEvent(logger).Info("fal_fetch_final_result_success").URL(final.Video.URL).Log()
		return final.Video.URL, nil
	}

	err = fmt.Errorf("video URL not found in final payload")
	logging.FluentEvent(logger).Error("fal_fetch_final_result_failure", err).Log()
	return "", err
}

const falRetryMaxJitterMillis = 1000

func cryptoRetryJitter(maxMillis int64) time.Duration {
	if maxMillis <= 0 {
		return 0
	}
	n, err := cryptorand.Int(cryptorand.Reader, big.NewInt(maxMillis))
	if err != nil {
		logging.LogSwallowedError(err)
		return 0
	}
	return time.Duration(n.Int64()) * time.Millisecond
}

func waitForRetryBackoff(ctx context.Context, backoff time.Duration) error {
	jitter := cryptoRetryJitter(falRetryMaxJitterMillis)
	retryTimer := time.NewTimer(backoff + jitter)
	select {
	case <-ctx.Done():
		if !retryTimer.Stop() {
			select {
			case <-retryTimer.C:
			default:
			}
		}
		return ctx.Err()
	case <-retryTimer.C:
		return nil
	}
}

func (v *FalGenerator) executeWithResilience(ctx context.Context, builder api_builders.APIBuilder) (*http.Response, error) {
	if err := v.cb.AllowRequest(); err != nil {
		return nil, err
	}

	maxRetries := defaultMediaMaxRetries
	backoff := defaultMediaRetryBackoff

	for i := 0; i < maxRetries; i++ {
		resp, err := builder.Build(ctx)
		if err != nil {
			if i == maxRetries-1 {
				v.cb.RecordFailure()
				return nil, err
			}
			if waitErr := waitForRetryBackoff(ctx, backoff); waitErr != nil {
				v.cb.RecordFailure()
				return nil, waitErr
			}
			backoff *= 2
			continue
		}

		if resp.StatusCode >= 500 || resp.StatusCode == 429 {
			if _, readErr := io.Copy(io.Discard, io.LimitReader(resp.Body, maxMediaErrorBodyBytes)); readErr != nil {
				logger := logging.GetLoggerFromContext(ctx)
				logging.FluentEvent(logger).Error("fal_resilience_read_body_error", readErr).Log()
			}
			if closeErr := resp.Body.Close(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
			if i == maxRetries-1 {
				v.cb.RecordFailure()
				return resp, nil
			}
			if waitErr := waitForRetryBackoff(ctx, backoff); waitErr != nil {
				v.cb.RecordFailure()
				return nil, waitErr
			}
			backoff *= 2
			continue
		}

		v.cb.RecordSuccess()
		return resp, nil
	}

	v.cb.RecordFailure()
	return nil, fmt.Errorf("max retries exceeded")
}
