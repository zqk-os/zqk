package systemcheckwake

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDefaultConfig_IndependentThresholdPointers(t *testing.T) {
	t.Parallel()

	cfg := DefaultConfig()
	require.NotNil(t, cfg.MinDraftPlane)
	require.NotNil(t, cfg.MinErrorStatus)
	require.NotNil(t, cfg.MinBlocking)
	require.NotNil(t, cfg.MinWarnings)
	require.NotNil(t, cfg.MinInformational)

	*cfg.MinDraftPlane = 42
	assert.Equal(t, 42, *cfg.MinDraftPlane)
	assert.Equal(t, 1, *cfg.MinErrorStatus, "mutating MinDraftPlane must not alias MinErrorStatus")
	assert.Equal(t, 1, *cfg.MinBlocking, "mutating MinDraftPlane must not alias MinBlocking")
	assert.Equal(t, 1, *cfg.MinWarnings, "mutating MinDraftPlane must not alias MinWarnings")
	assert.Equal(t, 1, *cfg.MinInformational, "mutating MinDraftPlane must not alias MinInformational")
}

func TestLoadConfig_BlankRootAndSymlinkRejected(t *testing.T) {
	t.Parallel()

	cfg, err := LoadConfig("")
	require.NoError(t, err)
	assert.Equal(t, SchemaVersion, cfg.SchemaVersion)

	cfg, err = LoadConfig("   ")
	require.NoError(t, err)
	assert.Equal(t, SchemaVersion, cfg.SchemaVersion)

	tmpDir := t.TempDir()
	cfgPath := ConfigPath(tmpDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755))

	outside := filepath.Join(tmpDir, "outside.json")
	require.NoError(t, fileutil.WriteFile(outside, []byte(`{"min_blocking":99}`), paths.FilePerm600))
	require.NoError(t, os.Symlink(outside, cfgPath))

	_, err = LoadConfig(tmpDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-regular")
}

func TestNotify_BlankProjectRootSkipsSafely(t *testing.T) {
	t.Parallel()

	res := Notify(NotifyOpts{
		ProjectRoot: "   ",
		ToAgentID:   "peer-agent-1",
		Summary:     Summary{BlockingIssues: 2},
		Config:      DefaultConfig(),
	})
	assert.True(t, res.Requested)
	assert.True(t, res.Tripped)
	assert.Equal(t, "empty_project_root", res.Skipped)
	assert.Equal(t, "project_root empty", res.Error)
}
