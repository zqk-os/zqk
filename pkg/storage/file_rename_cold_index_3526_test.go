package storage

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	coldRenameOldReq = "REQ-QA350-OLD"
	coldRenameNewReq = "REQ-QA350-NEW"
)

var coldRenameBLIs = []string{"BLI-QA350-A", "BLI-QA350-B"}

// seedColdRenameProject creates a requirement referenced by two backlog items, then drops
// every in-memory reverse-reference edge and the on-disk cache, as a fresh CLI process
// on a project that never ran a Layer 1 system check would see it.
func seedColdRenameProject(t *testing.T) *wave1TestEnv {
	t.Helper()
	env := newWave1TestEnv(t)
	env.withStubValidator(t, &wave1StubValidator{})
	require.NoError(t, env.fos.Create(env.cliCtx, env.secCtx, map[string]any{
		objects.FieldKeyID:            coldRenameOldReq,
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Requirement renamed on a cold index",
		objects.FieldKeyDescription:   "Referenced by two backlog items via requirement_refs",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	for _, id := range coldRenameBLIs {
		require.NoError(t, env.fos.Create(env.cliCtx, env.secCtx, map[string]any{
			objects.FieldKeyID:              id,
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Dependent " + id,
			objects.FieldKeyDescription:     "Lists the requirement in requirement_refs",
			objects.FieldKeyStatus:          objects.ObjectStatusOriginated,
			objects.FieldKeyRequirementRefs: []any{coldRenameOldReq},
			objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		}))
	}
	FlushReverseReferenceIndexPersist()
	GetGlobalReverseReferenceIndex().Clear()
	GetReverseReferenceIndexForProject(env.root).Clear()
	cachePath := GetGlobalReverseReferenceIndex().GetCacheFilePath(env.root)
	if err := fileutil.Remove(cachePath); err != nil && !fileutil.IsNotExist(err) {
		t.Fatalf("remove reverse-reference cache: %v", err)
	}
	require.False(t, GetGlobalReverseReferenceIndex().IsReady(), "index must start cold")
	return env
}

func requireRequirementRefs(t *testing.T, env *wave1TestEnv, want, notWant string) {
	t.Helper()
	for _, id := range coldRenameBLIs {
		got, err := env.fos.Read(env.cliCtx, env.secCtx, id)
		require.NoError(t, err)
		refs := requirementRefStrings(got[objects.FieldKeyRequirementRefs])
		assert.Contains(t, refs, want, "%s requirement_refs", id)
		assert.NotContains(t, refs, notWant, "%s requirement_refs", id)
	}
}

// TestFileRename_UpdateReferences_ColdIndexNoCache_3526 is the QA repro for GH #3526 on a
// project with no reverse-reference cache: the rename must still rewrite every dependent.
func TestFileRename_UpdateReferences_ColdIndexNoCache_3526(t *testing.T) {
	env := seedColdRenameProject(t)
	_, statErr := fileutil.Stat(GetGlobalReverseReferenceIndex().GetCacheFilePath(env.root))
	require.True(t, fileutil.IsNotExist(statErr), "reverse-reference cache must be absent, stat err=%v", statErr)

	require.NoError(t, env.fos.Rename(env.cliCtx, env.secCtx, coldRenameOldReq, coldRenameNewReq, true))

	requireRequirementRefs(t, env, coldRenameNewReq, coldRenameOldReq)
}

// TestFileRename_UpdateReferences_UnreadableIndexFailsClosed_3526 checks that when dependents
// cannot be determined the rename is refused before anything is written.
func TestFileRename_UpdateReferences_UnreadableIndexFailsClosed_3526(t *testing.T) {
	env := seedColdRenameProject(t)
	cachePath := filepath.Join(env.root, paths.ProjectDataDir, paths.CacheDir, reverseReferenceIndexFile)
	require.NoError(t, fileutil.EnsureDir(cachePath), "make the cache path an unreadable directory")

	err := env.fos.Rename(env.cliCtx, env.secCtx, coldRenameOldReq, coldRenameNewReq, true)

	require.Error(t, err)
	assert.Contains(t, err.Error(), coldRenameOldReq)
	assert.Contains(t, err.Error(), "could not determine")
	exists, existsErr := env.fos.Exists(env.cliCtx, env.secCtx, coldRenameOldReq)
	require.NoError(t, existsErr)
	assert.True(t, exists, "a refused rename must leave the original object in place")
	requireRequirementRefs(t, env, coldRenameOldReq, coldRenameNewReq)
}

// TestFileRename_DependentsForRename_CanceledScanFailsClosed covers the direct object-data scan
// failing: no partial dependent list may be returned.
func TestFileRename_DependentsForRename_CanceledScanFailsClosed(t *testing.T) {
	env := seedColdRenameProject(t)
	ctx, cancel := context.WithCancel(env.cliCtx)
	cancel()

	deps, err := env.fos.dependentsForRename(ctx, env.secCtx, coldRenameOldReq, objects.KindRequirement)

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, deps)
	require.ErrorIs(t, env.fos.updateReferencesForRenamedObject(ctx, env.secCtx, coldRenameOldReq, coldRenameNewReq, objects.KindRequirement), context.Canceled)
	requireRequirementRefs(t, env, coldRenameOldReq, coldRenameNewReq)
}

// TestFileRename_RewriteRenamedReferences_UnreadableDependentIsReported checks that a dependent
// which cannot be read is named in the error instead of being skipped with its reference intact.
func TestFileRename_RewriteRenamedReferences_UnreadableDependentIsReported(t *testing.T) {
	env := seedColdRenameProject(t)
	require.NoError(t, env.fos.Rename(env.cliCtx, env.secCtx, coldRenameOldReq, coldRenameNewReq, false))
	dependents := append([]string{"BLI-QA350-GONE"}, coldRenameBLIs...)

	err := env.fos.rewriteRenamedReferences(env.cliCtx, env.secCtx, dependents, coldRenameOldReq, coldRenameNewReq, objects.KindRequirement)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "BLI-QA350-GONE")
	assert.Contains(t, err.Error(), "1 object(s)")
	requireRequirementRefs(t, env, coldRenameNewReq, coldRenameOldReq)
}
