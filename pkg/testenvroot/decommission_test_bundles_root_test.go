package testenvroot

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSetup_LayoutOmitsDecommissionedTestBundlesDir(t *testing.T) {
	root, err := Setup(t.TempDir())
	require.NoError(t, err)

	assert.True(t, fileutil.Exists(filepath.Join(root, paths.ProcessDir, "scheduler_jobs")))
	assert.False(t, fileutil.Exists(filepath.Join(root, paths.ProcessDir, "test_bundles")))
}
