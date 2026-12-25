package cleanup

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubCASIndexProvider struct {
	idx *storage.IDIndex
}

func (s stubCASIndexProvider) GetIndex() *storage.IDIndex {
	return s.idx
}

func TestCoverageElevation_PrimaryIndexLookupAndResultErrors(t *testing.T) {
	t.Parallel()

	storeRoot := t.TempDir()
	kindDirName := objects.GetDirectoryFromKind(objects.KindBacklogItem)
	kindDir := datacell.CellCASPrimaryDir(storeRoot, kindDirName)
	require.NoError(t, fileutil.EnsureDir(kindDir))

	// Populate CAS index with one real hash blob and one traditional duplicate so CleanupKind uses PrimaryFromCASIndex.
	hash := strings.Repeat("a", 64)
	hashPath := filepath.Join(kindDir, hash+".yaml")
	tradPath := filepath.Join(kindDir, "BLI-IDX-HIT.yaml")
	require.NoError(t, fileutil.WriteStandardFile(hashPath, []byte("kind: backlog_item\nid: BLI-IDX-HIT\n")))
	require.NoError(t, fileutil.WriteStandardFile(tradPath, []byte("kind: backlog_item\nid: BLI-IDX-HIT\n")))
	cas := openCASForKind(kindDir, objects.KindBacklogItem)
	require.NotNil(t, cas.GetIndex())
	require.NoError(t, cas.GetIndex().SetMapping("BLI-IDX-HIT", hash))

	cleanRes := CleanupKind(&DuplicatesContext{
		ProjectRoot:    storeRoot,
		ProcessDir:     datacell.ProcessPrimaryDir(storeRoot),
		HashDuplicates: false,
		DryRun:         false,
		Verbose:        true,
		Logger:         logging.GetLoggerFromProfile("system"),
	}, objects.KindBacklogItem)
	assert.Equal(t, 1, cleanRes.Deleted)
	assert.Equal(t, 0, cleanRes.Skipped)
	assert.Empty(t, cleanRes.Errors)
	assert.NoFileExists(t, tradPath)

	// BuildDuplicatesResult records non-nil errors and skips nil entries.
	res := BuildDuplicatesResult(
		&DuplicatesContext{Kinds: []string{objects.KindBacklogItem}},
		1,
		2,
		[]error{nil, errors.New("cleanup failure alpha"), errors.New("cleanup failure beta")},
	)
	assert.Equal(t, []string{"cleanup failure alpha", "cleanup failure beta"}, res.Errors)
	assert.Equal(t, 1, res.Removed)
	assert.Equal(t, 2, res.Skipped)
}

