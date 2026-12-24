package media

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/zqk-os/zqk/packs/interface/bldr_v2"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder"
	"github.com/zqk-os/zqk/pkg/specbuilder/api_builders"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// MubertGenerator implements the MediaGenerator interface for the Mubert API.
type MubertGenerator struct {
	companyID   string
	licenseTok  string
	customerID  string
	accessToken string
	baseURL     string
	client      specbuilder.APIClient
	logger      *logging.EventLogger
}

// NewMubertGenerator creates a new instance and authenticates.
func NewMubertGenerator(ctx context.Context) (*MubertGenerator, error) {
	companyID := zqkenv.MubertCompanyID().Get()
	licenseTok := zqkenv.MubertLicToken().Get()

	if companyID == "" || licenseTok == "" {
		return nil, ErrInvalidConfig
	}

	baseURL := config.LLMMubertBaseURL().OrDefault("https://music-api.mubert.com/api/v3")

	apiClient, err := buildMediaSpecClient("Mubert AI", baseURL)
	if err != nil {
		return nil, err
	}

	gen := &MubertGenerator{
		companyID:  companyID,
		licenseTok: licenseTok,
		baseURL:    baseURL,
		client:     apiClient,
		logger:     logging.NewEventLogger(pkgctx.NewSystemContext()),
	}

	authCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if err := gen.authenticate(authCtx); err != nil {
		return nil, fmt.Errorf("mubert auth failed: %w", err)
	}

	return gen, nil
}

