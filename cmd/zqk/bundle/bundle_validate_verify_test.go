package bundle

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgbundle "github.com/zqk-os/zqk/pkg/bundle"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const testValidBundleYAML = `schema_version: "2.0.0"
name: "lang-go"
language: "go"
version: "1.3.0"
description: "Go verification pack"
agent_directives:
  - target_role: "software_engineer"
    directive: "Never swallow errors"
    path: ".agents/rules/go.md"
`

func TestBundleCmd_RegistersValidateAndVerify(t *testing.T) {
	cmd := NewBundleCmd()
	names := make(map[string]bool)
	for _, sub := range cmd.Commands() {
		names[sub.Name()] = true
	}
	assert.True(t, names["validate"], "validate subcommand must be registered")
	assert.True(t, names["verify"], "verify subcommand must be registered")
}

func TestBundleCLI_ValidateValidManifestFormatParity(t *testing.T) {
	tmpDir := t.TempDir()
	manifestPath := filepath.Join(tmpDir, "bundle.yaml")
	require.NoError(t, fileutil.WriteFile(manifestPath, []byte(testValidBundleYAML), paths.FilePerm644))

	// Table format
	tableBuf := new(bytes.Buffer)
	tableCmd := newValidateCmd()
	tableCmd.SetOut(tableBuf)
	tableCmd.SetArgs([]string{"--file", manifestPath, "--format", "table"})
	require.NoError(t, tableCmd.Execute())
	assert.Contains(t, tableBuf.String(), "NAME")
	assert.Contains(t, tableBuf.String(), "lang-go")
	assert.Contains(t, tableBuf.String(), "pass")

	// JSON format
	jsonBuf := new(bytes.Buffer)
	jsonCmd := newValidateCmd()
	jsonCmd.SetOut(jsonBuf)
	jsonCmd.SetArgs([]string{"--file", manifestPath, "--format", "json"})
	require.NoError(t, jsonCmd.Execute())

	var jsonReport pkgbundle.ManifestValidationReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &jsonReport))
	assert.True(t, jsonReport.Valid)
	assert.Equal(t, pkgbundle.VerificationStatusPass, jsonReport.Status)
	assert.Equal(t, "lang-go", jsonReport.Name)
	assert.Equal(t, "go", jsonReport.Language)
	assert.Equal(t, "1.3.0", jsonReport.Version)
	assert.Len(t, jsonReport.SHA256, 64)

	// YAML format
	yamlBuf := new(bytes.Buffer)
	yamlCmd := newValidateCmd()
	yamlCmd.SetOut(yamlBuf)
	yamlCmd.SetArgs([]string{"--file", manifestPath, "--format", "yaml"})
	require.NoError(t, yamlCmd.Execute())

	var yamlReport pkgbundle.ManifestValidationReport
	require.NoError(t, yaml.Unmarshal(yamlBuf.Bytes(), &yamlReport))
	assert.Equal(t, jsonReport.SHA256, yamlReport.SHA256)
	assert.Equal(t, jsonReport.Name, yamlReport.Name)
	assert.Equal(t, jsonReport.Status, yamlReport.Status)
}

