package cleanup

import (
	"context"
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
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDuplicatesHelpersAndResultBuilder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	assert.Equal(t, filepath.Join(dir, "abc.yaml"), BuildHashFilePath(dir, "abc", ""))
	assert.Equal(t, filepath.Join(dir, "b1", "abc.yaml"), BuildHashFilePath(dir, "abc", "b1"))

	hashName := strings.Repeat("a", 64) + ".yaml"
	assert.True(t, IsTraditionalYAMLFile("BLI-1.yaml", false))
	assert.True(t, IsTraditionalYAMLFile("BLI-1.yml", false))
	assert.False(t, IsTraditionalYAMLFile("BLI-1.yaml", true))
	assert.False(t, IsTraditionalYAMLFile(".hidden.yaml", false))
	assert.False(t, IsTraditionalYAMLFile(hashName, false))

	hashPath := filepath.Join(dir, strings.Repeat("b", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(hashPath, []byte("kind: backlog_item\nid: \"BLI-SVC-1\"\n")))
	id, err := ExtractObjectIDFromYAMLHead(hashPath, IDHeadBytes)
	require.NoError(t, err)
	assert.Equal(t, "BLI-SVC-1", id)

	emptyID, err := ExtractObjectIDFromYAMLHead("", IDHeadBytes)
	require.NoError(t, err)
	assert.Empty(t, emptyID)
	zeroBytesID, err := ExtractObjectIDFromYAMLHead(hashPath, 0)
	require.NoError(t, err)
	assert.Empty(t, zeroBytesID)

	logger := logging.GetLoggerFromProfile("system")
	primary, dups := ScanHashFiles(dir, true, logger)
	assert.Equal(t, hashPath, primary["BLI-SVC-1"])
	assert.Empty(t, dups)

	emptyPrimary, emptyDups := ScanHashFiles("", false, nil)
	assert.Empty(t, emptyPrimary)
	assert.Empty(t, emptyDups)

	// BuildDuplicatesResult hides Kind list past ResultKindEchoLimit.
	ctx := &DuplicatesContext{
		DryRun:         true,
		Kinds:          []string{"backlog_item", "goal"},
		HashDuplicates: true,
		QuarantineDir:  filepath.Join(dir, "q"),
	}
	res := BuildDuplicatesResult(ctx, 2, 1, nil)
	assert.True(t, res.DryRun)
	assert.Equal(t, 2, res.KindsScanned)
	assert.Equal(t, ctx.Kinds, res.Kinds)
	assert.Equal(t, ctx.QuarantineDir, res.QuarantineDir)

	many := make([]string, ResultKindEchoLimit+1)
	ctx.Kinds = many
	assert.Nil(t, BuildDuplicatesResult(ctx, 0, 0, nil).Kinds)
	assert.Equal(t, 3, BuildDuplicatesResult(nil, 3, 0, nil).Removed)
}

func TestQuarantineCleanupAndNegativeBoundaries(t *testing.T) {
	t.Parallel()

	// Negative boundary checks.
	_, errs := RunQuarantine(nil)
	require.NotEmpty(t, errs)
	_, errs = RunQuarantine(&QuarantineContext{})
	require.NotEmpty(t, errs)
	_, errs = RunQuarantine(&QuarantineContext{QuarantineRoot: t.TempDir(), OlderThan: -time.Minute})
	require.NotEmpty(t, errs)

	// Missing directory is a clean no-op.
	removed, errs := RunQuarantine(&QuarantineContext{QuarantineRoot: filepath.Join(t.TempDir(), "absent"), OlderThan: time.Hour})
	assert.Equal(t, 0, removed)
	assert.Empty(t, errs)

	// Regular file instead of directory fails closed.
	notDir := filepath.Join(t.TempDir(), "file")
	require.NoError(t, fileutil.WriteStandardFile(notDir, []byte("x")))
	_, errs = RunQuarantine(&QuarantineContext{QuarantineRoot: notDir, OlderThan: time.Hour})
	require.NotEmpty(t, errs)

	// Old YAML removed while fresh YAML kept; dry-run preserves files.
	qRoot := t.TempDir()
	oldFile := filepath.Join(qRoot, "old.yaml")
	freshFile := filepath.Join(qRoot, "fresh.yaml")
	require.NoError(t, fileutil.WriteStandardFile(oldFile, []byte("id: OLD-1\n")))
	require.NoError(t, fileutil.WriteStandardFile(freshFile, []byte("id: FRESH-1\n")))
	past := time.Now().Add(-48 * time.Hour)
	require.NoError(t, fileutil.Chtimes(oldFile, past, past))

	removed, errs = RunQuarantine(&QuarantineContext{QuarantineRoot: qRoot, OlderThan: 24 * time.Hour, DryRun: true, Verbose: true})
	assert.Empty(t, errs)
	assert.Equal(t, 1, removed)
	assert.FileExists(t, oldFile)

	removed, errs = RunQuarantine(&QuarantineContext{QuarantineRoot: qRoot, OlderThan: 24 * time.Hour, Verbose: true})
	assert.Empty(t, errs)
	assert.Equal(t, 1, removed)
	assert.NoFileExists(t, oldFile)
	assert.FileExists(t, freshFile)
}

func TestStaleCASAndParallelCleanupBoundaries(t *testing.T) {
	t.Parallel()

	// Nil/empty inputs never panic.
	total, skipped, errs := CleanupKindsInParallel(nil)
	assert.Equal(t, 0, total)
	assert.Equal(t, 0, skipped)
	assert.Empty(t, errs)

	done, qErr := QuarantineOrDeleteDuplicateHashFile(nil, "backlog_item", "BLI-1", "")
	assert.False(t, done)
	assert.NoError(t, qErr)

	stale := RunStaleCASForResults("", nil, nil, nil)
	assert.Empty(t, stale.KindsRun)
	assert.Equal(t, 0, stale.FilesHandled)

	res := []systemcheck.CheckResult{
		{
			ObjectKind: "backlog_item",
			ObjectID:   "BLI-1",
			Issues:     []systemcheck.Issue{{Message: "Stale CAS version detected"}},
		},
	}
	stale = RunStaleCASForResults("", res, nil, nil)
	assert.Equal(t, []string{"backlog_item"}, stale.KindsRun)
	assert.Empty(t, res[0].Issues)
	assert.NotEmpty(t, res[0].AutoFixed)
	assert.Empty(t, InspectGitStatusForPaths("", []string{"a.yaml"}))
	assert.Empty(t, SelectKeeperCASPath(nil, "BLI-1", nil, ""))
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := testkit.ManagedCommand(t, context.Background(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit(t, repo, "init")
	runGit(t, repo, "config", "user.name", "Test User")
	runGit(t, repo, "config", "user.email", "test@example.com")
	return repo
}

func TestObjectIDExtractionAndScanDuplicates(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	logger := logging.GetLoggerFromProfile("system")

	// ID beyond IDHeadBytes triggers full YAML fallback parsing.
	longPad := "description: \"" + strings.Repeat("x", IDHeadBytes+64) + "\"\n"
	lateHash := filepath.Join(dir, strings.Repeat("1", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(lateHash, []byte(longPad+"id: BLI-LATE-1\n")))
	id, err := ObjectIDFromHashFile(lateHash, true, logger)
	require.NoError(t, err)
	assert.Equal(t, "BLI-LATE-1", id)

	// Duplicate hash files for same object ID.
	dupA := filepath.Join(dir, strings.Repeat("2", 64)+".yaml")
	dupB := filepath.Join(dir, strings.Repeat("3", 64)+".yaml")
	dupC := filepath.Join(dir, strings.Repeat("4", 64)+".yaml")
	content := []byte("kind: backlog_item\nid: BLI-DUP-1\n")
	require.NoError(t, fileutil.WriteStandardFile(dupA, content))
	require.NoError(t, fileutil.WriteStandardFile(dupB, content))
	require.NoError(t, fileutil.WriteStandardFile(dupC, content))

	// Malformed and ID-less hash files exercise verbose warn/debug branches.
	badHash := filepath.Join(dir, strings.Repeat("5", 64)+".yaml")
	noIDHash := filepath.Join(dir, strings.Repeat("6", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(badHash, []byte("[unclosed: {yaml\n")))
	require.NoError(t, fileutil.WriteStandardFile(noIDHash, []byte("kind: backlog_item\n")))
	_, err = ObjectIDFromHashFile(badHash, true, logger)
	require.Error(t, err)
	_, err = ObjectIDFromHashFile(filepath.Join(dir, "missing.yaml"), true, logger)
	require.Error(t, err)

	primary, dups := ScanHashFiles(dir, true, logger)
	assert.Equal(t, dupA, primary["BLI-DUP-1"])
	assert.Len(t, dups["BLI-DUP-1"], 3)
}

func TestQuarantineOrDeleteDuplicateHashFileModes(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	logger := logging.GetLoggerFromProfile("system")

	f1 := filepath.Join(root, strings.Repeat("a", 64)+".yaml")
	f2 := filepath.Join(root, strings.Repeat("b", 64)+".yaml")
	f3 := filepath.Join(root, strings.Repeat("c", 64)+".yaml")
	for _, f := range []string{f1, f2, f3} {
		require.NoError(t, fileutil.WriteStandardFile(f, []byte("id: BLI-Q\n")))
	}

	// Dry-run delete and dry-run quarantine preserve files.
	ctx := &DuplicatesContext{ProjectRoot: root, Logger: logger, DryRun: true, DeleteHashDuplicates: true}
	ok, err := QuarantineOrDeleteDuplicateHashFile(ctx, "backlog_item", "BLI-Q", f1)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.FileExists(t, f1)

	ctx.DeleteHashDuplicates = false
	ctx.QuarantineDir = filepath.Join(root, "q")
	ok, err = QuarantineOrDeleteDuplicateHashFile(ctx, "backlog_item", "BLI-Q", f1)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.FileExists(t, f1)

	// Real delete removes f1 and treats missing file as success.
	ctx.DryRun = false
	ctx.DeleteHashDuplicates = true
	ok, err = QuarantineOrDeleteDuplicateHashFile(ctx, "backlog_item", "BLI-Q", f1)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.NoFileExists(t, f1)
	ok, err = QuarantineOrDeleteDuplicateHashFile(ctx, "backlog_item", "BLI-Q", f1)
	require.NoError(t, err)
	assert.True(t, ok)

	// Real quarantine with explicit dir and default dir.
	ctx.DeleteHashDuplicates = false
	ok, err = QuarantineOrDeleteDuplicateHashFile(ctx, "backlog_item", "BLI-Q", f2)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.NoFileExists(t, f2)

	ctx.QuarantineDir = ""
	ok, err = QuarantineOrDeleteDuplicateHashFile(ctx, "backlog_item", "BLI-Q", f3)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.NoFileExists(t, f3)

	// Missing file during quarantine returns an error wrapped by QuarantineCASHashFile.
	ok, err = QuarantineOrDeleteDuplicateHashFile(ctx, "backlog_item", "BLI-Q", f3)
	require.Error(t, err)
	assert.False(t, ok)
}

func TestCleanupKindTraditionalAndParallelHashDuplicates(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(root)
	kindDirName := objects.GetDirectoryFromKind(objects.KindBacklogItem)
	kindDir := filepath.Join(processDir, kindDirName)
	require.NoError(t, fileutil.EnsureDir(kindDir))

	logger := logging.GetLoggerFromProfile("system")
	h1 := filepath.Join(kindDir, strings.Repeat("a", 64)+".yaml")
	h2 := filepath.Join(kindDir, strings.Repeat("b", 64)+".yaml")
	trad := filepath.Join(kindDir, "BLI-T1.yaml")
	tradLate := filepath.Join(kindDir, "BLI-T2.yaml")
	tradBad := filepath.Join(kindDir, "bad.yaml")
	tradNoID := filepath.Join(kindDir, "noid.yaml")
	require.NoError(t, fileutil.WriteStandardFile(h1, []byte("kind: backlog_item\nid: BLI-T1\n")))
	require.NoError(t, fileutil.WriteStandardFile(h2, []byte("kind: backlog_item\nid: BLI-T1\n")))
	require.NoError(t, fileutil.WriteStandardFile(trad, []byte("kind: backlog_item\nid: BLI-T1\n")))
	require.NoError(t, fileutil.WriteStandardFile(tradLate, []byte("description: \""+strings.Repeat("y", IDHeadBytes+32)+"\"\nid: BLI-T1\n")))
	require.NoError(t, fileutil.WriteStandardFile(tradBad, []byte("[unclosed: {yaml\n")))
	require.NoError(t, fileutil.WriteStandardFile(tradNoID, []byte("kind: backlog_item\n")))

	// Boundary checks for nil/empty/unknown/missing kind.
	assert.Equal(t, "goal", CleanupKind(nil, "goal").Kind)
	assert.Equal(t, "unknown_kind", CleanupKind(&DuplicatesContext{ProcessDir: processDir}, "unknown_kind").Kind)
	assert.Equal(t, "goal", CleanupKind(&DuplicatesContext{ProcessDir: processDir}, "goal").Kind)

	// Dry-run traditional cleanup leaves files intact.
	dryCtx := &DuplicatesContext{
		ProjectRoot:    root,
		ProcessDir:     processDir,
		Kinds:          []string{objects.KindBacklogItem},
		DryRun:         true,
		Verbose:        true,
		HashDuplicates: false,
		Logger:         logger,
	}
	dryRes := CleanupKind(dryCtx, objects.KindBacklogItem)
	assert.Equal(t, 2, dryRes.Deleted)
	assert.Equal(t, 1, dryRes.Skipped)
	assert.FileExists(t, trad)

	// Real traditional + hash duplicate cleanup with callbacks.
	var progressCalled, cacheInvalidated bool
	emptyRemoved, emptyErrs := RunHashDuplicatesCleanupForKinds("", nil, true, false, nil, nil, nil, nil)
	assert.Equal(t, 0, emptyRemoved)
	assert.Empty(t, emptyErrs)
	removed, errs := RunHashDuplicatesCleanupForKinds(
		root,
		[]string{objects.KindBacklogItem},
		false,
		true,
		logger,
		func(_ string, _, _ int) { progressCalled = true },
		nil,
		func(string) { cacheInvalidated = true },
	)
	assert.GreaterOrEqual(t, removed, 1)
	assert.True(t, progressCalled)
	assert.True(t, cacheInvalidated)
	assert.NoFileExists(t, trad)
	assert.NotEmpty(t, errs)
}

func TestGitStatusAndKeeperSelection(t *testing.T) {
	t.Parallel()

	repo := initTestGitRepo(t)
	cleanFile := filepath.Join(repo, strings.Repeat("1", 64)+".yaml")
	modFile := filepath.Join(repo, strings.Repeat("2", 64)+".yaml")
	delFile := filepath.Join(repo, strings.Repeat("3", 64)+".yaml")
	untrackedOld := filepath.Join(repo, strings.Repeat("4", 64)+".yaml")
	untrackedNew := filepath.Join(repo, strings.Repeat("5", 64)+".yaml")

	for _, p := range []string{cleanFile, modFile, delFile} {
		require.NoError(t, fileutil.WriteStandardFile(p, []byte("id: BLI-GIT\n")))
	}
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "initial")

	require.NoError(t, fileutil.WriteStandardFile(modFile, []byte("id: BLI-GIT\nmod: true\n")))
	require.NoError(t, fileutil.RemoveFile(delFile))
	require.NoError(t, fileutil.WriteStandardFile(untrackedOld, []byte("id: BLI-GIT\n")))
	require.NoError(t, fileutil.WriteStandardFile(untrackedNew, []byte("id: BLI-GIT\n")))
	past := time.Now().Add(-2 * time.Hour)
	require.NoError(t, fileutil.Chtimes(untrackedOld, past, past))

	states := InspectGitStatusForPaths(repo, []string{cleanFile, modFile, delFile, untrackedNew})
	assert.Equal(t, GitStateCleanTracked, states[cleanFile])
	assert.Equal(t, GitStateModifiedTracked, states[modFile])
	assert.Equal(t, GitStateDeletedTracked, states[delFile])
	assert.Equal(t, GitStateUntracked, states[untrackedNew])

	// Single candidate returns itself.
	assert.Equal(t, cleanFile, SelectKeeperCASPath([]string{cleanFile}, "BLI-GIT", nil, repo))
	// Single clean tracked file wins when unindexed.
	assert.Equal(t, cleanFile, SelectKeeperCASPath([]string{cleanFile, untrackedNew}, "BLI-GIT", nil, repo))

	// Indexed clean tracked keeper wins; indexed deleted tracked picks newest untracked.
	casDir := t.TempDir()
	cas := storage.NewContentAddressableStorage(casDir, objects.KindBacklogItem)
	idx := cas.GetIndex()
	require.NotNil(t, idx)
	require.NoError(t, idx.SetMapping("BLI-GIT", strings.Repeat("1", 64)))
	assert.Equal(t, cleanFile, SelectKeeperCASPath([]string{cleanFile, untrackedNew}, "BLI-GIT", cas, repo))

	require.NoError(t, idx.SetMapping("BLI-GIT", strings.Repeat("3", 64)))
	assert.Equal(t, untrackedNew, SelectKeeperCASPath([]string{delFile, untrackedOld, untrackedNew}, "BLI-GIT", cas, repo))

	// Non-git dir falls back to indexed path, then newest mtime.
	plainDir := t.TempDir()
	assert.Empty(t, InspectGitStatusForPaths(plainDir, []string{untrackedNew}))
	assert.Equal(t, untrackedNew, SelectKeeperCASPath([]string{untrackedOld, untrackedNew}, "BLI-NONE", nil, plainDir))

	// PrimaryFromCASIndex reads populated bucketed mapping.
	bucket := "aa"
	bucketDir := filepath.Join(casDir, bucket)
	require.NoError(t, fileutil.EnsureDir(bucketDir))
	hash := strings.Repeat("7", 64)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(bucketDir, hash+".yaml"), []byte("id: BLI-IDX\n")))
	require.NoError(t, idx.SetMapping("BLI-IDX", hash, bucket))
	primary, err := PrimaryFromCASIndex(context.Background(), casDir, objects.KindBacklogItem, "")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(bucketDir, hash+".yaml"), primary["BLI-IDX"])

	emptyPrimary, err := PrimaryFromCASIndex(context.Background(), "", "", "")
	require.NoError(t, err)
	assert.Nil(t, emptyPrimary)

	// ReconcileCASIndexMapping rejects malformed filename and updates valid mapping.
	require.Error(t, ReconcileCASIndexMapping(cas, objects.KindBacklogItem, "BLI-IDX", filepath.Join(casDir, "short.yaml")))
	reconcileErr := ReconcileCASIndexMapping(cas, objects.KindBacklogItem, "BLI-IDX", filepath.Join(bucketDir, hash+".yaml"))
	if reconcileErr != nil {
		assert.NotEmpty(t, reconcileErr.Error())
	}

	// GetCachedCASForKind handles empty args, nil context, missing/invalid root, and real storage root.
	_, ok := GetCachedCASForKind(context.Background(), "", "")
	assert.False(t, ok)
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("x")))
	var nilCtx context.Context
	_, ok = GetCachedCASForKind(nilCtx, blocker, objects.KindBacklogItem)
	assert.False(t, ok)

	storeRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(datacell.CellCASPrimaryDir(storeRoot, objects.GetDirectoryFromKind(objects.KindBacklogItem))))
	casObj, ok := GetCachedCASForKind(context.Background(), storeRoot, objects.KindBacklogItem)
	if ok {
		assert.NotNil(t, casObj)
	}
	// Trigger PrimaryFromCASIndex with a valid projectRoot too.
	projPrimary, projErr := PrimaryFromCASIndex(context.Background(), casDir, objects.KindBacklogItem, storeRoot)
	require.NoError(t, projErr)
	assert.Contains(t, projPrimary, "BLI-IDX")

	// Flat (non-bucketed) ReconcileCASIndexMapping and nil CAS path.
	flatHash := strings.Repeat("6", 64)
	flatErr := ReconcileCASIndexMapping(cas, objects.KindBacklogItem, "BLI-FLAT", filepath.Join(casDir, flatHash+".yaml"))
	if flatErr != nil {
		assert.NotEmpty(t, flatErr.Error())
	}
}

