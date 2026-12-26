package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
)

const (
	defaultToolPodHTTPTimeout = 30 * time.Second
	maxToolPodDrainBytes      = 64 << 10
)

// FFmpegJobRequest matches the struct in cmd/zqk-ffmpeg-worker.
type FFmpegJobRequest struct {
	JobID        string `json:"job_id"`
	InputS3URL   string `json:"input_s3_url"`
	AudioS3URL   string `json:"audio_s3_url,omitempty"`
	OutputS3URL  string `json:"output_s3_url"`
	WebhookURL   string `json:"webhook_url"`
	VideoFilters string `json:"video_filters,omitempty"`
}

type ToolPodCoordinator interface {
	DispatchFFmpegJob(ctx context.Context, endpoint string, req FFmpegJobRequest) error
}

type HTTPToolPodCoordinator struct {
	Client *http.Client
}

func NewHTTPToolPodCoordinator() *HTTPToolPodCoordinator {
	return &HTTPToolPodCoordinator{
		Client: &http.Client{Timeout: defaultToolPodHTTPTimeout},
	}
}

func (c *HTTPToolPodCoordinator) DispatchFFmpegJob(ctx context.Context, endpoint string, req FFmpegJobRequest) error {
	if c == nil {
		return fmt.Errorf("tool pod coordinator is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		return fmt.Errorf("invalid tool pod endpoint %q: must use http:// or https://", endpoint)
	}

	data, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("failed to marshal job request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/process", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: defaultToolPodHTTPTimeout}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("failed to dispatch job: %w", err)
	}
	defer func() {
		if _, drainErr := io.Copy(io.Discard, io.LimitReader(resp.Body, maxToolPodDrainBytes)); drainErr != nil {
			logging.LogSwallowedError(drainErr)
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	if resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	return nil
}
