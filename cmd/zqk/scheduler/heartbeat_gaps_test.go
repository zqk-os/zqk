package scheduler

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHeartbeatGapsCmd_ThreeFoldProof(t *testing.T) {
	// Static Floor: command is registered on scheduler root with --window and --min-gap.
	schedCmd := NewSchedulerCmd()
	found, _, err := schedCmd.Find([]string{"heartbeat-gaps"})
	require.NoError(t, err)
	assert.Equal(t, "heartbeat-gaps", found.Use)
	require.NotNil(t, found.Flags().Lookup("window"))
	require.NotNil(t, found.Flags().Lookup("min-gap"))

	// Operational Dynamic Proof: JSON output reports gaps > min-gap within window.
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	historyPath := schedulerpkg.GetHeartbeatHistoryFilePath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(historyPath), paths.DirPerm755))

	t1 := time.Now().UTC().Add(-4 * time.Hour).Format(time.RFC3339)
	t2 := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	content := `{"ts":"` + t1 + `","pid":1}` + "\n" + `{"ts":"` + t2 + `","pid":1}` + "\n"
	require.NoError(t, fileutil.WriteFile(historyPath, []byte(content), paths.FilePerm644))

	cmd := NewHeartbeatGapsCmd()
	require.NoError(t, cmd.Flags().Set("format", "json"))
	require.NoError(t, cmd.Flags().Set("window", "14d"))
	require.NoError(t, cmd.Flags().Set("min-gap", "1h"))

	origStdout := os.Stdout
	r, w, pipeErr := os.Pipe()
	require.NoError(t, pipeErr)
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = origStdout })

	runErr := runHeartbeatGaps(cmd, nil)
	require.NoError(t, w.Close())
	os.Stdout = origStdout
	require.NoError(t, runErr)

	rawOut, readErr := io.ReadAll(r)
	require.NoError(t, readErr)

	var report schedulerpkg.HeartbeatGapReport
	require.NoError(t, json.Unmarshal(rawOut, &report))
	assert.True(t, report.Exists)
	assert.True(t, report.HasGapOverThreshold)
	assert.Equal(t, 1, report.GapCount)

	// Negative Adversarial Boundary: invalid duration returns error.
	badCmd := NewHeartbeatGapsCmd()
	require.NoError(t, badCmd.Flags().Set("min-gap", "not-a-duration"))
	require.Error(t, runHeartbeatGaps(badCmd, nil))
}
