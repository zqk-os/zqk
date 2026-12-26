package cas

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observability"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

type stubCASObservabilityRecorder struct {
	enabled bool
	err     error
	calls   int
}

func (r *stubCASObservabilityRecorder) IsEnabled() bool { return r.enabled }
func (r *stubCASObservabilityRecorder) Record(_ string, _ observability.Builder) error {
	r.calls++
	return r.err
}

type stubMetricsStorageWithIDGen struct {
	useCAS    bool
	genID     string
	genErr    error
	createErr error
	created   int
}

func (s *stubMetricsStorageWithIDGen) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created++
	return nil
}
func (s *stubMetricsStorageWithIDGen) CASUsesContentAddressableStorage(_ string) bool {
	return s.useCAS
}
func (s *stubMetricsStorageWithIDGen) CASGenerateID(_ context.Context, _ string) (string, error) {
	return s.genID, s.genErr
}

func runGitInTempRepo(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, string(out))
}

func TestCASRecovery_AllBoundaryAndAdversarialPaths(t *testing.T) {
	root := t.TempDir()

	// Unknown kind fails closed across RecoverCASObject, RecoverCASKind, ValidateCASIndex.
	_, err := RecoverCASObject(context.Background(), root, "OBJ-1", "unknown_kind_xyz", nil, nil)
	require.Error(t, err)
	_, err = RecoverCASKind(context.Background(), root, "unknown_kind_xyz", nil, nil)
	require.Error(t, err)
	_, err = ValidateCASIndex(root, "unknown_kind_xyz")
	require.Error(t, err)

	_, casStore := openTestKindCASStore(t, root, "goals", "goal")

	// Object not in index -> skipped, no error.
	res, err := RecoverCASObject(context.Background(), root, "GOAL-MISSING-IDX", "goal", nil, casStore)
	require.NoError(t, err)
	require.Equal(t, "skipped", res.Action)

	// Traversal hash in index fails closed in RecoverCASObject, ValidateCASIndex, RecoverCASKind.
	require.NoError(t, casStore.GetIndex().SetMapping("GOAL-TRAV", "../escape"))
	_, err = RecoverCASObject(context.Background(), root, "GOAL-TRAV", "goal", nil, casStore)
	require.Error(t, err)
	issues, err := ValidateCASIndex(root, "goal")
	require.NoError(t, err)
	require.NotEmpty(t, issues)
	require.Error(t, issues[0].Error)

	// Cancelled context aborts RecoverCASKind immediately.
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = RecoverCASKind(cCtx, root, "goal", nil, nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestCASRecovery_IDBasedRecreateAndRemoval(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	kindDir, casStore := openTestKindCASStore(t, root, "goals", "goal")

	// 1. Corrupt ID-based YAML fails closed.
	corruptHash := hashHex([]byte("corrupt-expected"))
	require.NoError(t, casStore.GetIndex().SetMapping("GOAL-CORRUPT", corruptHash))
	require.NoError(t, fileutil.WriteFile(filepath.Join(kindDir, "GOAL-CORRUPT.yaml"), []byte(":\t:\n\t["), paths.FilePerm644))
	_, err := RecoverCASObject(context.Background(), root, "GOAL-CORRUPT", "goal", DefaultCASRecoveryOptions(logger), casStore)
	require.Error(t, err)

	// 2. Traversal objectID fails closed during ID-based lookup.
	require.NoError(t, casStore.GetIndex().SetMapping("../evil-id", corruptHash))
	_, err = RecoverCASObject(context.Background(), root, "../evil-id", "goal", DefaultCASRecoveryOptions(logger), casStore)
	require.Error(t, err)
	require.NoError(t, casStore.GetIndex().RemoveMapping("../evil-id"))

	// 3. Matching hash ID-based file recreates missing hash blob.
	normBytes, err := yaml.Marshal(map[string]any{"id": "GOAL-MATCH", "kind": "goal"})
	require.NoError(t, err)
	matchHash := calculateSHA256Hash(normBytes)
	require.NoError(t, casStore.GetIndex().SetMapping("GOAL-MATCH", matchHash))
	require.NoError(t, fileutil.WriteFile(filepath.Join(kindDir, "GOAL-MATCH.yaml"), normBytes, paths.FilePerm644))
	res, err := RecoverCASObject(context.Background(), root, "GOAL-MATCH", "goal", DefaultCASRecoveryOptions(logger), casStore)
	require.NoError(t, err)
	require.True(t, res.Success)
	require.Equal(t, "recreated", res.Action)

	// Already existing file requires no recovery.
	res, err = RecoverCASObject(context.Background(), root, "GOAL-MATCH", "goal", DefaultCASRecoveryOptions(logger), casStore)
	require.NoError(t, err)
	require.True(t, res.Success)

	// 4. Mismatched hash ID-based file triggers EnqueueIndexUpdate (error then success).
	staleHash := hashHex([]byte("stale-content"))
	require.NoError(t, casStore.GetIndex().SetMapping("GOAL-UPD", staleHash))
	require.NoError(t, fileutil.WriteFile(filepath.Join(kindDir, "GOAL-UPD.yaml"), []byte("id: GOAL-UPD\nkind: goal\n"), paths.FilePerm644))
	optsErr := DefaultCASRecoveryOptions(logger)
	optsErr.EnqueueIndexUpdate = func(_, _, _ string, _ *filecas.ContentAddressableStorage) error {
		return errors.New("enqueue fail")
	}
	_, err = RecoverCASObject(context.Background(), root, "GOAL-UPD", "goal", optsErr, casStore)
	require.Error(t, err)

	optsOK := DefaultCASRecoveryOptions(logger)
	optsOK.EnqueueIndexUpdate = func(_, _, _ string, _ *filecas.ContentAddressableStorage) error { return nil }
	res, err = RecoverCASObject(context.Background(), root, "GOAL-UPD", "goal", optsOK, casStore)
	require.NoError(t, err)
	require.True(t, res.Success)

	// 5. Missing file with RecreateFromIDBased=false, RemoveFromIndexIfMissing=false fails closed,
	//    and RecoverCASKind logs warning and continues.
	missHash := hashHex([]byte("gone-forever"))
	require.NoError(t, casStore.GetIndex().SetMapping("GOAL-GONE", missHash))
	noRecoverOpts := &CASRecoveryOptions{RecreateFromIDBased: false, RemoveFromIndexIfMissing: false, Logger: logger}
	results, err := RecoverCASKind(context.Background(), root, "goal", noRecoverOpts, nil)
	require.NoError(t, err)
	require.NotEmpty(t, results)

	// 6. RemoveFromIndexIfMissing=true removes mapping and saves.
	rmOpts := &CASRecoveryOptions{RecreateFromIDBased: false, RemoveFromIndexIfMissing: true, Logger: logger}
	res, err = RecoverCASObject(context.Background(), root, "GOAL-GONE", "goal", rmOpts, casStore)
	require.NoError(t, err)
	require.Equal(t, ConstStreamRemovedFromIndex, res.Action)
}

func TestCASCorruptionRepair_AndDuplicateInventory_Boundaries(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	// RepairCASHFilenameMismatch input validation & negative boundaries.
	_, err := RepairCASHFilenameMismatch(context.Background(), "", "goal", "G1", "/tmp/a.yaml", nil)
	require.Error(t, err)
	_, err = RepairCASHFilenameMismatch(context.Background(), root, "", "G1", "/tmp/a.yaml", nil)
	require.Error(t, err)
	_, err = RepairCASHFilenameMismatch(context.Background(), root, "goal", "", "/tmp/a.yaml", nil)
	require.Error(t, err)
	_, err = RepairCASHFilenameMismatch(context.Background(), root, "goal", "G1", "", nil)
	require.Error(t, err)
	_, err = RepairCASHFilenameMismatch(context.Background(), root, "goal", "G1", filepath.Join(root, "nope.yaml"), nil)
	require.Error(t, err)

	badExtPath := filepath.Join(root, "wrong.json")
	require.NoError(t, fileutil.WriteFile(badExtPath, []byte("id: G1\n"), paths.FilePerm644))
	_, err = RepairCASHFilenameMismatch(context.Background(), root, "goal", "G1", badExtPath, nil)
	require.Error(t, err)

	kindDir := makeTestKindDir(t, root, "goals")
	badHashPath := filepath.Join(kindDir, hashHex([]byte("wrong-name"))+".yaml")
	require.NoError(t, fileutil.WriteFile(badHashPath, []byte("id: G1\nkind: goal\n"), paths.FilePerm644))

	_, err = RepairCASHFilenameMismatch(context.Background(), root, "../bad", "G1", badHashPath, nil)
	require.Error(t, err)
	_, err = RepairCASHFilenameMismatch(context.Background(), root, "goal", "../bad", badHashPath, nil)
	require.Error(t, err)
	_, err = RepairCASHFilenameMismatch(context.Background(), root, "unknown_kind_abc", "G1", badHashPath, nil)
	require.Error(t, err)

	dryRes, err := RepairCASHFilenameMismatch(context.Background(), root, "goal", "G1", badHashPath, &CASCorruptionRepairOptions{DryRun: true})
	require.NoError(t, err)
	require.False(t, dryRes.Fixed)

	realRes, err := RepairCASHFilenameMismatch(context.Background(), root, "goal", "G1", badHashPath, &CASCorruptionRepairOptions{Logger: logger})
	require.NoError(t, err)
	require.True(t, realRes.Fixed)

	// Re-running on already repaired path is a no-op (filename matches content hash).
	noopRes, err := RepairCASHFilenameMismatch(context.Background(), root, "goal", "G1", realRes.NewFilePath, nil)
	require.NoError(t, err)
	require.False(t, noopRes.Fixed)

	// BatchRepairCASMismatch with nil context and cancelled context.
	var nilCtx context.Context
	batchRes, err := BatchRepairCASMismatch(nilCtx, root, []CASCorruptionRepairItem{{Kind: "goal", ObjectID: "G1", CorruptFilePath: realRes.NewFilePath}}, nil)
	require.NoError(t, err)
	require.Len(t, batchRes, 1)

	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = BatchRepairCASMismatch(cCtx, root, []CASCorruptionRepairItem{{Kind: "goal", ObjectID: "G1", CorruptFilePath: realRes.NewFilePath}}, nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestCASDuplicateInventory_AndQuarantineBoundaries(t *testing.T) {
	root := t.TempDir()
	var nilCtx context.Context
	// InventoryCASDuplicateIDs & QuarantineCASDuplicateLosers boundaries.
	require.Empty(t, DefaultCASDuplicateQuarantineDir(""))
	require.NotEmpty(t, DefaultCASDuplicateQuarantineDir(root))
	require.Nil(t, CASDuplicateIDInventoryPtr(CASDuplicateIDInventory{}))
	require.Equal(t, 0, InventoryCASDuplicateIDs(nilCtx, "").DuplicateCount)
	require.Equal(t, 0, InventoryCASDuplicateIDs(nilCtx, t.TempDir()).DuplicateCount)
	require.Empty(t, pickNewestCASPath([]string{filepath.Join(root, "does-not-exist.yaml")}))

	_, qErrs := QuarantineCASDuplicateLosers(nilCtx, "", "", "", false)
	require.NotEmpty(t, qErrs)
	qCount, qErrs := QuarantineCASDuplicateLosers(nilCtx, "goal", t.TempDir(), t.TempDir(), false)
	require.Empty(t, qErrs)
	require.Equal(t, 0, qCount)

	// Duplicate inventory across multiple dirs + destination collision timestamp + unwritable quarantine dir.
	dupRoot := t.TempDir()
	procDir := datacell.ProcessPrimaryDir(dupRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, "_internal"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, "readme.txt"), []byte("skip"), paths.FilePerm644))

	dupKindDir := filepath.Join(procDir, "goals")
	_, oldDup := writeCASTestHashFile(t, dupKindDir, "id: GOAL-DUP-B\nkind: goal\nv: 1\n")
	_, newDup := writeCASTestHashFile(t, dupKindDir, "id: GOAL-DUP-B\nkind: goal\nv: 2\n")
	seedCASTestHashFile(t, dupKindDir, "id: GOAL-DUP-A\nkind: goal\nv: 1\n")
	seedCASTestHashFile(t, dupKindDir, "id: GOAL-DUP-A\nkind: goal\nv: 2\n")
	reqKindDir := filepath.Join(procDir, "requirements")
	seedCASTestHashFile(t, reqKindDir, "id: REQ-DUP-1\nkind: requirement\nv: 1\n")
	seedCASTestHashFile(t, reqKindDir, "id: REQ-DUP-1\nkind: requirement\nv: 2\n")
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(oldDup, past, past))
	require.NoError(t, os.Chtimes(newDup, time.Now(), time.Now()))

	inv := InventoryCASDuplicateIDs(context.Background(), dupRoot)
	require.Equal(t, 3, inv.DuplicateCount)
	require.NotNil(t, CASDuplicateIDInventoryPtr(inv))
	require.Equal(t, "goals", inv.Hits[0].Dir)
	require.Equal(t, "GOAL-DUP-A", inv.Hits[0].ObjectID)
	require.Equal(t, "GOAL-DUP-B", inv.Hits[1].ObjectID)
	require.Equal(t, "requirements", inv.Hits[2].Dir)

	qRoot := t.TempDir()
	// Pre-populate collision file in quarantine dir so moveCASFileToQuarantine timestamps dest.
	collisionDir := filepath.Join(qRoot, "goal")
	require.NoError(t, fileutil.MkdirAll(collisionDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(collisionDir, filepath.Base(oldDup)), []byte("existing"), paths.FilePerm644))

	dryCnt, dryErrs := QuarantineCASDuplicateLosers(context.Background(), "goal", dupKindDir, qRoot, true)
	require.Empty(t, dryErrs)
	require.Equal(t, 2, dryCnt)

	movedCnt, movedErrs := QuarantineCASDuplicateLosers(context.Background(), "goal", dupKindDir, qRoot, false)
	require.Empty(t, movedErrs)
	require.Equal(t, 2, movedCnt)

	// Blocked quarantine root returns error.
	blocker := filepath.Join(dupRoot, "q-blocker")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("file"), paths.FilePerm644))
	require.Error(t, QuarantineCASHashFile(newDup, blocker, "goal"))
}