func TestBundleCLI_ValidateFailClosedBoundaries(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing --file flag
	missingFlagCmd := newValidateCmd()
	missingFlagCmd.SetOut(new(bytes.Buffer))
	missingFlagCmd.SetErr(new(bytes.Buffer))
	err := missingFlagCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--file flag is required")

	// Unsupported --format
	badFormatCmd := newValidateCmd()
	badFormatCmd.SetOut(new(bytes.Buffer))
	badFormatCmd.SetErr(new(bytes.Buffer))
	badFormatCmd.SetArgs([]string{"--file", filepath.Join(tmpDir, "bundle.yaml"), "--format", "xml"})
	err = badFormatCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --format")

	// Path traversal manifest fails closed and still renders structured JSON report
	traversalYAML := `schema_version: "2.0.0"
name: "bad-pack"
language: "go"
version: "1.0.0"
agent_directives:
  - target_role: "all"
    directive: "escape"
    path: "../../etc/passwd"
`
	traversalPath := filepath.Join(tmpDir, "traversal.yaml")
	require.NoError(t, fileutil.WriteFile(traversalPath, []byte(traversalYAML), paths.FilePerm644))

	jsonBuf := new(bytes.Buffer)
	traversalCmd := newValidateCmd()
	traversalCmd.SetOut(jsonBuf)
	traversalCmd.SetErr(new(bytes.Buffer))
	traversalCmd.SetArgs([]string{"--file", traversalPath, "--format", "json"})
	err = traversalCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "path traversal outside workspace disallowed")

	var report pkgbundle.ManifestValidationReport
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &report))
	assert.False(t, report.Valid)
	assert.Equal(t, pkgbundle.VerificationStatusFail, report.Status)
	assert.NotEmpty(t, report.Errors)

	// Table output on malformed YAML also prints error details and fails closed
	corruptPath := filepath.Join(tmpDir, "corrupt.yaml")
	require.NoError(t, fileutil.WriteFile(corruptPath, []byte(":::broken: [\n"), paths.FilePerm644))
	tableBuf := new(bytes.Buffer)
	corruptCmd := newValidateCmd()
	corruptCmd.SetOut(tableBuf)
	corruptCmd.SetErr(new(bytes.Buffer))
	corruptCmd.SetArgs([]string{"--file", corruptPath})
	err = corruptCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, tableBuf.String(), "fail")
	assert.Contains(t, tableBuf.String(), "error:")
}

func TestBundleCLI_VerifyEmptyAndValidWorkspaceFormatParity(t *testing.T) {
	tmpDir := t.TempDir()

	// Empty workspace (table)
	emptyBuf := new(bytes.Buffer)
	emptyCmd := newVerifyCmd()
	cliapp.SetContext(emptyCmd, cliapp.ContextForProjectRoot(tmpDir))
	emptyCmd.SetOut(emptyBuf)
	require.NoError(t, emptyCmd.Execute())
	assert.Contains(t, emptyBuf.String(), "No language bundles currently installed")

	// Install valid bundle
	reg := pkgbundle.NewRegistry(tmpDir)
	require.NoError(t, reg.Install(&pkgbundle.LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "lang-go",
		Language:      "go",
		Version:       "1.3.0",
	}))

	// Table output
	tableBuf := new(bytes.Buffer)
	tableCmd := newVerifyCmd()
	cliapp.SetContext(tableCmd, cliapp.ContextForProjectRoot(tmpDir))
	tableCmd.SetOut(tableBuf)
	require.NoError(t, tableCmd.Execute())
	assert.Contains(t, tableBuf.String(), "lang-go")
	assert.Contains(t, tableBuf.String(), "pass")
	assert.Contains(t, tableBuf.String(), "1 total, 1 valid, 0 failed")

	// JSON output
	jsonBuf := new(bytes.Buffer)
	jsonCmd := newVerifyCmd()
	cliapp.SetContext(jsonCmd, cliapp.ContextForProjectRoot(tmpDir))
	jsonCmd.SetOut(jsonBuf)
	jsonCmd.SetArgs([]string{"--format", "json"})
	require.NoError(t, jsonCmd.Execute())

	var jsonAudit pkgbundle.WorkspaceBundleAudit
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &jsonAudit))
	assert.Equal(t, 1, jsonAudit.Total)
	assert.Equal(t, 1, jsonAudit.Valid)
	assert.Equal(t, 0, jsonAudit.Failed)
	require.Len(t, jsonAudit.Bundles, 1)
	assert.Equal(t, "lang-go", jsonAudit.Bundles[0].Name)

	// YAML output
	yamlBuf := new(bytes.Buffer)
	yamlCmd := newVerifyCmd()
	cliapp.SetContext(yamlCmd, cliapp.ContextForProjectRoot(tmpDir))
	yamlCmd.SetOut(yamlBuf)
	yamlCmd.SetArgs([]string{"--format", "yaml"})
	require.NoError(t, yamlCmd.Execute())

	var yamlAudit pkgbundle.WorkspaceBundleAudit
	require.NoError(t, yaml.Unmarshal(yamlBuf.Bytes(), &yamlAudit))
	assert.Equal(t, jsonAudit.Total, yamlAudit.Total)
	assert.Equal(t, jsonAudit.Bundles[0].SHA256, yamlAudit.Bundles[0].SHA256)
}

