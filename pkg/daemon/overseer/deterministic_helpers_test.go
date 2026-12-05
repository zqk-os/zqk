package overseer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSetBuildVersion_OverrideAndClear(t *testing.T) {
	t.Cleanup(func() {
		SetBuildVersion("")
	})

	SetBuildVersion("  v0.11.8-test  ")
	assert.Equal(t, "v0.11.8-test", BuildVersion())

	SetBuildVersion("")
	assert.NotEqual(t, "v0.11.8-test", BuildVersion())
}

func TestResolveOverseerLabelForRoot(t *testing.T) {
	t.Parallel()

	assert.Equal(t, OverseerLaunchAgentLabel, ResolveOverseerLabelForRoot(""))
	assert.Equal(t, OverseerLaunchAgentLabel, ResolveOverseerLabelForRoot("   \t\n  "))

	tmpDir := t.TempDir()
	absDir, err := filepath.Abs(tmpDir)
	require.NoError(t, err)

	label := ResolveOverseerLabelForRoot(tmpDir)
	assert.Equal(t, OverseerUnitLabel(absDir), label)
	assert.True(t, IsOverseerLabel(label))
}

func TestGenerateSystemdService_ContainsExpectedDirectives(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	exe := filepath.Join(root, "bin", "zqk")

	unit := GenerateSystemdService(root, exe)
	assert.Contains(t, unit, "[Unit]")
	assert.Contains(t, unit, "[Service]")
	assert.Contains(t, unit, "[Install]")
	assert.Contains(t, unit, "WorkingDirectory="+root)
	assert.Contains(t, unit, "ExecStart="+exe+" daemon run")
	assert.Contains(t, unit, "Environment=ZQK_PROJECT_ROOT="+root)
	assert.Contains(t, unit, filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "overseer.stdout.log"))
	assert.Contains(t, unit, filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "overseer.stderr.log"))
}

func TestContainsString(t *testing.T) {
	t.Parallel()

	assert.True(t, containsString([]string{"ambient", "scheduler", "steward"}, "scheduler"))
	assert.False(t, containsString([]string{"ambient", "scheduler"}, "mcp"))
	assert.False(t, containsString(nil, "ambient"))
	assert.False(t, containsString([]string{}, ""))
}

func TestOpenOverseerLogFile_CreatesAndAppends(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	f, err := openOverseerLogFile(root)
	require.NoError(t, err)
	_, err = f.WriteString("line-1\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	f2, err := openOverseerLogFile(root)
	require.NoError(t, err)
	_, err = f2.WriteString("line-2\n")
	require.NoError(t, err)
	require.NoError(t, f2.Close())

	logPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "overseer.log")
	data, err := fileutil.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "line-1\nline-2\n", string(data))
}

func TestOpenOverseerLogFile_FailsWhenLogsParentIsFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	blockingFile := filepath.Join(root, paths.ProjectDataDir)
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("not-a-dir"), paths.FilePerm644))

	f, err := openOverseerLogFile(root)
	assert.Error(t, err)
	assert.Nil(t, f)
}

func TestProcessGroupManager_LeaderAndSubreaperAccessors(t *testing.T) {
	t.Parallel()

	mgr, err := NewProcessGroupManager(false)
	require.NoError(t, err)
	assert.False(t, mgr.IsLeader())
	assert.False(t, mgr.IsSubreaperEnabled())

	mgr.mu.Lock()
	mgr.isLeader = true
	mgr.subreaperSet = true
	mgr.mu.Unlock()

	assert.True(t, mgr.IsLeader())
	assert.True(t, mgr.IsSubreaperEnabled())
	assert.True(t, strings.HasPrefix(OverseerUnitLabel(t.TempDir()), "com."))
}
