package io

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	iopkg "github.com/zqk-os/zqk/pkg/io"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestIO_Fetch_InvalidTimeoutAndMissingFlags(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	_, err := executeIO(t, proj.Root, "fetch", "https://example.com", "--timeout", "not-a-duration")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --timeout value")

	bareCmd := &cobra.Command{Use: "fetch"}
	flagErr := runFetch(bareCmd, []string{"https://example.com"})
	require.Error(t, flagErr)
	assert.Contains(t, flagErr.Error(), "flag")
}

func TestIO_RenderFetchResult_TruncatedCachedAndFormatNormalization(t *testing.T) {
	res := &iopkg.FetchResult{
		URL:          "https://example.com/spec",
		Domain:       "example.com",
		StatusCode:   200,
		Provenance:   iopkg.ProvenanceExternalWebUntrusted,
		RawHash:      "raw-digest-1",
		CleanHash:    "clean-digest-1",
		CleanContent: "clean body text",
		Truncated:    true,
		Cached:       true,
	}

	var tableBuf bytes.Buffer
	tableCmd := &cobra.Command{}
	tableCmd.SetOut(&tableBuf)
	require.NoError(t, renderFetchResult(tableCmd, res, "table", false, true, false))
	tableOut := tableBuf.String()
	assert.Contains(t, tableOut, "Truncated:  true")
	assert.Contains(t, tableOut, "Cached CAS: true")
	assert.Contains(t, tableOut, "clean body text")

	var jsonBuf bytes.Buffer
	jsonCmd := &cobra.Command{}
	jsonCmd.SetOut(&jsonBuf)
	require.NoError(t, renderFetchResult(jsonCmd, res, "  JSON ", false, false, false))
	var decoded iopkg.FetchResult
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &decoded))
	assert.Equal(t, res.URL, decoded.URL)
	assert.True(t, decoded.Truncated)
	assert.True(t, decoded.Cached)
}
