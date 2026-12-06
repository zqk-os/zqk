package migration

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestListSpecs_SkipsAppleDoubleSidecars(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	migDir := filepath.Join(datacell.CellCASPrimaryDir(root, "_internal"), MigrationsDirName)
	require.NoError(t, fileutil.MkdirAll(migDir, paths.DirPerm750))

	const validYAML = `
id: mig-real-001
name: Real Migration
description: valid spec
from:
  state: a
to:
  state: b
steps:
  - id: s1
    type: scan_files
    config:
      path: docs
`
	const sidecarYAML = `
id: mig-ghost-001
name: Ghost Sidecar
description: appledouble
from:
  state: a
to:
  state: b
steps:
  - id: s1
    type: scan_files
    config:
      path: docs
`

	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(migDir, "real.yaml"), []byte(validYAML)))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(migDir, "._real.yaml"), []byte(sidecarYAML)))

	specs, err := ListSpecs(root)
	require.NoError(t, err)
	require.Len(t, specs, 1)
	assert.Equal(t, "mig-real-001", specs[0].ID)
}