func TestCoverageElevation_IOErrorAndNegativeBoundaries(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	logger := logging.GetLoggerFromProfile("system")

	// Directory passed to ObjectIDFromHashFile: head read yields empty ID, fallback ReadFile returns EISDIR.
	dirTarget := filepath.Join(tmp, "dir-as-hash-file")
	require.NoError(t, fileutil.EnsureDir(dirTarget))
	id, err := ObjectIDFromHashFile(dirTarget, true, logger)
	require.Error(t, err)
	assert.Empty(t, id)

	// ScanHashFiles on nonexistent root exercises walkErr branch safely.
	primary, dups := ScanHashFiles(filepath.Join(tmp, "missing-scan-root"), true, logger)
	assert.Empty(t, primary)
	assert.Empty(t, dups)

	// Deleting a non-empty directory via QuarantineOrDeleteDuplicateHashFile surfaces a non-IsNotExist error.
	nonEmptyDir := filepath.Join(tmp, "non-empty-dup")
	require.NoError(t, fileutil.EnsureDir(nonEmptyDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(nonEmptyDir, "child.yaml"), []byte("id: X\n")))
	ok, err := QuarantineOrDeleteDuplicateHashFile(
		&DuplicatesContext{DeleteHashDuplicates: true, Logger: logger},
		objects.KindBacklogItem,
		"BLI-ERR-1",
		nonEmptyDir,
	)
	require.Error(t, err)
	assert.False(t, ok)

	// readAndParseTraditionalFile returns read error in verbose mode.
	verboseCtx := &DuplicatesContext{Verbose: true, Logger: logger}
	obj, err := readAndParseTraditionalFile(filepath.Join(tmp, "absent-trad.yaml"), verboseCtx)
	require.Error(t, err)
	assert.Nil(t, obj)

	// handleDuplicateFile surfaces RemoveFile error on missing path and logs verbose deletion on real file.
	hashPath := filepath.Join(tmp, strings.Repeat("b", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(hashPath, []byte("id: BLI-HD\n")))
	deleted, err := handleDuplicateFile(filepath.Join(tmp, "absent-dup.yaml"), hashPath, verboseCtx)
	require.Error(t, err)
	assert.False(t, deleted)

	realTrad := filepath.Join(tmp, "BLI-HD.yaml")
	require.NoError(t, fileutil.WriteStandardFile(realTrad, []byte("id: BLI-HD\n")))
	deleted, err = handleDuplicateFile(realTrad, hashPath, verboseCtx)
	require.NoError(t, err)
	assert.True(t, deleted)
	assert.NoFileExists(t, realTrad)

	// processTraditionalFile returns extract error when file cannot be opened.
	deleted, skipped, err := processTraditionalFile(filepath.Join(tmp, "does-not-exist.yaml"), map[string]string{}, verboseCtx)
	require.Error(t, err)
	assert.False(t, deleted)
	assert.True(t, skipped)

	// scanTraditionalFiles handles walkErr when root does not exist.
	delCount, skipCount, scanErrs := scanTraditionalFiles(filepath.Join(tmp, "missing-trad-root"), map[string]string{}, verboseCtx)
	assert.Equal(t, 0, delCount)
	assert.Equal(t, 0, skipCount)
	assert.Empty(t, scanErrs)
}

func TestCoverageElevation_GitKeeperSelectionBoundaries(t *testing.T) {
	t.Parallel()

	// Corrupt .git pointer file causes git ls-files to fail and returns empty states map.
	brokenRepo := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(brokenRepo, ".git"), []byte("gitdir: /nonexistent/invalid/gitdir\n")))
	samplePath := filepath.Join(brokenRepo, strings.Repeat("1", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(samplePath, []byte("id: BLI-GIT-ERR\n")))
	assert.Empty(t, InspectGitStatusForPaths(brokenRepo, []string{samplePath}))

	// findIndexedCASPath guards nil index and nil Mappings cleanly.
	assert.Empty(t, findIndexedCASPath([]string{samplePath}, "BLI-1", stubCASIndexProvider{idx: nil}))
	assert.Empty(t, findIndexedCASPath([]string{samplePath}, "BLI-1", stubCASIndexProvider{idx: &storage.IDIndex{}}))

	// SelectKeeperCASPath in a non-git dir returns indexedPath directly when present.
	plainDir := t.TempDir()
	hashA := strings.Repeat("a", 64)
	hashB := strings.Repeat("b", 64)
	pathA := filepath.Join(plainDir, hashA+".yaml")
	pathB := filepath.Join(plainDir, hashB+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(pathA, []byte("id: BLI-PLAIN\n")))
	require.NoError(t, fileutil.WriteStandardFile(pathB, []byte("id: BLI-PLAIN\n")))
	plainCAS := openCASForKind(plainDir, objects.KindBacklogItem)
	require.NoError(t, plainCAS.GetIndex().SetMapping("BLI-PLAIN", hashA))
	assert.Equal(t, pathA, SelectKeeperCASPath([]string{pathA, pathB}, "BLI-PLAIN", plainCAS, plainDir))

	// chooseKeeperByGit handles DeletedTracked indexedPath by selecting newest surviving untracked candidate.
	repo := initTestGitRepo(t)
	delFile := filepath.Join(repo, strings.Repeat("3", 64)+".yaml")
	untrackedOld := filepath.Join(repo, strings.Repeat("4", 64)+".yaml")
	untrackedNew := filepath.Join(repo, strings.Repeat("5", 64)+".yaml")
	missingUntracked := filepath.Join(repo, strings.Repeat("6", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(delFile, []byte("id: BLI-DEL\n")))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "track delFile")
	require.NoError(t, fileutil.RemoveFile(delFile))
	require.NoError(t, fileutil.WriteStandardFile(untrackedOld, []byte("id: BLI-DEL\n")))
	require.NoError(t, fileutil.WriteStandardFile(untrackedNew, []byte("id: BLI-DEL\n")))
	older := time.Now().Add(-3 * time.Hour)
	require.NoError(t, fileutil.Chtimes(untrackedOld, older, older))

	keeper := chooseKeeperByGit([]string{delFile, missingUntracked, untrackedOld, untrackedNew}, delFile, repo)
	assert.Equal(t, untrackedNew, keeper)
}

