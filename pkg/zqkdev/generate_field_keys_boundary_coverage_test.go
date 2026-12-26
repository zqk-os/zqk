package zqkdev

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestGenerateFieldKeys_UnresolvableSpecsDirReturnsError(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(func() {
		fileutil.ResetGetwdCache()
		validation.ResetGlobalPathsConfig()
	})
	t.Setenv("ZQK_PROJECT_ROOT", tmp)
	t.Setenv("ZQK_TEST_ROOT", tmp)
	t.Chdir(tmp)
	fileutil.ResetGetwdCache()
	validation.ResetGlobalPathsConfig()

	cmd := NewGenerateFieldKeysCmd()
	err := cmd.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not resolve object_specs directory via paths config")
}

func TestGenerateFieldKeys_RemovedCwdOutputResolutionErrors(t *testing.T) {
	originalWD, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(originalWD); chErr != nil {
			t.Errorf("restore working directory %s: %v", originalWD, chErr)
		}
		fileutil.ResetGetwdCache()
		validation.ResetGlobalPathsConfig()
	})

	root := t.TempDir()
	specsDir := filepath.Join(root, "specs")
	ephemeral := filepath.Join(root, "ephemeral-cwd")
	require.NoError(t, fileutil.MkdirAll(specsDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(ephemeral, paths.DirPerm755))

	t.Setenv("PWD", "")
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	require.NoError(t, fileutil.Chdir(ephemeral))
	require.NoError(t, fileutil.Chmod(ephemeral, 0o000))
	require.NoError(t, fileutil.Remove(ephemeral))
	fileutil.ResetGetwdCache()

	_, wdErr := fileutil.Getwd()
	require.Error(t, wdErr)

	// Default (empty) --output falls back to filepath.Abs, which fails when cwd is gone.
	cmdDefault := NewGenerateFieldKeysCmd()
	cli.SetContext(cmdDefault, &cli.Context{Context: &clicontext.Context{ProjectRoot: ""}})
	cmdDefault.SetArgs([]string{"--specs-dir", specsDir})
	errDefault := cmdDefault.ExecuteContext(context.Background())
	require.Error(t, errDefault)
	assert.Contains(t, errDefault.Error(), "resolve output path")

	// Relative --output falls back to fileutil.Getwd(), which fails when cwd is gone.
	cmdRel := NewGenerateFieldKeysCmd()
	cli.SetContext(cmdRel, &cli.Context{Context: &clicontext.Context{ProjectRoot: ""}})
	cmdRel.SetArgs([]string{"--specs-dir", specsDir, "--output", "relative_field_keys.go"})
	errRel := cmdRel.ExecuteContext(context.Background())
	require.Error(t, errRel)
	assert.Contains(t, errRel.Error(), "getwd")
}
