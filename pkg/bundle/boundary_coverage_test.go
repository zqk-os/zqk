package bundle

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestManifest_ValidationAndYAMLParseErrorBoundaries(t *testing.T) {
	t.Parallel()

	// 1. Blank dependency fails Validate.
	blankDep := &LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "lang-go",
		Language:      "go",
		Version:       "1.0.0",
		Dependencies:  []string{"   "},
	}
	err := blankDep.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty dependency")

	// 2. Null byte in directive path fails Validate.
	nullDirective := &LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "lang-go",
		Language:      "go",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "all", Directive: "bad", Path: "rules/\x00evil.md"},
		},
	}
	err = nullDirective.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "null byte")

	// 3. Valid YAML syntax that fails Validate in ParseManifestBytes fallback path.
	incompleteYAML := []byte("schema_version: \"2.0.0\"\nname: \"lang-yaml\"\nlanguage: \"yaml\"\n")
	_, err = ParseManifestBytes(incompleteYAML)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "version")
}

func TestRegistry_FilesystemFaultAndSafePathBoundaries(t *testing.T) {
	t.Parallel()

	// 1. .zqk/bundles is a regular file -> ListInstalled, Get, and Install fail closed.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(blockedRoot, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedRoot, paths.ProjectDataDir, "bundles"), []byte("not-a-dir"), paths.FilePerm644))
	blockedReg := NewRegistry(blockedRoot)

	_, err := blockedReg.ListInstalled()
	require.Error(t, err)
	_, err = blockedReg.Get("lang-go")
	require.Error(t, err)
	err = blockedReg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "lang-go",
		Language:      "go",
		Version:       "1.0.0",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create bundle directory")

	// 2. Directory at bundle.json path blocks manifest WriteFile.
	root := t.TempDir()
	reg := NewRegistry(root)
	manifestDirBlocker := filepath.Join(root, paths.ProjectDataDir, "bundles", "pack-manifest-dir", "bundle.json")
	require.NoError(t, fileutil.MkdirAll(manifestDirBlocker, paths.DirPerm755))
	err = reg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "pack-manifest-dir",
		Language:      "go",
		Version:       "1.0.0",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write manifest")

	// 3. Directory at directive target path blocks directive WriteFile.
	directiveDirBlocker := filepath.Join(root, "rules", "blocked.md")
	require.NoError(t, fileutil.MkdirAll(directiveDirBlocker, paths.DirPerm755))
	err = reg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "pack-dir-directive",
		Language:      "go",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "qa", Directive: "check", Path: "rules/blocked.md"},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write directive file")

	// 4. Regular file blocking parent segment triggers non-ENOENT Lstat error in resolveSafeWorkspacePath.
	fileBlocker := filepath.Join(root, "file-parent")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("file"), paths.FilePerm644))
	err = reg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "pack-lstat-err",
		Language:      "go",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "qa", Directive: "check", Path: "file-parent/child.md"},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "path symlink check failed")

	// 5. resolveSafeWorkspacePath handles non-existent workspace root and rejects escape/self paths.
	missingRoot := filepath.Join(t.TempDir(), "not-created-yet")
	resolved, err := resolveSafeWorkspacePath(missingRoot, "rules/new.md")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(missingRoot, "rules", "new.md"), resolved)

	for _, badRel := range []string{".", "..", "../outside.md"} {
		_, err = resolveSafeWorkspacePath(root, badRel)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "escapes workspace root")
	}
}

func TestVerify_NonDirSkipAndDirectiveContainmentBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	reg := NewRegistry(root)

	// Install valid bundle containing an inline directive with empty Path.
	require.NoError(t, reg.Install(&LanguageBundleManifest{
		SchemaVersion: "2.0.0",
		Name:          "lang-inline",
		Language:      "go",
		Version:       "1.0.0",
		AgentDirectives: []DirectiveSpec{
			{TargetRole: "qa", Directive: "Inline guidance without file path", Path: ""},
		},
	}))

	// Place a regular file inside .zqk/bundles/ to verify VerifyInstalled skips non-directory entries.
	bundlesDir := filepath.Join(root, paths.ProjectDataDir, "bundles")
	require.NoError(t, fileutil.WriteFile(filepath.Join(bundlesDir, "NOTES.txt"), []byte("ignore"), paths.FilePerm644))

	audit, err := reg.VerifyInstalled()
	require.NoError(t, err)
	assert.Equal(t, 1, audit.Total)
	assert.Equal(t, 1, audit.Valid)
	assert.Equal(t, 0, audit.Failed)

	// verifyDirectiveContainment fails closed on missing manifest file.
	err = reg.verifyDirectiveContainment(filepath.Join(root, "missing-manifest.yaml"))
	require.Error(t, err)
}
