package workflow

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestWhatsNext_RefusesNonProjectDirWithoutCreatingZqk(t *testing.T) {
	t.Setenv(zqkenv.ProjectRoot().Key, "")
	t.Setenv(zqkenv.TestRoot().Key, "")

	parent := t.TempDir()
	child := filepath.Join(parent, "one")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(child, paths.ProjectDataDir), 0o755))
	t.Chdir(parent)

	cmd := NewWhatsNextCmd()
	cmd.SetContext(pkgctx.NewSystemContext())
	cli.SetContext(cmd, cli.ContextForProjectRoot("."))

	err := runWhatsNext(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kernel not initialized")
	assert.False(t, fileutil.Exists(filepath.Join(parent, paths.ProjectDataDir)), "whats-next must not create .zqk in non-project dir")
}