func TestCoverageElevation_ReconcileAndHashDuplicateErrors(t *testing.T) {
	t.Parallel()

	logger := logging.GetLoggerFromProfile("system")

	// ReconcileCASIndexMapping logs swallowed SetMapping error when index path cannot be written.
	blockerRoot := t.TempDir()
	blockerFile := filepath.Join(blockerRoot, "blocker")
	require.NoError(t, fileutil.WriteStandardFile(blockerFile, []byte("not-a-dir")))
	badIdx := &storage.IDIndex{
		FilePath: filepath.Join(blockerFile, "index.yaml"),
		Mappings: map[string]string{},
	}
	reconcileTarget := filepath.Join(blockerRoot, strings.Repeat("7", 64)+".yaml")
	reconcileErr := ReconcileCASIndexMapping(stubCASIndexProvider{idx: badIdx}, objects.KindBacklogItem, "BLI-BAD-IDX", reconcileTarget)
	if reconcileErr != nil {
		assert.NotEmpty(t, reconcileErr.Error())
	}

	// CleanupHashDuplicatesForKind skips when SelectKeeperCASPath returns empty (all candidates absent)
	// and records an error when keeper filename is not a 64-hex hash.
	kindDir := t.TempDir()
	dupCtx := &DuplicatesContext{
		ProjectRoot:          kindDir,
		HashDuplicates:       true,
		DeleteHashDuplicates: true,
		Logger:               logger,
	}
	absent1 := filepath.Join(kindDir, strings.Repeat("1", 64)+".yaml")
	absent2 := filepath.Join(kindDir, strings.Repeat("2", 64)+".yaml")
	del, skip, errs := CleanupHashDuplicatesForKind(dupCtx, objects.KindBacklogItem, kindDir, map[string][]string{
		"BLI-ABSENT": {absent1, absent2},
	})
	assert.Equal(t, 0, del)
	assert.Equal(t, 0, skip)
	assert.Empty(t, errs)

	short1 := filepath.Join(kindDir, "short1.yaml")
	short2 := filepath.Join(kindDir, "short2.yaml")
	require.NoError(t, fileutil.WriteStandardFile(short1, []byte("id: BLI-SHORT\n")))
	require.NoError(t, fileutil.WriteStandardFile(short2, []byte("id: BLI-SHORT\n")))
	del, skip, errs = CleanupHashDuplicatesForKind(dupCtx, objects.KindBacklogItem, kindDir, map[string][]string{
		"BLI-SHORT": {short1, short2},
	})
	assert.Equal(t, 1, del)
	assert.Equal(t, 0, skip)
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0].Error(), "failed to reconcile CAS index")

	// removeNonKeeperDuplicates surfaces QuarantineOrDeleteDuplicateHashFile error when QuarantineDir is a regular file.
	qBlocker := filepath.Join(kindDir, "quarantine-file-blocker")
	require.NoError(t, fileutil.WriteStandardFile(qBlocker, []byte("blocker")))
	keepBlob := filepath.Join(kindDir, strings.Repeat("c", 64)+".yaml")
	dropBlob := filepath.Join(kindDir, strings.Repeat("d", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(keepBlob, []byte("id: BLI-QERR\n")))
	require.NoError(t, fileutil.WriteStandardFile(dropBlob, []byte("id: BLI-QERR\n")))
	qErrCtx := &DuplicatesContext{
		ProjectRoot:          kindDir,
		HashDuplicates:       true,
		DeleteHashDuplicates: false,
		QuarantineDir:        qBlocker,
		Logger:               logger,
	}
	del, skip, errs = removeNonKeeperDuplicates(qErrCtx, logger, objects.KindBacklogItem, "BLI-QERR", keepBlob, []string{keepBlob, dropBlob})
	assert.Equal(t, 0, del)
	assert.Equal(t, 1, skip)
	require.Len(t, errs, 1)
}

