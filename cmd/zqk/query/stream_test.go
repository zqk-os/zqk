package query_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Satisfies CRIT-1797588592340233000-f25f0dc3 / REQ-1797588592340233002-086d70fc:
// zqk query --format stream emits portable header/chunk/trailer envelopes with EOS_FINALIZED.
func TestQueryCmd_StreamFormat_PortableEnvelopes(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{
		"MATCH (b:backlog_item) RETURN b.id, b.title LIMIT 5;",
		"--format", "stream",
	})
	require.NoError(t, cmd.Execute())

	frames := decodePortableNDJSON(t, buf.String())
	require.GreaterOrEqual(t, len(frames), 2, "expect at least header + trailer")

	require.Equal(t, "header", frames[0]["frame_type"])
	require.Contains(t, frames[0]["query_hash"], "sha256:")
	cols, ok := frames[0]["columns"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, cols)

	trailer := frames[len(frames)-1]
	require.Equal(t, "trailer", trailer["frame_type"])
	require.Equal(t, traversal.EOSTokenFinalized, trailer["end_token"])
	require.Contains(t, trailer, "total_records")
	require.Contains(t, trailer, "checksum")
}

func TestQueryCmd_StreamFormat_FromFile(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	queryFile := filepath.Join(tmpDir, "stream.zparql")
	require.NoError(t, fileutil.WriteFile(queryFile, []byte("MATCH (b:backlog_item) RETURN b.id;"), 0644))

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--file", queryFile, "-f", "stream"})
	require.NoError(t, cmd.Execute())

	frames := decodePortableNDJSON(t, buf.String())
	require.Equal(t, "header", frames[0]["frame_type"])
	require.Equal(t, "trailer", frames[len(frames)-1]["frame_type"])
	require.Equal(t, traversal.EOSTokenFinalized, frames[len(frames)-1]["end_token"])
}

func TestStreamQueryResult_RoundTripIntegrity(t *testing.T) {
	ctx := context.Background()
	result := &traversal.QueryResult{
		Headers: []string{"id", "title", "status"},
		Rows: []map[string]any{
			{"id": "BLI-1", "title": "Stream Engine", "status": "planned"},
			{"id": "BLI-2", "title": "Backpressure", "status": "active"},
			{"id": "BLI-3", "title": "EOS Guard", "status": "done"},
		},
		Total: 3,
	}

	var buf bytes.Buffer
	require.NoError(t, query.StreamQueryResult(ctx, &buf, "MATCH (b:backlog_item) RETURN b.id;", result, 2, 2))

	frames := decodePortableNDJSON(t, buf.String())
	require.Len(t, frames, 4) // header + 2 chunks + trailer

	require.Equal(t, "header", frames[0]["frame_type"])
	require.Equal(t, "chunk", frames[1]["frame_type"])
	require.EqualValues(t, 1, frames[1]["sequence"])
	require.Equal(t, "chunk", frames[2]["frame_type"])
	require.EqualValues(t, 2, frames[2]["sequence"])
	require.Equal(t, "trailer", frames[3]["frame_type"])
	require.Equal(t, traversal.EOSTokenFinalized, frames[3]["end_token"])
	require.EqualValues(t, 3, frames[3]["total_records"])

	expectedChecksum := traversal.ComputeChecksum(result.Rows)
	require.Equal(t, expectedChecksum, frames[3]["checksum"])
}

func TestStreamQueryResult_EmptyResultStillFinalizes(t *testing.T) {
	ctx := context.Background()
	result := &traversal.QueryResult{
		Headers: []string{"id"},
		Rows:    nil,
		Total:   0,
	}
	var buf bytes.Buffer
	require.NoError(t, query.StreamQueryResult(ctx, &buf, "MATCH (b:backlog_item) RETURN b.id;", result, 50, 2))

	frames := decodePortableNDJSON(t, buf.String())
	require.Len(t, frames, 2)
	require.Equal(t, "header", frames[0]["frame_type"])
	require.Equal(t, "trailer", frames[1]["frame_type"])
	require.EqualValues(t, 0, frames[1]["total_records"])
	require.Equal(t, traversal.EOSTokenFinalized, frames[1]["end_token"])
}

func TestVerifyPortableStream_FailClosedOnTruncation(t *testing.T) {
	truncated := strings.Join([]string{
		`{"frame_type":"header","query_hash":"sha256:abc","columns":["id"],"types":{"id":"string"}}`,
		`{"frame_type":"chunk","sequence":1,"records":[{"id":"BLI-1"}]}`,
	}, "\n") + "\n"

	err := query.VerifyPortableStream(strings.NewReader(truncated))
	require.Error(t, err)
	require.ErrorIs(t, err, traversal.ErrStreamTruncated)
}

func TestVerifyPortableStream_FailClosedOnChecksumMismatch(t *testing.T) {
	payload := strings.Join([]string{
		`{"frame_type":"header","query_hash":"sha256:abc","columns":["id"],"types":{"id":"string"}}`,
		`{"frame_type":"chunk","sequence":1,"records":[{"id":"BLI-1"}]}`,
		`{"frame_type":"trailer","total_records":1,"checksum":"deadbeef","end_token":"EOS_FINALIZED"}`,
	}, "\n") + "\n"

	err := query.VerifyPortableStream(strings.NewReader(payload))
	require.Error(t, err)
	require.ErrorIs(t, err, traversal.ErrStreamChecksumMismatch)
}

func decodePortableNDJSON(t *testing.T, raw string) []map[string]any {
	t.Helper()
	raw = strings.TrimSpace(raw)
	require.NotEmpty(t, raw)
	lines := strings.Split(raw, "\n")
	frames := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var frame map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &frame), "line=%q", line)
		require.Contains(t, frame, "frame_type")
		frames = append(frames, frame)
	}
	return frames
}
