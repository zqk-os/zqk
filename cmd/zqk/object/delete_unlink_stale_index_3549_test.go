package object

import (
	stdctx "context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	gh3549OriginalGoalID  = "GOAL-1798300000000000001-3549aaaa"
	gh3549DuplicateGoalID = "GOAL-1798300000000000002-3549bbbb"
	gh3549RequirementID   = "REQ-1798300000000000003-3549cccc"
)

func gh3549ReverseIndexPath(root string) string {
	return filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, "reverse-reference-index.json")
}

func seedGH3549GoalsAndRequirement(t *testing.T, provider storage.ObjectStorageProvider) {
	t.Helper()
	cliCtx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, goalID := range []string{gh3549OriginalGoalID, gh3549DuplicateGoalID} {
		storage.CreateCASVisible(t, provider, cliCtx, secCtx, map[string]any{
			objects.FieldKeyID:            goalID,
			objects.FieldKeyKind:          objects.KindGoal,
			objects.FieldKeyTitle:         "Goal " + goalID,
			objects.FieldKeyDescription:   "Goal fixture for the delete --unlink-references regression.",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeyMetric:        "reference-integrity",
			objects.FieldKeyTarget:        "100",
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, objects.ObjectStatusActive)
	}
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:            gh3549RequirementID,
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Dependent requirement",
		objects.FieldKeyDescription:   "Requirement that references both the original and the duplicate goal.",
		objects.FieldKeyPriority:      "p1",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyGoalRefs:      []string{gh3549OriginalGoalID, gh3549DuplicateGoalID},
		objects.FieldKeyCriteriaRefs:  []string{bulkFixtureCriteriaID},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusActive)
	storage.FlushReverseReferenceIndexPersist()
}

// writeGH3549ReverseIndex replaces reverse-reference-index.json with a snapshot holding edges,
// saved as if for indexRoot, then copies it under root (the cp -Rc case when indexRoot differs).
func writeGH3549ReverseIndex(t *testing.T, root, indexRoot string, edges [][2]string) {
	t.Helper()
	idx := storage.NewReverseReferenceIndexForProject(indexRoot)
	for _, edge := range edges {
		idx.AddReference(edge[0], edge[1])
	}
	require.NoError(t, idx.SaveCache(indexRoot))
	if indexRoot == root {
		return
	}
	data, err := fileutil.ReadFile(gh3549ReverseIndexPath(indexRoot))
	require.NoError(t, err)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(gh3549ReverseIndexPath(root))))
	require.NoError(t, fileutil.WriteFile(gh3549ReverseIndexPath(root), data, paths.FilePerm644))
}

// resetGH3549InMemoryReverseIndex drops in-process reverse-reference state so the delete
// behaves like a new CLI process that reads only what is on disk.
func resetGH3549InMemoryReverseIndex(root string) {
	storage.GetGlobalReverseReferenceIndex().Clear()
	storage.EvictReverseReferenceIndexForProject(root)
	storage.BindReverseReferenceIndexProjectRoot(root)
}

func TestDelete_UnlinkReferencesRemovesInboundRefsDespiteStaleReverseIndex_GH3549(t *testing.T) {
	cases := []struct {
		name         string
		prepareIndex func(t *testing.T, root string)
	}{
		{
			name: "missing_index",
			prepareIndex: func(t *testing.T, root string) {
				if err := fileutil.Remove(gh3549ReverseIndexPath(root)); err != nil && !fileutil.IsNotExist(err) {
					t.Fatalf("remove reverse index: %v", err)
				}
			},
		},
		{
			name: "index_copied_from_template_root",
			prepareIndex: func(t *testing.T, root string) {
				writeGH3549ReverseIndex(t, root, t.TempDir(), [][2]string{{"BLI-TEMPLATE-ONLY", "PRI-TEMPLATE-ONLY"}})
			},
		},
		{
			name: "ready_index_missing_edge",
			prepareIndex: func(t *testing.T, root string) {
				writeGH3549ReverseIndex(t, root, root, [][2]string{{gh3549RequirementID, gh3549OriginalGoalID}})
			},
		},
		{
			name: "current_index",
			prepareIndex: func(t *testing.T, root string) {
				writeGH3549ReverseIndex(t, root, root, [][2]string{
					{gh3549RequirementID, gh3549OriginalGoalID},
					{gh3549RequirementID, gh3549DuplicateGoalID},
				})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tempDir, cleanup := setupTestProject(t)
			defer cleanup()
			provider, err := storage.NewFileObjectStorageForTest(tempDir)
			require.NoError(t, err)
			testkit.RegisterStorageTestCleanup(t, tempDir, provider)

			seedGH3549GoalsAndRequirement(t, provider)
			tc.prepareIndex(t, tempDir)
			resetGH3549InMemoryReverseIndex(tempDir)

			out, err := executeObjectCommand(t, tempDir, provider, "delete", gh3549DuplicateGoalID, "--unlink-references", testDeleteReasonCode)
			require.NoError(t, err, "delete --unlink-references output: %s", out)

			secCtx := pkgctx.NewSystemSecurityContext()
			exists, err := provider.Exists(stdctx.Background(), secCtx, gh3549DuplicateGoalID)
			require.NoError(t, err)
			require.False(t, exists, "duplicate goal must be deleted")

			req, err := provider.Read(stdctx.Background(), secCtx, gh3549RequirementID)
			require.NoError(t, err)
			goalRefs := koi.GetStringSlice(req, objects.FieldKeyGoalRefs)
			require.False(t, slices.Contains(goalRefs, gh3549DuplicateGoalID), "dangling goal_refs after delete: %v", goalRefs)
			require.True(t, slices.Contains(goalRefs, gh3549OriginalGoalID), "unrelated goal ref lost: %v", goalRefs)
		})
	}
}
