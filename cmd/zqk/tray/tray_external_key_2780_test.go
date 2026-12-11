package tray

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestTraySign_ExternalKeyAndHelp_GH2780(t *testing.T) {
	// 1. Help mentions external key support (--key and ZQK_TRAY_SIGNING_KEY)
	cmd := NewTrayCmd()
	var helpBuf bytes.Buffer
	cmd.SetOut(&helpBuf)
	cmd.SetErr(&helpBuf)
	cmd.SetArgs([]string{"sign", "--help"})
	require.NoError(t, cmd.Execute())
	helpOut := helpBuf.String()
	assert.Contains(t, helpOut, "--key")
	assert.Contains(t, helpOut, "ZQK_TRAY_SIGNING_KEY")

	// 2. Signing with an external key outside the project root works via --key and ZQK_TRAY_SIGNING_KEY
	projectRoot := t.TempDir()
	externalDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProjectDataDir), paths.DirPerm755))

	trayYAML := "entries:\n  - name: privileged-task\n    args:\n      - object\n      - list\n      - --internal\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(projectRoot, paths.ProjectDataDir, "tray.yaml"), []byte(trayYAML), paths.FilePerm644))

	t.Setenv("ZQK_PROJECT_ROOT", projectRoot)
	extKeyPath := filepath.Join(externalDir, "auditor.priv")

	signCmd := NewTrayCmd()
	var signBuf bytes.Buffer
	signCmd.SetOut(&signBuf)
	signCmd.SetErr(&signBuf)
	signCmd.SetArgs([]string{"sign", "privileged-task", "--key", extKeyPath})
	require.NoError(t, signCmd.Execute(), "tray sign --key failed: %s", signBuf.String())

	// Private key lives outside project root, while public key is mirrored into project keystore for verification
	assert.True(t, fileutil.Exists(extKeyPath), "external private key should exist outside project root")
	assert.False(t, fileutil.Exists(filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.priv")), "private key should not be created inside project root")
	assert.True(t, fileutil.Exists(filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.pub")), "public key should be mirrored into project keystore")

	// 3. Also test ZQK_TRAY_SIGNING_KEY env var
	extKeyPath2 := filepath.Join(externalDir, "env-auditor.priv")
	t.Setenv("ZQK_TRAY_SIGNING_KEY", extKeyPath2)
	signEnvCmd := NewTrayCmd()
	var signEnvBuf bytes.Buffer
	signEnvCmd.SetOut(&signEnvBuf)
	signEnvCmd.SetErr(&signEnvBuf)
	signEnvCmd.SetArgs([]string{"sign", "privileged-task"})
	require.NoError(t, signEnvCmd.Execute(), "tray sign via ZQK_TRAY_SIGNING_KEY failed: %s", signEnvBuf.String())
	assert.True(t, fileutil.Exists(extKeyPath2), "env-configured external private key should be used")
	assert.True(t, strings.Contains(signEnvBuf.String(), extKeyPath2) || fileutil.Exists(extKeyPath2))
}