func TestBundleCLI_VerifyFailsClosedOnCorruptInstalledPack(t *testing.T) {
	tmpDir := t.TempDir()
	reg := pkgbundle.NewRegistry(tmpDir)
	require.NoError(t, reg.Install(&pkgbundle.LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "good-pack",
		Language:      "go",
		Version:       "1.0.0",
	}))

	// Plant a corrupted bundle pack in .zqk/bundles/corrupt-pack/
	corruptDir := filepath.Join(tmpDir, paths.ProjectDataDir, "bundles", "corrupt-pack")
	require.NoError(t, fileutil.MkdirAll(corruptDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(corruptDir, "bundle.yaml"), []byte(":::broken: [\n"), paths.FilePerm644))

	jsonBuf := new(bytes.Buffer)
	verifyCmd := newVerifyCmd()
	cliapp.SetContext(verifyCmd, cliapp.ContextForProjectRoot(tmpDir))
	verifyCmd.SetOut(jsonBuf)
	verifyCmd.SetErr(new(bytes.Buffer))
	verifyCmd.SetArgs([]string{"--format", "json"})

	err := verifyCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "1 of 2 installed bundle(s) failed")

	var audit pkgbundle.WorkspaceBundleAudit
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &audit))
	assert.Equal(t, 2, audit.Total)
	assert.Equal(t, 1, audit.Valid)
	assert.Equal(t, 1, audit.Failed)

	// Table output on corrupt pack includes failure summary and fails closed
	tableBuf := new(bytes.Buffer)
	tableVerifyCmd := newVerifyCmd()
	cliapp.SetContext(tableVerifyCmd, cliapp.ContextForProjectRoot(tmpDir))
	tableVerifyCmd.SetOut(tableBuf)
	tableVerifyCmd.SetErr(new(bytes.Buffer))
	err = tableVerifyCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, tableBuf.String(), "corrupt-pack")
	assert.Contains(t, tableBuf.String(), "fail")
	assert.Contains(t, tableBuf.String(), "2 total, 1 valid, 1 failed")

	// Helpers handle empty and short digests deterministically
	assert.Equal(t, "-", defaultPlaceholder("  "))
	assert.Equal(t, "-", truncateDigest(""))
	assert.Equal(t, "abc123", truncateDigest("abc123"))

	// Unsupported format fails closed
	badFmtCmd := newVerifyCmd()
	cliapp.SetContext(badFmtCmd, cliapp.ContextForProjectRoot(tmpDir))
	badFmtCmd.SetOut(new(bytes.Buffer))
	badFmtCmd.SetErr(new(bytes.Buffer))
	badFmtCmd.SetArgs([]string{"--format", "csv"})
	require.Error(t, badFmtCmd.Execute())

	// Non-directory .zqk/bundles fails closed
	badRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(badRoot, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir, "bundles"), []byte("file"), paths.FilePerm644))

	ioErrCmd := newVerifyCmd()
	cliapp.SetContext(ioErrCmd, cliapp.ContextForProjectRoot(badRoot))
	ioErrCmd.SetOut(new(bytes.Buffer))
	ioErrCmd.SetErr(new(bytes.Buffer))
	err = ioErrCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "verify installed bundles")
}
