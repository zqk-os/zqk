package traversal_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestQueryHash_PortablePrefix(t *testing.T) {
	h := traversal.QueryHash("MATCH (b:backlog_item) RETURN b.id;")
	require.True(t, strings.HasPrefix(h, "sha256:"))
	require.Greater(t, len(h), len("sha256:")+16)
}

func TestWritePortableFrame_MatchesSpecShape(t *testing.T) {
	var buf bytes.Buffer
	err := traversal.WritePortableFrame(&buf, traversal.StreamFrame{
		Type: traversal.FrameTypeHeader,
		Header: &traversal.HeaderFrame{
			QueryHash: "sha256:abc",
			Columns:   []string{"id", "title"},
			Types:     map[string]string{"id": "string", "title": "string"},
		},
	})
	require.NoError(t, err)

	var frame map[string]any
	require.NoError(t, json.Unmarshal(buf.Bytes(), &frame))
	require.Equal(t, "header", frame["frame_type"])
	require.Equal(t, "sha256:abc", frame["query_hash"])
	require.NotContains(t, frame, "header")
	require.NotContains(t, frame, "type")
}

func TestStreamRecordsToWriter_PortableRoundTrip(t *testing.T) {
	records := []map[string]any{
		{"id": "A"},
		{"id": "B"},
		{"id": "C"},
	}
	header := traversal.HeaderFrame{
		QueryHash: traversal.QueryHash("q"),
		Columns:   []string{"id"},
		Types:     traversal.InferColumnTypes([]string{"id"}),
	}

	var buf bytes.Buffer
	require.NoError(t, traversal.StreamRecordsToWriter(context.Background(), &buf, header, records, 2, 2))

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 4)

	ch := make(chan traversal.StreamFrame, len(lines))
	for _, line := range lines {
		var pf traversal.PortableFrame
		require.NoError(t, json.Unmarshal([]byte(line), &pf))
		frame, err := traversal.PortableFrameToStream(pf)
		require.NoError(t, err)
		ch <- frame
	}
	close(ch)

	res, err := traversal.NewStreamConsumer().Consume(context.Background(), ch)
	require.NoError(t, err)
	require.True(t, res.Finalized)
	require.Equal(t, 3, res.TotalRecords)
	require.Equal(t, traversal.ComputeChecksum(records), res.Checksum)
}
