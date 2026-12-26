package media

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/packs/interface/bldr_v2"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// maxMediaErrorBodyBytes caps error response bodies read for logging and diagnostics.
	maxMediaErrorBodyBytes = 64 * 1024
	// maxMediaStatusBodyBytes caps JSON status response payloads.
	maxMediaStatusBodyBytes = 16 * 1024 * 1024
	// maxMediaAudioBodyBytes caps synchronous TTS audio response payloads.
	maxMediaAudioBodyBytes = 64 * 1024 * 1024

	defaultMediaClientTimeout = 30 * time.Second
	defaultMediaMaxRetries    = 3
	defaultMediaRetryBackoff  = 2 * time.Second
)

var (
	mediaNewSpecBuilder   = specbuilder.NewBuilder
	mediaAbsPath          = filepath.Abs
	mediaCreateConcatFile = func(listPath string) (io.WriteCloser, error) {
		return fileutil.Create(listPath)
	}
)

func readBoundedErrorBody(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, maxMediaErrorBodyBytes))
}

func readMediaErrorBodyString(r io.Reader) string {
	respBytes, err := readBoundedErrorBody(r)
	if err != nil {
		return fmt.Sprintf("failed to read body: %v", err)
	}
	return string(respBytes)
}

func readBoundedPayload(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response body exceeded %d bytes", limit)
	}
	return data, nil
}

func sampleMediaMetric(fields map[string]any) {
	if _, err := metrics.MetricPipelineForProject(nil, "").Sample(fields); err != nil {
		logging.LogSwallowedError(err)
	}
}

func buildMediaSpecClient(name, baseURL string) (specbuilder.APIClient, error) {
	spec := specbuilder.APISpec{
		Name:    name,
		BaseURL: baseURL,
		Timeout: defaultMediaClientTimeout,
		RetryPolicy: specbuilder.RetryPolicy{
			MaxRetries: defaultMediaMaxRetries,
			Backoff:    defaultMediaRetryBackoff,
		},
	}
	client, err := mediaNewSpecBuilder().
		WithSpec(spec).
		WithTelemetry(true).
		WithResiliency(true).
		Build()
	if err != nil {
		return nil, fmt.Errorf("failed to build %s API client: %w", name, err)
	}
	return client, nil
}

func validateMediaPayloadSchema(targetSystem, endpoint string, payload, schema map[string]any) error {
	apiSpec := map[string]any{
		objects.FieldKeyKind:              bldr_v2.NewAPISpecBuilder().GetOntology(),
		bldr_v2.APISpecFieldTargetSystem:  targetSystem,
		bldr_v2.APISpecFieldEndpoint:      endpoint,
		bldr_v2.APISpecFieldMethod:        http.MethodPost,
		bldr_v2.APISpecFieldPayloadSchema: schema,
	}
	specSchema, ok := apiSpec[bldr_v2.APISpecFieldPayloadSchema].(map[string]any)
	if !ok {
		return fmt.Errorf("invalid payload schema for %s", targetSystem)
	}
	for k := range payload {
		if _, exists := specSchema[k]; !exists {
			return fmt.Errorf("payload contains unknown field %s", k)
		}
	}
	return nil
}

func writeConcatListFile(listPath string, videoFiles []string) error {
	listFile, err := mediaCreateConcatFile(listPath)
	if err != nil {
		return err
	}
	for _, vf := range videoFiles {
		abs, absErr := mediaAbsPath(vf)
		if absErr != nil {
			logging.LogSwallowedError(absErr)
			abs = vf
		}
		if _, writeErr := fmt.Fprintf(listFile, "file '%s'\n", abs); writeErr != nil {
			logging.LogSwallowedError(writeErr)
		}
	}
	if closeErr := listFile.Close(); closeErr != nil {
		logging.LogSwallowedError(closeErr)
	}
	return nil
}