func (m *MubertGenerator) authenticate(ctx context.Context) error {
	endpoint := m.baseURL + "/service/customers"
	payload := map[string]any{
		"custom_id": "zqk_marketing_agent",
	}
	if err := validateMediaPayloadSchema("mubert", endpoint, payload, map[string]any{
		"custom_id": "string",
	}); err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	if m.logger != nil {
		logging.FluentEvent(m.logger).Info("Mubert authentication started").Log()
	}

	sampleMediaMetric(map[string]any{
		objects.FieldKeyKind:             "ai_interaction",
		bldr_v2.APISpecFieldTargetSystem: "mubert",
		bldr_v2.APISpecFieldEndpoint:     endpoint,
		"action":                         "authenticate",
		objects.FieldKeyStatus:           "started",
	})

	resp, err := api_builders.NewBuilder().
		SetURL(endpoint).
		SetMethod(http.MethodPost).
		SetBody(body).
		AddHeader("Content-Type", "application/json").
		AddHeader("company-id", m.companyID).
		AddHeader("license-token", m.licenseTok).
		SetClient(m.client).
		SetLogger(m.logger).
		Build(ctx)

	if err != nil {
		if m.logger != nil {
			logging.FluentEvent(m.logger).Error("Mubert authentication failed", err).Log()
		}
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		err := fmt.Errorf("auth error %d: %s", resp.StatusCode, readMediaErrorBodyString(resp.Body))
		if m.logger != nil {
			logging.FluentEvent(m.logger).Error("Mubert authentication failed", err).Log()
		}
		return err
	}

	var result struct {
		Data struct {
			ID     string `json:"id"`
			Access struct {
				Token string `json:"token"`
			} `json:"access"`
		} `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		if m.logger != nil {
			logging.FluentEvent(m.logger).Error("Mubert authentication decode failed", err).Log()
		}
		return err
	}

	m.customerID = result.Data.ID
	m.accessToken = result.Data.Access.Token

	if m.logger != nil {
		logging.FluentEvent(m.logger).Info("Mubert authentication completed").Log()
	}

	sampleMediaMetric(map[string]any{
		objects.FieldKeyKind:             "ai_interaction",
		bldr_v2.APISpecFieldTargetSystem: "mubert",
		bldr_v2.APISpecFieldEndpoint:     endpoint,
		"action":                         "authenticate",
		objects.FieldKeyStatus:           "success",
	})

	return nil
}

func buildMubertTrackPayload(endpoint, prompt string) ([]byte, error) {
	payload := map[string]any{
		"mode":                 "track",
		"duration":             15,
		"bitrate":              128,
		objects.FieldKeyFormat: "mp3",
		"intensity":            "medium",
		"prompt":               prompt,
	}
	schema := map[string]any{
		"mode":                 "string",
		"duration":             "integer",
		"bitrate":              "integer",
		objects.FieldKeyFormat: "string",
		"intensity":            "string",
		"prompt":               "string",
	}
	if err := validateMediaPayloadSchema("mubert", endpoint, payload, schema); err != nil {
		return nil, err
	}
	return json.Marshal(payload)
}

func decodeMubertTrackID(resp *http.Response) (string, error) {
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("%w: API returned %d: %s", ErrGenerationFailed, resp.StatusCode, readMediaErrorBodyString(resp.Body))
	}

	var result struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode mubert response: %v", err)
	}
	if result.Data.ID == "" {
		return "", fmt.Errorf("%w: no track id returned", ErrGenerationFailed)
	}
	return result.Data.ID, nil
}

// GenerateAudio creates a new background track using Mubert's generation API.
func (m *MubertGenerator) GenerateAudio(ctx context.Context, req AudioRequest) (string, error) {
	if m.logger != nil {
		logging.FluentEvent(m.logger).Info("Mubert GenerateAudio task started").Log()
	}

	endpoint := m.baseURL + "/public/tracks"
	body, err := buildMubertTrackPayload(endpoint, req.Prompt)
	if err != nil {
		if m.logger != nil {
			logging.FluentEvent(m.logger).Error("Mubert GenerateAudio task failed", err).Log()
		}
		return "", err
	}

	sampleMediaMetric(map[string]any{
		objects.FieldKeyKind:             "ai_interaction",
		bldr_v2.APISpecFieldTargetSystem: "mubert",
		bldr_v2.APISpecFieldEndpoint:     endpoint,
		"action":                         "generate_audio",
		objects.FieldKeyStatus:           "started",
	})

	resp, err := api_builders.NewBuilder().
		SetURL(endpoint).
		SetMethod(http.MethodPost).
		SetBody(body).
		AddHeader("Content-Type", "application/json").
		AddHeader("customer-id", m.customerID).
		AddHeader("access-token", m.accessToken).
		SetClient(m.client).
		SetLogger(m.logger).
		Build(ctx)

	if err != nil {
		wrappedErr := fmt.Errorf("%w: %v", ErrGenerationFailed, err)
		if m.logger != nil {
			logging.FluentEvent(m.logger).Error("Mubert GenerateAudio task failed", wrappedErr).Log()
		}
		return "", wrappedErr
	}
	defer resp.Body.Close()

	trackID, err := decodeMubertTrackID(resp)
	if err != nil {
		if m.logger != nil {
			logging.FluentEvent(m.logger).Error("Mubert GenerateAudio task failed", err).Log()
		}
		return "", err
	}

	if m.logger != nil {
		logging.FluentEvent(m.logger).Info("Mubert GenerateAudio task completed").JobID(trackID).Log()
	}

	sampleMediaMetric(map[string]any{
		objects.FieldKeyKind:             "ai_interaction",
		bldr_v2.APISpecFieldTargetSystem: "mubert",
		bldr_v2.APISpecFieldEndpoint:     endpoint,
		"action":                         "generate_audio",
		objects.FieldKeyStatus:           "success",
		"job_id":                         trackID,
	})

	return trackID, nil
}

// GenerateVideo is not supported by Mubert.
func (m *MubertGenerator) GenerateVideo(ctx context.Context, req VideoRequest) (string, error) {
	return "", fmt.Errorf("mubert does not support video generation")
}

// PollStatus checks if the Mubert task is complete.
func (m *MubertGenerator) PollStatus(ctx context.Context, jobID string) (string, error) {
	if m.logger != nil {
		logging.FluentEvent(m.logger).Info("Mubert PollStatus task started").JobID(jobID).Log()
	}

	resp, err := api_builders.NewBuilder().
		SetURL(m.baseURL+"/public/tracks/"+jobID).
		SetMethod(http.MethodGet).
		AddHeader("customer-id", m.customerID).
		AddHeader("access-token", m.accessToken).
		SetClient(m.client).
		SetLogger(m.logger).
		Build(ctx)

	if err != nil {
		if m.logger != nil {
			logging.FluentEvent(m.logger).Error("Mubert PollStatus task failed", err).JobID(jobID).Log()
		}
		return "", err
	}
	defer resp.Body.Close()

	var result struct {
		Data struct {
			Generations []struct {
				Status string `json:"status"`
				URL    string `json:"url"`
			} `json:"generations"`
		} `json:"data"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		if m.logger != nil {
			logging.FluentEvent(m.logger).Error("Mubert PollStatus task failed", err).JobID(jobID).Log()
		}
		return "", err
	}

	if len(result.Data.Generations) > 0 {
		gen := result.Data.Generations[0]
		if gen.Status == "done" && gen.URL != "" {
			if m.logger != nil {
				logging.FluentEvent(m.logger).Info("Mubert PollStatus task completed").JobID(jobID).URL(gen.URL).Log()
			}
			return gen.URL, nil
		}
	}

	if m.logger != nil {
		logging.FluentEvent(m.logger).Info("Mubert PollStatus task in progress").JobID(jobID).Log()
	}
	return "", nil
}
