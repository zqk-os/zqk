package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	validYAMLManifestFixture = `schema_version: "2.0.0"
name: "lang-go"
language: "go"
version: "1.2.0"
description: "Go verification standards"
agent_directives:
  - target_role: "software_engineer"
    directive: "Always check returned errors"
    path: ".agents/rules/go.md"
`
	validJSONManifestFixture = `{
  "schema_version": "2.0.0",
  "name": "lang-rust",
  "language": "rust",
  "version": "0.4.0",
  "description": "Rust verification standards"
}`
)

func TestValidateManifestFile_ValidYAMLAndDeterministicSHA256(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "bundle.yaml")
	raw := []byte(validYAMLManifestFixture)
	require.NoError(t, fileutil.WriteFile(yamlPath, raw, paths.FilePerm644))

	expectedSum := sha256.Sum256(raw)
	expectedHex := hex.EncodeToString(expectedSum[:])

	first, err := ValidateManifestFile(yamlPath)
	require.NoError(t, err)
	second, err := ValidateManifestFile(yamlPath)
	require.NoError(t, err)

	assert.True(t, first.Valid)
	assert.Equal(t, VerificationStatusPass, first.Status)
	assert.Equal(t, "lang-go", first.Name)
	assert.Equal(t, "go", first.Language)
	assert.Equal(t, "1.2.0", first.Version)
	assert.Equal(t, expectedHex, first.SHA256)
	assert.Equal(t, first.SHA256, second.SHA256)
	assert.Empty(t, first.Errors)
}

func TestValidateManifestFile_ValidJSON(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "bundle.json")
	require.NoError(t, fileutil.WriteFile(jsonPath, []byte(validJSONManifestFixture), paths.FilePerm644))

	report, err := ValidateManifestFile(jsonPath)
	require.NoError(t, err)
	assert.True(t, report.Valid)
	assert.Equal(t, VerificationStatusPass, report.Status)
	assert.Equal(t, "lang-rust", report.Name)
	assert.Equal(t, "rust", report.Language)
	assert.Equal(t, "0.4.0", report.Version)
	assert.Len(t, report.SHA256, 64)
}

func TestValidateManifestFile_RejectsBlankMissingAndMalformed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	blankReport, err := ValidateManifestFile("   ")
	require.Error(t, err)
	assert.False(t, blankReport.Valid)
	assert.Equal(t, VerificationStatusFail, blankReport.Status)
	assert.NotEmpty(t, blankReport.Errors)

	missingReport, err := ValidateManifestFile(filepath.Join(dir, "does-not-exist.yaml"))
	require.Error(t, err)
	assert.False(t, missingReport.Valid)
	assert.Equal(t, VerificationStatusFail, missingReport.Status)
	assert.NotEmpty(t, missingReport.Errors)

	emptyPath := filepath.Join(dir, "empty.yaml")
	require.NoError(t, fileutil.WriteFile(emptyPath, []byte{}, paths.FilePerm644))
	emptyReport, err := ValidateManifestFile(emptyPath)
	require.Error(t, err)
	assert.False(t, emptyReport.Valid)
	assert.NotEmpty(t, emptyReport.SHA256)

	corruptPath := filepath.Join(dir, "corrupt.yaml")
	require.NoError(t, fileutil.WriteFile(corruptPath, []byte(":::not-valid-yaml:\n\t[\x00"), paths.FilePerm644))
	corruptReport, err := ValidateManifestFile(corruptPath)
	require.Error(t, err)
	assert.False(t, corruptReport.Valid)
	assert.Equal(t, VerificationStatusFail, corruptReport.Status)
	assert.NotEmpty(t, corruptReport.SHA256)
}

func TestValidateManifestFile_CollectsSchemaTraversalAndDependencyErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	badYAML := `schema_version: ""
name: "../evil"
language: ""
version: ""
dependencies:
  - ""
  - "../evil"
agent_directives:
  - target_role: "all"
    directive: "escape"
    path: "../../etc/passwd"
  - target_role: "all"
    directive: "git-hook"
    path: ".git/hooks/pre-commit"
  - target_role: "all"
    directive: "null-byte"
    path: "rules/\x00bad.md"
`
	badPath := filepath.Join(dir, "bad.yaml")
	require.NoError(t, fileutil.WriteFile(badPath, []byte(badYAML), paths.FilePerm644))

	report, err := ValidateManifestFile(badPath)
	require.Error(t, err)
	assert.False(t, report.Valid)
	assert.Equal(t, VerificationStatusFail, report.Status)
	assert.GreaterOrEqual(t, len(report.Errors), 7)
	assert.Contains(t, err.Error(), "directory traversal disallowed")
	assert.Contains(t, err.Error(), "path traversal outside workspace disallowed")
	assert.Contains(t, err.Error(), "protected .git directory disallowed")
	assert.Contains(t, err.Error(), "circular self-dependency")
}

func TestRegistry_VerifyInstalled_EmptyWorkspace(t *testing.T) {
	t.Parallel()
	reg := NewRegistry(t.TempDir())

	audit, err := reg.VerifyInstalled()
	require.NoError(t, err)
	assert.Equal(t, 0, audit.Total)
	assert.Equal(t, 0, audit.Valid)
	assert.Equal(t, 0, audit.Failed)
	assert.Empty(t, audit.Bundles)
}

