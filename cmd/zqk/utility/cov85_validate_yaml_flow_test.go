package utility

import (
	"bytes"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// newCov85RegisterHashesCmd roots validate-yaml at a temp dir holding a stand-in zqk binary
// that records its argv to the returned file and exits with exitCode.
func newCov85RegisterHashesCmd(t *testing.T, exitCode int) (string, *cobra.Command, *bytes.Buffer, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script stand-in for the zqk binary")
	}
	root := t.TempDir()
	argsFile := filepath.Join(root, "zqk-args.txt")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s ' \"$@\" > %q\nexit %d\n", argsFile, exitCode)
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "zqk"), []byte(script), paths.FilePerm755))
	cmd := NewValidateYAMLCmd()
	initTestCmdContext(t, cmd, root, nil)
	out := &bytes.Buffer{}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(cmd.Context(), out))
	return root, cmd, out, argsFile
}

func readCov85Args(t *testing.T, argsFile string) string {
	t.Helper()
	data, err := fileutil.ReadFile(argsFile)
	require.NoError(t, err)
	return strings.TrimSpace(string(data))
}

func assertCov85NotInvoked(t *testing.T, argsFile string) {
	t.Helper()
	_, err := fileutil.Stat(argsFile)
	assert.True(t, fileutil.IsNotExist(err), "system check must not be invoked")
}

func TestCov85RunValidateYAML_ReportsEachFileAndFailsOnSyntaxErrors(t *testing.T) {
	root := t.TempDir()
	good := writeCov85File(t, filepath.Join(root, "good.yaml"), "title: ok\n")
	nested := writeCov85File(t, filepath.Join(root, "nested", "also.yml"), "items: [1, 2]\n")
	bad := writeCov85File(t, filepath.Join(root, "bad.yaml"), "title: [unclosed\n")

	cmd, out := newOutputCaptureCmd()
	err := runValidateYAML(cmd, []string{root}, true, false, false)
	require.ErrorContains(t, err, "validation failed: 1 file(s) have errors")
	got := out.String()
	assert.Contains(t, got, good+" is valid")
	assert.Contains(t, got, nested+" is valid")
	assert.Contains(t, got, "Validation summary: 2 valid, 1 invalid")
	assert.Contains(t, got, bad+": YAML syntax error")

	quietCmd, quietOut := newOutputCaptureCmd()
	require.NoError(t, runValidateYAML(quietCmd, []string{good}, false, true, false))
	assert.NotContains(t, quietOut.String(), "is valid")
	assert.Contains(t, quietOut.String(), "Validation summary: 1 valid, 0 invalid")
}

func TestCov85RunValidateYAML_RegisterHashesDelegatesToSystemCheck(t *testing.T) {
	root, cmd, out, argsFile := newCov85RegisterHashesCmd(t, 0)
	obj := writeCov85File(t, filepath.Join(root, "items", "BLI-cov85-v.yaml"), "id: BLI-cov85-v\nkind: backlog_item\ntitle: V\n")

	require.NoError(t, runValidateYAML(cmd, []string{obj}, false, false, true))
	assert.Equal(t, "system check BLI-cov85-v --auto-fix --quiet", readCov85Args(t, argsFile))
	assert.Contains(t, out.String(), "Validation summary: 1 valid, 0 invalid, 1 hashes registered")
	assert.Contains(t, out.String(), "All YAML files are valid (1 hashes registered)")
}

func TestCov85RunValidateYAML_RegistrationFailuresOnlyWarn(t *testing.T) {
	root, cmd, out, argsFile := newCov85RegisterHashesCmd(t, 1)
	dir := filepath.Join(root, "items")
	fresh := writeCov85File(t, filepath.Join(dir, "BLI-cov85-fresh.yaml"), "id: BLI-cov85-fresh\nkind: backlog_item\n")
	tampered := writeCov85File(t, filepath.Join(dir, "BLI-cov85-tampered.yaml"), "id: BLI-cov85-tampered\nkind: backlog_item\n")
	seedCov85Hash(t, tampered, strings.Repeat("0", 64))
	list := writeCov85File(t, filepath.Join(dir, "list.yaml"), "- a\n- b\n")

	require.NoError(t, runValidateYAML(cmd, []string{fresh, tampered, list}, false, false, true))
	got := out.String()
	assert.Contains(t, got, "Warning: failed to register hash for "+fresh+": system check failed")
	assert.Contains(t, got, "Warning: failed to register hash for "+tampered+": hash mismatch detected")
	assert.Contains(t, got, "Warning: failed to register hash for "+list+": failed to parse YAML")
	assert.Contains(t, got, "Validation summary: 3 valid, 0 invalid\n")
	assert.Equal(t, "system check BLI-cov85-fresh --auto-fix --quiet", readCov85Args(t, argsFile),
		"only the object with a missing hash may reach system check")

	out.Reset()
	require.NoError(t, runValidateYAML(cmd, []string{fresh}, false, true, true))
	assert.NotContains(t, out.String(), "Warning:")
}

func TestCov85RegisterHashViaSystemCheck_RegistryStateDecidesDelegation(t *testing.T) {
	root, cmd, _, argsFile := newCov85RegisterHashesCmd(t, 0)
	cliCtx := cli.GetContext(cmd)
	require.NotNil(t, cliCtx)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	current := writeCov85File(t, filepath.Join(root, "current", "BLI-cov85-cur.yaml"), "id: BLI-cov85-cur\nkind: backlog_item\n")
	seedCov85Hash(t, current, cov85ContentHash(t, current))
	require.NoError(t, registerHashViaSystemCheck(cliCtx, logger, current, false))
	assertCov85NotInvoked(t, argsFile)

	unreadable := writeCov85File(t, filepath.Join(root, "broken", "BLI-cov85-br.yaml"), "id: BLI-cov85-br\nkind: backlog_item\n")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, "broken", ".backlog_item.hashes"), paths.DirPerm755))
	require.NoError(t, registerHashViaSystemCheck(cliCtx, logger, unreadable, true))
	assert.Equal(t, "system check BLI-cov85-br --auto-fix --quiet", readCov85Args(t, argsFile),
		"an unreadable registry defers the decision to system check")
}
