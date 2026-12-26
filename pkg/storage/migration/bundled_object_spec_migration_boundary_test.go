package migration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testenvroot"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type migrationTestEnv struct {
	root     string
	specsDir string
	store    storage.ObjectStorageProvider
}

func newMigrationTestStore(t *testing.T, subdir string) migrationTestEnv {
	t.Helper()
	repoRoot, err := paths.ModuleRootFromPath(".")
	require.NoError(t, err)

	root := filepath.Join(t.TempDir(), subdir)
	require.NoError(t, testenvroot.BootstrapRoot(root, repoRoot))

	store, err := storage.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), root)
	require.NoError(t, err)
	t.Cleanup(func() {
		opts := storage.TempProjectTeardown(root, nil)
		assert.NoError(t, storage.RunProjectTestTeardown(opts))
	})

	// Clear copied repo specs so tests exercise only deterministic local fixtures in <1s.
	specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.RemoveAll(specsDir))
	require.NoError(t, fileutil.MkdirAll(specsDir, paths.DirPerm755))
	return migrationTestEnv{root: root, specsDir: specsDir, store: store}
}

func TestBundledObjectSpecMigration_DuplicateStemAndUpdateBoundaries(t *testing.T) {
	env := newMigrationTestStore(t, "dup-stem-migration")
	nestedDir := filepath.Join(env.specsDir, "nested")
	require.NoError(t, fileutil.MkdirAll(nestedDir, paths.DirPerm755))

	// Duplicate stem across nested + flat paths must update cleanly without unknown-field or status self-transition errors.
	nestedYAML := "ontology: dup_kind\ndescription: Nested bundled specification entry.\nschema_version: \"" + objects.DefaultSchemaVersion + "\"\nvisibility: internal\n"
	flatYAML := "ontology: dup_kind\ndescription: Flat bundled specification entry updated.\nschema_version: \"" + objects.DefaultSchemaVersion + "\"\nvisibility: internal\n"
	noOntologyYAML := "description: Helper fragment without ontology key.\n"

	require.NoError(t, fileutil.WriteFile(filepath.Join(nestedDir, "dup_kind.yaml"), []byte(nestedYAML), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(env.specsDir, "dup_kind.yaml"), []byte(flatYAML), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(env.specsDir, "_ignored.yaml"), []byte(flatYAML), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(env.specsDir, "notes.txt"), []byte("ignore non-yaml"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(env.specsDir, "no_ontology.yaml"), []byte(noOntologyYAML), paths.FilePerm644))

	ctx := pkgctx.NewSystemContext()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	stats, err := EnsureBundledObjectSpecsMigrated(ctx, env.root, logger)
	require.NoError(t, err)
	assert.Equal(t, 0, stats.Errors)
	assert.Equal(t, 1, stats.Created)
	assert.Equal(t, 0, stats.Updated)

	// Re-running with both duplicate files present must be strictly idempotent (zero update churn).
	statsIdem, err := EnsureBundledObjectSpecsMigrated(ctx, env.root, logger)
	require.NoError(t, err)
	assert.Equal(t, 0, statsIdem.Errors)
	assert.Equal(t, 0, statsIdem.Created)
	assert.Equal(t, 0, statsIdem.Updated)
	assert.Equal(t, 1, statsIdem.Skipped)

	// Modifying the winning lexical spec file must update cleanly without unknown-field or status self-transition errors.
	updatedNestedYAML := "ontology: dup_kind\ndescription: Nested bundled specification entry revised.\nschema_version: \"" + objects.DefaultSchemaVersion + "\"\nvisibility: internal\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(nestedDir, "dup_kind.yaml"), []byte(updatedNestedYAML), paths.FilePerm644))
	statsUpd, err := EnsureBundledObjectSpecsMigrated(ctx, env.root, logger)
	require.NoError(t, err)
	assert.Equal(t, 0, statsUpd.Errors)
	assert.GreaterOrEqual(t, statsUpd.Updated, 1)

	// Removing the earlier flat copy leaves nested/dup_kind.yaml (written last in WalkDir lexical order) so re-running skips idempotently.
	require.NoError(t, fileutil.Remove(filepath.Join(env.specsDir, "dup_kind.yaml")))
	stats2, err := EnsureBundledObjectSpecsMigrated(ctx, env.root, logger)
	require.NoError(t, err)
	assert.Equal(t, 0, stats2.Errors)
	assert.GreaterOrEqual(t, stats2.Skipped, 1)

	// promoteBundledObjectSpecLeaveStatus is a no-op when object is already at target leave status.
	secCtx := pkgctx.NewSystemSecurityContext()
	require.NoError(t, promoteBundledObjectSpecLeaveStatus(ctx, env.store, secCtx, ObjectSpecIDForStem("dup_kind"), objects.ObjectStatusImplemented))
}

func TestBundledObjectSpecMigration_NegativeAdversarialBoundaries(t *testing.T) {
	ctx := pkgctx.NewSystemContext()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// 1. Empty project root fails closed; missing specs directory is a clean no-op.
	_, err := EnsureBundledObjectSpecsMigrated(ctx, "", logger)
	require.Error(t, err)

	emptyRoot := t.TempDir()
	emptyStats, err := EnsureBundledObjectSpecsMigrated(ctx, emptyRoot, logger)
	require.NoError(t, err)
	assert.Equal(t, BundledObjectSpecMigrationStats{}, emptyStats)

	// 2. Directory containing only malformed/unreadable YAML returns non-nil firstErr.
	badEnv := newMigrationTestStore(t, "bad-specs")
	require.NoError(t, fileutil.WriteFile(filepath.Join(badEnv.specsDir, "corrupt.yaml"), []byte(":\t:[\n"), paths.FilePerm644))
	if os.Geteuid() != 0 {
		noReadPath := filepath.Join(badEnv.specsDir, "unreadable.yaml")
		require.NoError(t, fileutil.WriteFile(noReadPath, []byte("ontology: x\n"), paths.FilePerm644))
		require.NoError(t, fileutil.Chmod(noReadPath, 0o000))
		t.Cleanup(func() {
			assert.NoError(t, fileutil.Chmod(noReadPath, paths.FilePerm644))
		})
	}

	badStats, badErr := EnsureBundledObjectSpecsMigrated(ctx, badEnv.root, logger)
	require.Error(t, badErr)
	assert.GreaterOrEqual(t, badStats.Errors, 1)

	// 3. Regular file blocking .zqk triggers Stat error; unreadable specsDir triggers WalkDir error.
	fileBlockRoot := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(fileBlockRoot, paths.ProjectDataDir), []byte("file")))
	_, statErr := EnsureBundledObjectSpecsMigrated(ctx, fileBlockRoot, logger)
	require.Error(t, statErr)

	if os.Geteuid() != 0 {
		unreadableEnv := newMigrationTestStore(t, "unreadable-specs")
		require.NoError(t, fileutil.Chmod(unreadableEnv.specsDir, 0o000))
		t.Cleanup(func() {
			assert.NoError(t, fileutil.Chmod(unreadableEnv.specsDir, paths.DirPerm755))
		})
		_, walkErr := EnsureBundledObjectSpecsMigrated(ctx, unreadableEnv.root, logger)
		require.Error(t, walkErr)
	}
}