func newTestBundleRegistry(t *testing.T) (string, *Registry) {
	t.Helper()
	root := t.TempDir()
	return root, NewRegistry(root)
}

func TestRegistry_VerifyInstalled_ValidInstalledBundlesSorted(t *testing.T) {
	t.Parallel()
	_, reg := newTestBundleRegistry(t)

	require.NoError(t, reg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "z-rust",
		Language:      "rust",
		Version:       "1.0.0",
	}))
	require.NoError(t, reg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "a-go",
		Language:      "go",
		Version:       "2.1.0",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "software_engineer", Directive: "Use TDD", Path: ".agents/rules/go.md"},
		},
	}))

	audit, err := reg.VerifyInstalled()
	require.NoError(t, err)
	require.Equal(t, 2, audit.Total)
	require.Equal(t, 2, audit.Valid)
	require.Equal(t, 0, audit.Failed)
	require.Len(t, audit.Bundles, 2)

	assert.Equal(t, "a-go", audit.Bundles[0].Name)
	assert.Equal(t, VerificationStatusPass, audit.Bundles[0].Status)
	assert.Len(t, audit.Bundles[0].SHA256, 64)
	assert.Equal(t, "z-rust", audit.Bundles[1].Name)
	assert.Equal(t, VerificationStatusPass, audit.Bundles[1].Status)
	assert.Len(t, audit.Bundles[1].SHA256, 64)
}

func TestRegistry_VerifyInstalled_DetectsCorruptMissingMismatchAndSymlinkPacks(t *testing.T) {
	t.Parallel()
	root, reg := newTestBundleRegistry(t)

	// 1. Valid bundle
	require.NoError(t, reg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "01-valid",
		Language:      "go",
		Version:       "1.0.0",
	}))

	// 2. Corrupt YAML pack
	corruptDir := filepath.Join(root, paths.ProjectDataDir, "bundles", "02-corrupt")
	require.NoError(t, fileutil.MkdirAll(corruptDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(corruptDir, "bundle.yaml"), []byte(":::broken: [\n"), paths.FilePerm644))

	// 3. Missing manifest pack
	missingDir := filepath.Join(root, paths.ProjectDataDir, "bundles", "03-empty")
	require.NoError(t, fileutil.MkdirAll(missingDir, paths.DirPerm755))

	// 4. Directory-name / manifest-name mismatch
	mismatchDir := filepath.Join(root, paths.ProjectDataDir, "bundles", "04-mismatch")
	require.NoError(t, fileutil.MkdirAll(mismatchDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(mismatchDir, "bundle.json"), []byte(validJSONManifestFixture), paths.FilePerm644))

	// 5. Symlinked bundle directory
	outsideDir := t.TempDir()
	require.NoError(t, fileutil.Symlink(outsideDir, filepath.Join(root, paths.ProjectDataDir, "bundles", "05-symlink")))

	audit, err := reg.VerifyInstalled()
	require.NoError(t, err)
	require.Equal(t, 5, audit.Total)
	require.Equal(t, 1, audit.Valid)
	require.Equal(t, 4, audit.Failed)

	assert.Equal(t, VerificationStatusPass, audit.Bundles[0].Status)
	assert.Equal(t, "01-valid", audit.Bundles[0].Name)

	assert.Equal(t, VerificationStatusFail, audit.Bundles[1].Status)
	assert.Equal(t, "02-corrupt", audit.Bundles[1].Name)
	assert.NotEmpty(t, audit.Bundles[1].SHA256)
	assert.Contains(t, audit.Bundles[1].Error, "failed to parse manifest")

	assert.Equal(t, VerificationStatusFail, audit.Bundles[2].Status)
	assert.Equal(t, "03-empty", audit.Bundles[2].Name)
	assert.Contains(t, audit.Bundles[2].Error, "missing bundle manifest")

	assert.Equal(t, VerificationStatusFail, audit.Bundles[3].Status)
	assert.Contains(t, audit.Bundles[3].Error, "does not match manifest name")

	assert.Equal(t, VerificationStatusFail, audit.Bundles[4].Status)
	assert.Equal(t, "05-symlink", audit.Bundles[4].Name)
	assert.Contains(t, audit.Bundles[4].Error, "symlinked bundle directory")
}

func TestRegistry_VerifyInstalled_DetectsPostInstallSymlinkDirectiveEscape(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	reg := NewRegistry(root)

	require.NoError(t, reg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "lang-py",
		Language:      "python",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "software_engineer", Directive: "Use ruff", Path: "rules/py.md"},
		},
	}))

	// Replace rules directory with a symlink escaping the workspace after install
	rulesDir := filepath.Join(root, "rules")
	require.NoError(t, fileutil.RemoveAll(rulesDir))
	require.NoError(t, fileutil.Symlink(outside, rulesDir))

	audit, err := reg.VerifyInstalled()
	require.NoError(t, err)
	require.Equal(t, 1, audit.Total)
	require.Equal(t, 0, audit.Valid)
	require.Equal(t, 1, audit.Failed)
	assert.Contains(t, audit.Bundles[0].Error, "symlink in directive path disallowed")
}

func TestRegistry_VerifyInstalled_FailsClosedWhenBundlesPathIsFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir, "bundles"), []byte("not-a-dir"), paths.FilePerm644))

	reg := NewRegistry(root)
	audit, err := reg.VerifyInstalled()
	require.Error(t, err)
	assert.Nil(t, audit)
}