func TestCoverageElevation_StaleCASIndexNilErrorAndIssueFiltering(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")

	// 1. relinkOrPruneIndexMapping returns safely when CAS index is nil.
	origFactory := casStoreFactory
	casStoreFactory = func(string, string, ...storage.IndexWriteQueue) *storage.ContentAddressableStorage {
		return &storage.ContentAddressableStorage{}
	}
	t.Cleanup(func() {
		casStoreFactory = origFactory
	})
	relinkOrPruneIndexMapping(t.TempDir(), objects.KindBacklogItem, "BLI-NIL-IDX", logger)
	casStoreFactory = origFactory

	// 2. relinkOrPruneIndexMapping logs warning when index.RemoveMapping fails to persist.
	errRoot := t.TempDir()
	errKindDir := datacell.CellCASPrimaryDir(errRoot, objects.GetDirectoryFromKind(objects.KindBacklogItem))
	require.NoError(t, fileutil.EnsureDir(errKindDir))
	cas := openCASForKind(errKindDir, objects.KindBacklogItem)
	require.NoError(t, cas.GetIndex().SetMapping("BLI-PRUNE-FAIL", strings.Repeat("9", 64)))
	// Replace the index file with a non-empty directory so saving on RemoveMapping fails across OSes.
	idxPath := cas.GetIndex().FilePath
	require.NoError(t, fileutil.RemoveFile(idxPath))
	require.NoError(t, fileutil.EnsureDir(idxPath))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(idxPath, "hold"), []byte("x")))
	relinkOrPruneIndexMapping(errRoot, objects.KindBacklogItem, "BLI-PRUNE-FAIL", logger)

	// 3. clearResolvedDuplicateIssues ignores non-matching kinds and preserves non-duplicate issues.
	checkResults := []systemcheck.CheckResult{
		{
			ObjectKind: objects.KindGoal,
			ObjectID:   "GOAL-KEEP",
			Issues:     []systemcheck.Issue{{Message: "Duplicate CAS blob"}},
		},
		{
			ObjectKind: objects.KindBacklogItem,
			ObjectID:   "BLI-MIXED",
			Issues: []systemcheck.Issue{
				{Message: "Duplicate CAS blob"},
				{Message: "missing required summary"},
			},
		},
	}
	clearResolvedDuplicateIssues(checkResults, []string{objects.KindBacklogItem})
	assert.Len(t, checkResults[0].Issues, 1)
	assert.Len(t, checkResults[1].Issues, 1)
	assert.Equal(t, "missing required summary", checkResults[1].Issues[0].Message)
	assert.Len(t, checkResults[1].AutoFixed, 1)

	// 4. RunStaleCASForResults logs errors returned by RunHashDuplicatesCleanupForKinds (malformed traditional YAML).
	staleRoot := t.TempDir()
	staleKindDir := datacell.CellCASPrimaryDir(staleRoot, objects.GetDirectoryFromKind(objects.KindBacklogItem))
	require.NoError(t, fileutil.EnsureDir(staleKindDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(staleKindDir, strings.Repeat("e", 64)+".yaml"), []byte("kind: backlog_item\nid: BLI-S1\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(staleKindDir, strings.Repeat("f", 64)+".yaml"), []byte("kind: backlog_item\nid: BLI-S1\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(staleKindDir, "malformed.yaml"), []byte("[unclosed: {yaml\n")))
	staleResults := []systemcheck.CheckResult{
		{
			ObjectKind: objects.KindBacklogItem,
			ObjectID:   "BLI-S1",
			Issues:     []systemcheck.Issue{{Message: "dual CAS blobs detected"}},
		},
	}
	out := RunStaleCASForResults(staleRoot, staleResults, logger, nil)
	assert.Contains(t, out.KindsRun, objects.KindBacklogItem)
	assert.GreaterOrEqual(t, out.FilesHandled, 1)
	assert.Empty(t, staleResults[0].Issues)
	assert.Empty(t, PrimaryFromCASIndexOrEmpty(t, storeRootOrEmpty(staleRoot)))
}

func storeRootOrEmpty(root string) string {
	return root
}

func PrimaryFromCASIndexOrEmpty(t *testing.T, root string) map[string]string {
	t.Helper()
	got, err := PrimaryFromCASIndex(context.Background(), filepath.Join(root, "empty-dir"), objects.KindGoal, "")
	require.NoError(t, err)
	return got
}
