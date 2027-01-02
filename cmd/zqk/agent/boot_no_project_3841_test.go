package agent

import (
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestBootAndGoCmd_RefuseNonProjectDirWithoutCreatingZqk(t *testing.T) {
	for _, tc := range []struct {
		name      string
		buildCmd  func() *cobra.Command
		setEnvDir bool
	}{
		{name: "agent_boot_unset_env", buildCmd: NewBootCmd, setEnvDir: false},
		{name: "agent_boot_explicit_non_project_env", buildCmd: NewBootCmd, setEnvDir: true},
		{name: "go_unset_env", buildCmd: NewGoCmd, setEnvDir: false},
		{name: "go_explicit_non_project_env", buildCmd: NewGoCmd, setEnvDir: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			child := filepath.Join(parent, "one")
			require.NoError(t, fileutil.MkdirAll(filepath.Join(child, paths.ProjectDataDir), 0o755))
			t.Chdir(parent)

			t.Setenv(zqkenv.TestRoot().Key, "")
			if tc.setEnvDir {
				t.Setenv(zqkenv.ProjectRoot().Key, parent)
			} else {
				t.Setenv(zqkenv.ProjectRoot().Key, "")
			}

			cmd := tc.buildCmd()
			cmd.SetContext(pkgctx.NewSystemContext())
			cli.SetContext(cmd, cli.ContextForProjectRoot("."))

			err := cmd.RunE(cmd, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "kernel not initialized")
			assert.False(t, fileutil.Exists(filepath.Join(parent, paths.ProjectDataDir)), "must not create .zqk in non-project dir")
			assert.True(t, fileutil.Exists(filepath.Join(child, paths.ProjectDataDir)), "child project .zqk must remain intact")
		})
	}
}
