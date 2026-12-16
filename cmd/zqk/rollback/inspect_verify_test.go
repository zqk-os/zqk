package rollback

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/rollback"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

func executeCmdSplitOutput(cmd *cobra.Command, args ...string) (string, string, error) {
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.SetOut(&stdoutBuf)
	cmd.SetErr(&stderrBuf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &stdoutBuf))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdoutBuf.String(), stderrBuf.String(), err
}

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

func TestRollbackVerify_FormatsAndSingleAndAll(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: false})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)

	ts := time.Date(2026, 12, 16, 4, 15, 0, 0, time.UTC)
	seedRollbackPointsForCLI(t, proj.Root, []*rollback.RollbackPoint{
		{
			ID:        "rb-cli-verify-001",
			Timestamp: ts,
			ScopeType: rollback.ScopeTypeLifecycle,
			ScopeID:   "priority_plan:PRI-V001:complete",
			ObjectStates: []rollback.ObjectState{
				{Kind: "priority_plan", ID: "PRI-V001", State: map[string]any{"id": "PRI-V001", "status": "in_progress"}},
			},
		},
		{
			ID:        "rb-cli-verify-002",
			Timestamp: ts.Add(time.Minute),
			ScopeType: rollback.ScopeTypeMaintenance,
			ScopeID:   "maint:compact",
			ObjectStates: []rollback.ObjectState{
				{Kind: "backlog_item", ID: "BLI-V002", State: map[string]any{"id": "BLI-V002", "status": "planned"}},
			},
		},
	})

	// Verify all (JSON)
	outJSON, err := executeElevationCmd(NewRollbackCmd(), "verify", "--format", "json")
	require.NoError(t, err)
	var parsedJSON rollback.VerifyReport
	require.NoError(t, json.Unmarshal([]byte(outJSON), &parsedJSON))
	assert.True(t, parsedJSON.Valid)
	assert.Equal(t, 2, parsedJSON.TotalPoints)
	assert.Equal(t, 2, parsedJSON.ValidPoints)
	assert.Equal(t, 0, parsedJSON.InvalidPoints)

	// Verify single point (YAML)
	outYAML, err := executeElevationCmd(NewRollbackCmd(), "verify", "rb-cli-verify-001", "--format", "yaml")
	require.NoError(t, err)
	var parsedYAML rollback.VerifyReport
	require.NoError(t, yaml.Unmarshal([]byte(outYAML), &parsedYAML))
	assert.True(t, parsedYAML.Valid)
	assert.Equal(t, "rb-cli-verify-001", parsedYAML.TargetPointID)
	assert.Equal(t, 1, parsedYAML.TotalPoints)

	// Verify all (Table)
	outTable, err := executeElevationCmd(NewRollbackCmd(), "verify", "--format", "table")
	require.NoError(t, err)
	assert.Contains(t, outTable, "rb-cli-verify-001")
	assert.Contains(t, outTable, "rb-cli-verify-002")
}

func TestRollbackVerify_FailClosedCorruptionAndBoundaries(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: false})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)

	// Traversal ID fails closed
	_, err := executeElevationCmd(NewRollbackCmd(), "verify", "../etc/passwd")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid point id")

	// Too many args fails closed
	_, err = executeElevationCmd(NewRollbackCmd(), "verify", "rb-1", "rb-2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most 1 argument")

	// Unknown point ID fails closed
	_, err = executeElevationCmd(NewRollbackCmd(), "verify", "rb-unknown-404")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// Corrupt JSON line in WAL -> emits structured JSON report AND returns non-zero error
	walDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.WalDir)
	require.NoError(t, fileutil.MkdirAll(walDir, paths.DirPerm755))
	walPath := filepath.Join(walDir, "rollback_points")
	require.NoError(t, fileutil.WriteFile(walPath, []byte("{\"id\":\"rb-corrupt\", truncated\n"), paths.FilePerm600))

	outCorrupt, _, err := executeCmdSplitOutput(NewRollbackCmd(), "verify", "--format", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rollback verification failed")
	var corruptReport rollback.VerifyReport
	require.NoError(t, json.Unmarshal([]byte(outCorrupt), &corruptReport))
	assert.False(t, corruptReport.Valid)
	assert.Equal(t, 1, corruptReport.CorruptLines)
	assert.Equal(t, 1, corruptReport.InvalidPoints)

	// Unreadable store (directory in place of WAL file) fails closed
	require.NoError(t, fileutil.Remove(walPath))
	require.NoError(t, fileutil.MkdirAll(walPath, paths.DirPerm755))
	_, err = executeElevationCmd(NewRollbackCmd(), "verify")
	require.Error(t, err)
}

func TestRollbackVerify_NoProjectRoot(t *testing.T) {
	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	emptyDir := t.TempDir()
	require.NoError(t, fileutil.Chdir(emptyDir))
	t.Cleanup(func() {
		_ = fileutil.Chdir(origDir)
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")

	_, err = executeElevationCmd(NewRollbackCmd(), "verify")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a ZQK project")
}