func TestCASOrphanGuard_Membrane_AndLiveResolve_Boundaries(t *testing.T) {
	// Non-git repo fails closed on CheckStagedDeletions.
	nonGit := t.TempDir()
	guard := NewCASOrphanGuard(nonGit)
	_, err := guard.CheckStagedDeletions()
	require.Error(t, err)

	// Missing .zqk/process returns nil, nil on CheckPackageIntegrity.
	res, err := guard.CheckPackageIntegrity()
	require.NoError(t, err)
	require.Nil(t, res)

	// CheckPackageIntegrity skips _internal, corrupt YAML, and id-less YAML, and detects orphan refs.
	procDir := filepath.Join(nonGit, paths.ProcessDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, "_internal"), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, "goals"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, "_internal", "cfg.yaml"), []byte("id: INTERNAL\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, "goals", "corrupt.yaml"), []byte(":\t:\n\t["), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, "goals", "noid.yaml"), []byte("title: missing-id\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, "goals", "valid.yaml"), []byte("id: GOAL-1\nrequirement_refs:\n  - REQ-ORPHAN\n"), paths.FilePerm644))
	res, err = guard.CheckPackageIntegrity()
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Equal(t, "REQ-ORPHAN", res[0].DeletedID)

	// Clean git repo with non-process deletion returns nil, nil.
	gitDir := t.TempDir()
	runGitInTempRepo(t, gitDir, "init")
	runGitInTempRepo(t, gitDir, "config", "user.email", "test@example.com")
	runGitInTempRepo(t, gitDir, "config", "user.name", "Test")
	readme := filepath.Join(gitDir, "README.md")
	require.NoError(t, fileutil.WriteFile(readme, []byte("hi\n"), paths.FilePerm644))
	runGitInTempRepo(t, gitDir, "add", "README.md")
	runGitInTempRepo(t, gitDir, "commit", "-m", "init")
	gitGuard := NewCASOrphanGuard(gitDir)
	stagedRes, err := gitGuard.CheckStagedDeletions()
	require.NoError(t, err)
	require.Empty(t, stagedRes)

	runGitInTempRepo(t, gitDir, "rm", "README.md")
	stagedRes, err = gitGuard.CheckStagedDeletions()
	require.NoError(t, err)
	require.Empty(t, stagedRes)

	// Criteria membrane validation negative boundaries.
	require.NoError(t, ValidateCriteriaBaseInstance("goal", nil))
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, nil))
	baseCrit := func(overrides map[string]any) map[string]any {
		m := map[string]any{
			objects.FieldKeyCategory:    "functional",
			objects.FieldKeyTitle:       "Valid criteria title",
			objects.FieldKeyDescription: "A sufficiently substantive description.",
			objects.FieldKeyStatus:      "originated",
		}
		for k, v := range overrides {
			m[k] = v
		}
		return m
	}
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(map[string]any{objects.FieldKeyTitle: ""})))
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(map[string]any{objects.FieldKeyTitle: "abc"})))
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(map[string]any{objects.FieldKeyTitle: "line1\nline2"})))
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(map[string]any{objects.FieldKeyTitle: "placeholder"})))
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(map[string]any{objects.FieldKeyDescription: ""})))
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(map[string]any{objects.FieldKeyDescription: "too short"})))
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(map[string]any{objects.FieldKeyDescription: "placeholder"})))
	require.Error(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(map[string]any{objects.FieldKeyStatus: "not_a_real_status"})))
	require.NoError(t, ValidateCriteriaBaseInstance(objects.KindCriteria, baseCrit(nil)))

	require.False(t, ShouldUseObjectDraftPlane("", "draft"))
	require.False(t, ShouldUseObjectDraftPlane("goal", ""))
	require.False(t, ShouldUseObjectDraftPlane(objects.KindAuditEvent, "draft"))

	// ResolveLiveCASFilePath & CachePathNeedsCASResolve boundaries.
	_, ok := ResolveLiveCASFilePath("", "goal", "G1")
	require.False(t, ok)
	_, ok = ResolveLiveCASFilePath(nonGit, "unknown_kind_xyz", "G1")
	require.False(t, ok)
	require.True(t, CachePathNeedsCASResolve(""))
	_, ok = ResolveLiveCASFilePathFromKindDir("", "goal", "G1")
	require.False(t, ok)
	liveDir := t.TempDir()
	liveCAS := openTestCASStore(t, liveDir, "goal")
	require.NoError(t, liveCAS.GetIndex().SetMapping("G-GHOST", hashHex([]byte("missing"))))
	_, ok = ResolveLiveCASFilePathFromKindDir(liveDir, "goal", "G-GHOST")
	require.False(t, ok)
	liveHash, livePath := writeCASTestHashFile(t, liveDir, "id: G-LIVE\nkind: goal\n")
	require.NoError(t, liveCAS.GetIndex().SetMapping("G-LIVE", liveHash))
	resolvedPath, ok := ResolveLiveCASFilePathFromKindDir(liveDir, "goal", "G-LIVE")
	require.True(t, ok)
	require.Equal(t, livePath, resolvedPath)
	require.False(t, CachePathNeedsCASResolve(livePath))
}

