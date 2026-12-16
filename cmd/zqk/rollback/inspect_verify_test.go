package rollback

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/rollback"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

func seedRollbackPointsForCLI(t *testing.T, projectRoot string, points []*rollback.RollbackPoint) {
	t.Helper()
	store, err := rollback.NewStore(projectRoot)
	require.NoError(t, err)
	for _, p := range points {
		require.NoError(t, store.Append(p))
	}
}

func TestRollbackInspect_FormatsJSONYAMLTable(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: false})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)

	ts := time.Date(2026, 12, 16, 3, 4, 5, 0, time.UTC)
	seedRollbackPointsForCLI(t, proj.Root, []*rollback.RollbackPoint{
		{
			ID:        "rb-cli-inspect-001",
			Timestamp: ts,
			ScopeType: rollback.ScopeTypeLifecycle,
			ScopeID:   "priority_plan:PRI-CLI-001:complete",
			ObjectStates: []rollback.ObjectState{
				{Kind: "priority_plan", ID: "PRI-CLI-001", State: map[string]any{"id": "PRI-CLI-001", "status": "in_progress"}},
				{Kind: "backlog_item", ID: "BLI-CLI-001", State: map[string]any{"id": "BLI-CLI-001", "status": "in_progress"}},
			},
			Metadata: map[string]any{"reason": "pre-release snapshot"},
		},
	})

	// JSON format
	outJSON, err := executeElevationCmd(NewRollbackCmd(), "inspect", "rb-cli-inspect-001", "--format", "json")
	require.NoError(t, err)
	var parsedJSON rollback.InspectReport
	require.NoError(t, json.Unmarshal([]byte(outJSON), &parsedJSON))
	assert.Equal(t, "rb-cli-inspect-001", parsedJSON.ID)
	assert.Equal(t, "pre-release snapshot", parsedJSON.Reason)
	assert.Equal(t, 2, parsedJSON.ObjectCount)
	assert.Equal(t, []string{"PRI-CLI-001", "BLI-CLI-001"}, parsedJSON.AffectedIDs)
	assert.Len(t, parsedJSON.SHA256, 64)

	// YAML format
	outYAML, err := executeElevationCmd(NewRollbackCmd(), "inspect", "rb-cli-inspect-001", "--format", "yaml")
	require.NoError(t, err)
	var parsedYAML rollback.InspectReport
	require.NoError(t, yaml.Unmarshal([]byte(outYAML), &parsedYAML))
	assert.Equal(t, parsedJSON.ID, parsedYAML.ID)
	assert.Equal(t, parsedJSON.SHA256, parsedYAML.SHA256)
	assert.Equal(t, parsedJSON.ObjectCount, parsedYAML.ObjectCount)

	// Table format
	outTable, err := executeElevationCmd(NewRollbackCmd(), "inspect", "rb-cli-inspect-001", "--format", "table")
	require.NoError(t, err)
	assert.Contains(t, outTable, "rb-cli-inspect-001")
	assert.Contains(t, outTable, parsedJSON.SHA256)
}

func TestRollbackInspect_FailClosedBoundaries(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: false})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)

	// Missing argument
	_, err := executeElevationCmd(NewRollbackCmd(), "inspect")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "point id is required")

	// Path traversal argument
	_, err = executeElevationCmd(NewRollbackCmd(), "inspect", "../etc/passwd")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid point id")

	// Unknown point ID
	_, err = executeElevationCmd(NewRollbackCmd(), "inspect", "rb-unknown-999")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// Unreadable store (directory in place of WAL file)
	walPath := filepath.Join(proj.Root, paths.ProjectDataDir, paths.WalDir, "rollback_points")
	require.NoError(t, fileutil.MkdirAll(walPath, paths.DirPerm755))
	_, err = executeElevationCmd(NewRollbackCmd(), "inspect", "rb-any")
	require.Error(t, err)
}

func TestRollbackInspect_NoProjectRoot(t *testing.T) {
	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	emptyDir := t.TempDir()
	require.NoError(t, fileutil.Chdir(emptyDir))
	t.Cleanup(func() {
		_ = fileutil.Chdir(origDir)
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")

	_, err = executeElevationCmd(NewRollbackCmd(), "inspect", "rb-001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a ZQK project")
}
