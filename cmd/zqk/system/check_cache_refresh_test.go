package system

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMaybePersistSystemCheckCache_RefreshesFullScanOnly(t *testing.T) {
	root := t.TempDir()
	cachePath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "system-check.json")

	results := []CheckResult{
		{
			ObjectID:   "BLI-TEST-001",
			ObjectKind: objects.KindBacklogItem,
			Status:     objects.ObjectStatusPlanned,
		},
	}

	// Fast/partial check must NOT overwrite cache.
	fastCmd := &cobra.Command{Use: "check"}
	fastCmd.Flags().Bool("fast", true, "")
	fastCmd.Flags().String("ids-from-file", "", "")
	maybePersistSystemCheckCache(fastCmd, root, results, nil)
	_, err := fileutil.Stat(cachePath)
	assert.Error(t, err, "fast check should not persist full system-check.json cache")

	// Full unfiltered check MUST persist .zqk/logs/system-check.json.
	fullCmd := &cobra.Command{Use: "check"}
	fullCmd.Flags().Bool("fast", false, "")
	fullCmd.Flags().String("ids-from-file", "", "")
	maybePersistSystemCheckCache(fullCmd, root, results, nil)

	data, err := fileutil.ReadFile(cachePath)
	require.NoError(t, err, "full check must write .zqk/logs/system-check.json")

	var parsed struct {
		Summary struct {
			TotalObjects int `json:"total_objects"`
		} `json:"summary"`
	}
	require.NoError(t, json.Unmarshal(data, &parsed))
	assert.Equal(t, 1, parsed.Summary.TotalObjects)
}
