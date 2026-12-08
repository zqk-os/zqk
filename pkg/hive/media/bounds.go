package media

import (
	"fmt"
	"io"
)

const (
	// maxMediaErrorBodyBytes caps error response bodies read for logging and diagnostics.
	maxMediaErrorBodyBytes = 64 * 1024
	// maxMediaStatusBodyBytes caps JSON status response payloads.
	maxMediaStatusBodyBytes = 16 * 1024 * 1024
	// maxMediaAudioBodyBytes caps synchronous TTS audio response payloads.
	maxMediaAudioBodyBytes = 64 * 1024 * 1024
)

func readBoundedErrorBody(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, maxMediaErrorBodyBytes))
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