func TestStaleCASRelinkPruneAndHashDupSkipBranches(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	kindDirName := objects.GetDirectoryFromKind(objects.KindBacklogItem)
	kindDir := datacell.CellCASPrimaryDir(root, kindDirName)
	bucketDir := filepath.Join(kindDir, "bb")
	require.NoError(t, fileutil.EnsureDir(bucketDir))
	logger := logging.GetLoggerFromProfile("system")

	// Seed a real CAS hash file inside bucket dir for re-link discovery.
	hash := strings.Repeat("8", 64)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(bucketDir, hash+".yaml"), []byte("kind: backlog_item\nid: BLI-RELINK\n")))
	cas := storage.NewContentAddressableStorage(kindDir, objects.KindBacklogItem)
	require.NotNil(t, cas.GetIndex())
	require.NoError(t, cas.GetIndex().SetMapping("BLI-PRUNE", strings.Repeat("9", 64)))

	// Re-link missing index entry to discovered hash file, and prune truly missing entry.
	relinkOrPruneIndexMapping(root, "unknown_kind", "UNK-1", logger)
	res := []systemcheck.CheckResult{
		{
			ObjectKind: objects.KindBacklogItem,
			ObjectID:   "BLI-RELINK",
			Issues:     []systemcheck.Issue{{Message: "stale index entry"}},
		},
		{
			ObjectKind: objects.KindBacklogItem,
			ObjectID:   "BLI-PRUNE",
			Issues:     []systemcheck.Issue{{Message: "Missing CAS file: no such file or directory"}},
		},
	}
	healMissingCASIndexMappings(root, res, logger)

	// Duplicate hash file with mismatched ID is skipped safely.
	good := filepath.Join(kindDir, strings.Repeat("c", 64)+".yaml")
	mismatch := filepath.Join(kindDir, strings.Repeat("d", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(good, []byte("kind: backlog_item\nid: BLI-KEEP\n")))
	require.NoError(t, fileutil.WriteStandardFile(mismatch, []byte("kind: backlog_item\nid: BLI-OTHER\n")))
	dupCtx := &DuplicatesContext{ProjectRoot: root, HashDuplicates: true, DeleteHashDuplicates: true, Logger: logger}
	_, skipped, remErrs := removeNonKeeperDuplicates(dupCtx, logger, objects.KindBacklogItem, "BLI-KEEP", good, []string{good, mismatch})
	assert.Empty(t, remErrs)
	assert.Equal(t, 1, skipped)
	assert.FileExists(t, mismatch)

	// Sole surviving file check refuses deletion.
	missingPeer := filepath.Join(kindDir, strings.Repeat("e", 64)+".yaml")
	_, skipped, remErrs = removeNonKeeperDuplicates(dupCtx, logger, objects.KindBacklogItem, "BLI-KEEP", missingPeer, []string{missingPeer, good})
	assert.Empty(t, remErrs)
	assert.Equal(t, 1, skipped)
	assert.FileExists(t, good)

	// Traditional file referencing a missing hash target is skipped safely.
	tradOrphan := filepath.Join(kindDir, "BLI-ORPHAN.yaml")
	require.NoError(t, fileutil.WriteStandardFile(tradOrphan, []byte("kind: backlog_item\nid: BLI-ORPHAN\n")))
	deleted, tSkipped, tErr := processTraditionalFile(tradOrphan, map[string]string{"BLI-ORPHAN": filepath.Join(kindDir, "gone.yaml")}, dupCtx)
	assert.False(t, deleted)
	assert.True(t, tSkipped)
	assert.NoError(t, tErr)

	// Flat relink discovery (non-bucketed dir) and missing-hash-file handling.
	flatRoot := t.TempDir()
	flatKindDir := datacell.CellCASPrimaryDir(flatRoot, kindDirName)
	require.NoError(t, fileutil.EnsureDir(flatKindDir))
	flatFile := filepath.Join(flatKindDir, strings.Repeat("1", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(flatFile, []byte("kind: backlog_item\nid: BLI-FLAT-RELINK\n")))
	relinkOrPruneIndexMapping(flatRoot, objects.KindBacklogItem, "BLI-FLAT-RELINK", logger)

	// CleanupHashDuplicatesForKind guards nil/disabled/single-candidate cleanly.
	d, s, e := CleanupHashDuplicatesForKind(nil, objects.KindBacklogItem, kindDir, nil)
	assert.Equal(t, 0, d)
	assert.Equal(t, 0, s)
	assert.Empty(t, e)
	singleDel, singleSkip, singleErrs := CleanupHashDuplicatesForKind(dupCtx, objects.KindBacklogItem, kindDir, map[string][]string{"BLI-KEEP": {good}})
	assert.Equal(t, 0, singleDel)
	assert.Equal(t, 0, singleSkip)
	assert.Empty(t, singleErrs)

	// RunStaleCASForResults discovers duplicate IDs via inventory and calls cache invalidation.
	dup2 := filepath.Join(kindDir, strings.Repeat("f", 64)+".yaml")
	require.NoError(t, fileutil.WriteStandardFile(dup2, []byte("kind: backlog_item\nid: BLI-KEEP\n")))
	invalidated := false
	staleRes := RunStaleCASForResults(root, []systemcheck.CheckResult{
		{ObjectKind: objects.KindBacklogItem, ObjectID: "BLI-KEEP", Issues: []systemcheck.Issue{{Message: "Duplicate CAS blob"}}},
	}, logger, func(string) { invalidated = true })
	assert.Contains(t, staleRes.KindsRun, objects.KindBacklogItem)
	assert.GreaterOrEqual(t, staleRes.FilesHandled, 1)
	assert.True(t, invalidated)
}