func TestBundledObjectSpecHelpers_ValidationAndMatchingBoundaries(t *testing.T) {
	t.Parallel()

	// ValidateObjectSpecInstance rejects invalid ID, short description, missing file_path/ontology, and bad source_type.
	validObj := map[string]any{
		objects.FieldKeyID:          "OBJ-123456",
		objects.FieldKeyDescription: "Valid object spec description",
		objects.FieldKeyFilePath:    ".zqk/specs/objects/demo.yaml",
		objects.FieldKeyOntology:    "demo",
		objects.FieldKeySourceType:  "internal",
	}
	require.NoError(t, ValidateObjectSpecInstance(validObj))

	invalidCases := []struct {
		name string
		key  string
		val  any
	}{
		{name: "bad-id", key: objects.FieldKeyID, val: "bad"},
		{name: "short-desc", key: objects.FieldKeyDescription, val: "tiny"},
		{name: "empty-file-path", key: objects.FieldKeyFilePath, val: ""},
		{name: "empty-ontology", key: objects.FieldKeyOntology, val: ""},
		{name: "bad-source-type", key: objects.FieldKeySourceType, val: "unknown"},
	}
	for _, tc := range invalidCases {
		mutated := make(map[string]any, len(validObj))
		for k, v := range validObj {
			mutated[k] = v
		}
		mutated[tc.key] = tc.val
		require.Error(t, ValidateObjectSpecInstance(mutated), tc.name)
	}

	// titleFromBundledSpec truncates >80-rune titles and buildObjectSpecObjectFromBundledFile pads short descriptions.
	longDesc := strings.Repeat("a", 95)
	longTitle := titleFromBundledSpec(map[string]any{objects.FieldKeyDescription: longDesc}, "long_kind")
	assert.True(t, strings.HasSuffix(longTitle, "..."))
	assert.Len(t, []rune(longTitle), 80)

	shortBuilt, err := buildObjectSpecObjectFromBundledFile("", "/abs/.zqk/specs/objects/ab.yaml", []byte("ontology: ab\ndescription: hi\n"))
	require.NoError(t, err)
	assert.Equal(t, ".zqk/specs/objects/ab.yaml", shortBuilt[objects.FieldKeyFilePath])
	assert.GreaterOrEqual(t, len(objects.GetString(shortBuilt, objects.FieldKeyDescription)), 10)

	// bundledObjectSpecMatches catches key drift and visibility presence/value drift.
	base := map[string]any{
		"ontology": "x", "title": "t", "file_path": "f", "schema_version": "1.0", "status": "implemented", "source_type": "internal",
	}
	same := map[string]any{
		"ontology": "x", "title": "t", "file_path": "f", "schema_version": "1.0", "status": "implemented", "source_type": "internal",
	}
	assert.True(t, bundledObjectSpecMatches(base, same))
	same[objects.FieldKeyVisibility] = "internal"
	assert.False(t, bundledObjectSpecMatches(base, same))
	same["title"] = "changed"
	assert.False(t, bundledObjectSpecMatches(base, same))

	// isNotFoundErr and promoteBundledObjectSpecLeaveStatus empty-leave edges.
	assert.False(t, isNotFoundErr(nil))
	assert.True(t, isNotFoundErr(errors.New("ID not found")))
	assert.False(t, isNotFoundErr(errors.New("permission denied")))
	require.NoError(t, promoteBundledObjectSpecLeaveStatus(context.Background(), nil, nil, "OBJ-100001", ""))
}
