package bundle

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestBundleCmd_Hierarchy(t *testing.T) {
	cmd := NewBundleCmd()
	require.NotNil(t, cmd)
	require.Equal(t, "bundle", cmd.Use)

	subcommands := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		subcommands[sub.Name()] = true
	}
	require.True(t, subcommands["list"], "list subcommand missing")
	require.True(t, subcommands["info"], "info subcommand missing")
	require.True(t, subcommands["add"], "add subcommand missing")
	require.True(t, subcommands["remove"], "remove subcommand missing")

	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"--help"})
	require.NoError(t, cmd.Execute())
	require.Contains(t, buf.String(), "bundle")
}

func TestBundleCLI_Lifecycle(t *testing.T) {
	tmpDir := t.TempDir()

	manifestContent := `schema_version: "1"
name: test-bundle
language: go
version: 1.0.0
description: Test Go Bundle
standards:
  - id: GO-STD-001
    title: Error Handling
    description: Must not use panic
    severity: error
`
	manifestPath := filepath.Join(tmpDir, "bundle.yaml")
	require.NoError(t, fileutil.WriteFile(manifestPath, []byte(manifestContent), paths.FilePerm644))

	// 1. Initial list (empty)
	{
		cmd := newListCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), "No language bundles currently installed")
	}

	// 2. Add bundle
	{
		cmd := newInstallCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		cmd.SetArgs([]string{"--file", manifestPath})
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), "installed successfully")
	}

	// 3. List installed bundle (table)
	{
		cmd := newListCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), "test-bundle")
		require.Contains(t, buf.String(), "1.0.0")
	}

	// 4. List installed bundle (json)
	{
		cmd := newListCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		cmd.SetArgs([]string{"--format", "json"})
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), `"name": "test-bundle"`)
	}

	// 5. Info bundle
	{
		cmd := newInfoCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		cmd.SetArgs([]string{"test-bundle"})
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), `"test-bundle"`)
		require.Contains(t, buf.String(), "GO-STD-001")
	}

	// 6. Remove bundle
	{
		cmd := newRemoveCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		cmd.SetArgs([]string{"test-bundle"})
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), "uninstalled")
	}

	// 7. Verify list is empty again
	{
		cmd := newListCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), "No language bundles currently installed")
	}
}

func TestBundleCLI_YAMLFormatAndErrorPaths(t *testing.T) {
	tmpDir := t.TempDir()

	manifestContent := `schema_version: "1"
name: yaml-bundle
language: rust
version: 2.0.0
description: Test Rust Bundle
standards:
  - id: RS-STD-001
    title: No Unwrap
    description: Prefer explicit error propagation
    severity: warning
`
	manifestPath := filepath.Join(tmpDir, "rust-bundle.yaml")
	require.NoError(t, fileutil.WriteFile(manifestPath, []byte(manifestContent), paths.FilePerm644))

	// Add missing --file fails closed
	{
		cmd := newInstallCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		err := cmd.Execute()
		require.Error(t, err)
		require.Contains(t, err.Error(), "--file flag is required")
	}

	// Add nonexistent manifest file fails closed
	{
		cmd := newInstallCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"--file", filepath.Join(tmpDir, "missing.yaml")})
		err := cmd.Execute()
		require.Error(t, err)
		require.Contains(t, err.Error(), "load manifest")
	}

	// Install valid bundle
	{
		cmd := newInstallCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetArgs([]string{"--file", manifestPath})
		require.NoError(t, cmd.Execute())
	}

	// List YAML format
	{
		cmd := newListCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		cmd.SetArgs([]string{"--format", "yaml"})
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), "name: yaml-bundle")
		require.Contains(t, buf.String(), "language: rust")
	}

	// Info YAML format
	{
		cmd := newInfoCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		buf := new(bytes.Buffer)
		cmd.SetOut(buf)
		cmd.SetArgs([]string{"yaml-bundle", "--format", "yaml"})
		require.NoError(t, cmd.Execute())
		require.Contains(t, buf.String(), "name: yaml-bundle")
		require.Contains(t, buf.String(), "RS-STD-001")
	}

	// Info missing bundle fails closed
	{
		cmd := newInfoCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"does-not-exist"})
		require.Error(t, cmd.Execute())
	}

	// Remove missing bundle fails closed
	{
		cmd := newRemoveCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(tmpDir))
		cmd.SetOut(new(bytes.Buffer))
		cmd.SetErr(new(bytes.Buffer))
		cmd.SetArgs([]string{"does-not-exist"})
		require.Error(t, cmd.Execute())
	}

	// resolveRoot fallback without explicit context still returns non-empty root
	{
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", "")
		t.Chdir(t.TempDir())
		cmd := newListCmd()
		require.Equal(t, ".", resolveRoot(cmd))
	}

	// ListInstalled and Install fail closed when .zqk/bundles is a regular file instead of a directory
	{
		corruptRoot := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(corruptRoot, paths.ProjectDataDir), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(filepath.Join(corruptRoot, paths.ProjectDataDir, "bundles"), []byte("not-a-dir"), paths.FilePerm644))

		listCmd := newListCmd()
		cliapp.SetContext(listCmd, cliapp.ContextForProjectRoot(corruptRoot))
		listCmd.SetOut(new(bytes.Buffer))
		listCmd.SetErr(new(bytes.Buffer))
		require.Error(t, listCmd.Execute())

		installCmd := newInstallCmd()
		cliapp.SetContext(installCmd, cliapp.ContextForProjectRoot(corruptRoot))
		installCmd.SetOut(new(bytes.Buffer))
		installCmd.SetErr(new(bytes.Buffer))
		installCmd.SetArgs([]string{"--file", manifestPath})
		err := installCmd.Execute()
		require.Error(t, err)
		require.Contains(t, err.Error(), "install bundle")
	}
}