func TestCASMetrics_RecorderErrorsAndCollectorFallbacks(t *testing.T) {
	// Exercise disabled-recording early-return branches on a fresh CASMetrics.
	mDisabled := &CASMetrics{}
	mDisabled.RecordCreate(time.Millisecond, nil)
	mDisabled.RecordRead(time.Millisecond, nil)
	mDisabled.RecordUpdate(time.Millisecond, nil)
	mDisabled.RecordDelete(time.Millisecond, nil)
	mDisabled.RecordSetMapping(time.Millisecond, nil, false)
	mDisabled.RecordRemoveMapping(time.Millisecond, nil)
	mDisabled.RecordIndexLoad(time.Millisecond, nil, 1)
	mDisabled.RecordIndexSave(time.Millisecond, nil, 1)
	mDisabled.RecordIndexReload()
	mDisabled.RecordIndexMerge(1)
	mDisabled.RecordIndexLockContention(time.Millisecond)
	mDisabled.RecordIndexFileLock(true, time.Millisecond)
	mDisabled.RecordOrphanCleanupBatch(time.Millisecond, 1, 1, 0)

	// Enable recording and attach an error-returning observability.Recorder.
	t.Setenv(zqkenv.TestMetricsRecording().Name(), "1")
	metricsrecording.EnterAllowRecording()
	defer metricsrecording.LeaveAllowRecording()

	rec := &stubCASObservabilityRecorder{enabled: true, err: errors.New("recorder boom")}
	m := &CASMetrics{recorder: rec}
	m.RecordCreate(5*time.Millisecond, nil)
	m.RecordRead(6*time.Millisecond, nil)
	m.RecordDelete(7*time.Millisecond, nil)
	m.RecordSetMapping(8*time.Millisecond, nil, false)
	m.RecordRemoveMapping(9*time.Millisecond, nil)
	m.RecordIndexLoad(10*time.Millisecond, nil, 5)
	m.RecordIndexSave(11*time.Millisecond, nil, 5)
	require.GreaterOrEqual(t, rec.calls, 7)

	// buildListingIndexOperationMetric with non-nil error.
	b := buildListingIndexOperationMetric("save", time.Millisecond, errors.New("idx err"), map[string]any{"k": "v"})
	require.NotNil(t, b)

	// CASMetricsCollector fallback duration calculation when MaxIndexTime == 0 + idGenerator paths.
	ResetObjectStorageMetrics()
	gm := GetObjectStorageMetrics()
	gm.RecordCreate(2*time.Millisecond, nil)
	gm.RecordRead(5*time.Millisecond, nil)
	gm.RecordUpdate(1*time.Millisecond, nil)
	gm.RecordDelete(9*time.Millisecond, nil)

	now := time.Now().UTC()
	secCtx := pkgctx.NewSystemSecurityContext()

	storeOK := &stubMetricsStorageWithIDGen{useCAS: false, genID: "CMD-GEN-1"}
	collector := NewCASMetricsCollector(storeOK)
	id, err := collector.CollectMetrics(context.Background(), secCtx, now.Add(-time.Minute), now)
	require.NoError(t, err)
	require.Equal(t, "CMD-GEN-1", id)

	storeGenErr := &stubMetricsStorageWithIDGen{useCAS: false, genErr: errors.New("gen failed")}
	id2, err := NewCASMetricsCollector(storeGenErr).CollectMetrics(context.Background(), secCtx, now.Add(-time.Minute), now)
	require.NoError(t, err)
	require.NotEmpty(t, id2)

	storeCreateErr := &stubMetricsStorageWithIDGen{useCAS: true, createErr: errors.New("create failed")}
	_, err = NewCASMetricsCollector(storeCreateErr).CollectMetrics(context.Background(), secCtx, now.Add(-time.Minute), now)
	require.Error(t, err)

	// CASMetricsAsyncCollector Disable/Enable/callback/Stop idempotency.
	collections, metricsCount := collector.GetCASCollectorStats()
	require.GreaterOrEqual(t, collections, int64(1))
	require.GreaterOrEqual(t, metricsCount, int64(1))
	asyncCollector := NewObjectStorageMetricsAsyncCollector(storeOK)
	asyncCollector.Disable()
	require.NoError(t, asyncCollector.CollectMetricsAsync(context.Background(), secCtx, now.Add(-time.Minute), now, nil))
	asyncCollector.Enable()
	cbCh := make(chan string, 1)
	require.NoError(t, asyncCollector.CollectMetricsAsync(context.Background(), secCtx, now.Add(-time.Minute), now, func(metricID string, cbErr error) {
		if cbErr == nil {
			cbCh <- metricID
		}
	}))
	require.Equal(t, "CMD-GEN-1", <-cbCh)
	asyncCollector.Stop()
	asyncCollector.Stop()
}
