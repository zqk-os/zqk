package wal

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVerifyObjectWALSequences_ThreeFoldProof(t *testing.T) {
	// 1. Negative Adversarial Boundary: empty root errors; missing WAL is healthy & read-only.
	_, err := VerifyObjectWALSequences("")
	require.Error(t, err)

	root := t.TempDir()
	missingReport, err := VerifyObjectWALSequences(root)
	require.NoError(t, err)
	assert.False(t, missingReport.Exists)
	assert.True(t, missingReport.Healthy)
	assert.NoFileExists(t, GetWALPath(root))

	// 2. Operational Dynamic Proof: monotonic sequence numbers report healthy=true.
	walPath := GetWALPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(walPath), paths.DirPerm755))
	cleanWAL := "" +
		`{"op":"create","kind":"goal","id":"G-1","seq":1}` + "\n" +
		`{"op":"update","kind":"goal","id":"G-1","seq":2}` + "\n" +
		`{"op":"delete","kind":"goal","id":"G-1","seq":3}` + "\n"
	require.NoError(t, fileutil.WriteFile(walPath, []byte(cleanWAL), paths.FilePerm644))

	cleanReport, err := VerifyObjectWALSequences(root)
	require.NoError(t, err)
	assert.True(t, cleanReport.Exists)
	assert.True(t, cleanReport.Healthy)
	assert.Equal(t, 3, cleanReport.TotalRecords)
	assert.Equal(t, int64(1), cleanReport.MinSeq)
	assert.Equal(t, int64(3), cleanReport.MaxSeq)
	assert.Empty(t, cleanReport.Anomalies)

	// 3. Negative Adversarial Boundary: duplicate, backward, non-positive, and malformed lines.
	badWAL := "" +
		`{"op":"create","kind":"goal","id":"G-1","seq":1}` + "\n" +
		`{"op":"update","kind":"goal","id":"G-1","seq":5}` + "\n" +
		`{"op":"update","kind":"goal","id":"G-1","seq":3}` + "\n" + // backward (3 < 5)
		`{"op":"update","kind":"goal","id":"G-1","seq":5}` + "\n" + // duplicate (5)
		`{"op":"update","kind":"goal","id":"G-1","seq":0}` + "\n" + // non_positive + backward
		`{not-json` + "\n" // malformed
	require.NoError(t, fileutil.WriteFile(walPath, []byte(badWAL), paths.FilePerm644))

	badReport, err := VerifyObjectWALSequences(root)
	require.NoError(t, err)
	assert.False(t, badReport.Healthy)
	assert.Equal(t, 5, badReport.TotalRecords)
	assert.Equal(t, 1, badReport.DuplicateCount)
	assert.Equal(t, 2, badReport.BackwardCount)
	assert.Equal(t, 1, badReport.NonPositiveCount)
	assert.Equal(t, 1, badReport.MalformedLines)
	assert.Len(t, badReport.Anomalies, 5)
}
