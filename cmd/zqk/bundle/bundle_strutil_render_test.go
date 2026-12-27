package bundle

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	pkgbundle "github.com/zqk-os/zqk/pkg/bundle"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const pinBundleManifest = `schema_version: "1"
name: test-bundle
language: go
version: 1.0.0
description: Test Go Bundle
`

func runBundlePinCmd(t *testing.T, root string, cmd *cobra.Command, args ...string) string {
	t.Helper()
	cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(root))
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetArgs(args)
	require.NoError(t, cmd.Execute())
	return buf.String()
}

func TestBundleRender_ManifestReportTablePinned(t *testing.T) {
	var buf bytes.Buffer
	report := &pkgbundle.ManifestValidationReport{
		Name: "lang-go", Language: "go", Status: "pass",
		SHA256: "0123456789abcdef0123", Errors: []string{"bad field"},
	}
	require.NoError(t, renderManifestValidationReport(&buf, bundleFormatTable, report))
	require.Equal(t, ""+
		"NAME      LANGUAGE   VERSION   STATUS   SHA256\n"+
		"lang-go   go         -         pass     0123456789ab\n"+
		"error: bad field\n", buf.String())
}

func TestBundleRender_WorkspaceAuditTablePinned(t *testing.T) {
	var buf bytes.Buffer
	audit := &pkgbundle.WorkspaceBundleAudit{Total: 2, Valid: 1, Failed: 1, Bundles: []pkgbundle.BundleVerificationResult{
		{Name: "lang-go", Language: "go", Version: "1.3.0", Status: "pass", SHA256: "fedcba9876543210ff"},
		{Status: "fail", Error: "digest mismatch"},
	}}
	require.NoError(t, renderWorkspaceBundleAudit(&buf, bundleFormatTable, audit))
	require.Equal(t, ""+
		"NAME      LANGUAGE   VERSION   STATUS   SHA256         ERROR\n"+
		"lang-go   go         1.3.0     pass     fedcba987654   \n"+
		"-         -          -         fail     -              digest mismatch\n"+
		"\nSummary: 2 total, 1 valid, 1 failed\n", buf.String())
}

func TestBundleRender_LifecycleOutputPinned(t *testing.T) {
	root := t.TempDir()
	manifestPath := filepath.Join(root, "bundle.yaml")
	require.NoError(t, fileutil.WriteFile(manifestPath, []byte(pinBundleManifest), paths.FilePerm644))

	require.Equal(t, "No language bundles currently installed in this workspace.\n", runBundlePinCmd(t, root, newListCmd()))
	require.Equal(t, "✓ Language bundle \"test-bundle\" (go v1.0.0) installed successfully.\n",
		runBundlePinCmd(t, root, newInstallCmd(), "--file", manifestPath))
	require.Equal(t, ""+
		"NAME          LANGUAGE   VERSION   DESCRIPTION\n"+
		"test-bundle   go         1.0.0     Test Go Bundle\n", runBundlePinCmd(t, root, newListCmd()))

	installed, err := pkgbundle.NewRegistry(root).ListInstalled()
	require.NoError(t, err)
	listJSON, err := json.MarshalIndent(installed, "", "  ")
	require.NoError(t, err)
	require.Equal(t, string(listJSON)+"\n", runBundlePinCmd(t, root, newListCmd(), "--format", "json"))
	listYAML, err := yaml.Marshal(installed)
	require.NoError(t, err)
	require.Equal(t, string(listYAML), runBundlePinCmd(t, root, newListCmd(), "--format", "yaml"))

	one, err := pkgbundle.NewRegistry(root).Get("test-bundle")
	require.NoError(t, err)
	infoJSON, err := json.MarshalIndent(one, "", "  ")
	require.NoError(t, err)
	require.Equal(t, string(infoJSON)+"\n", runBundlePinCmd(t, root, newInfoCmd(), "test-bundle"))
	infoYAML, err := yaml.Marshal(one)
	require.NoError(t, err)
	require.Equal(t, string(infoYAML), runBundlePinCmd(t, root, newInfoCmd(), "test-bundle", "--format", "yaml"))

	require.Equal(t, "✓ Language bundle \"test-bundle\" uninstalled.\n", runBundlePinCmd(t, root, newRemoveCmd(), "test-bundle"))
}
