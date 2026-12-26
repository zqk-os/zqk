package storage

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

type wave5StubStorage struct {
	ObjectStorageProvider
	objs   map[string]map[string]any
	listFn func(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error)
	err    error
}

func (s *wave5StubStorage) Create(_ context.Context, _ *SecurityContext, obj map[string]any) error {
	if s.err != nil {
		return s.err
	}
	if s.objs == nil {
		s.objs = make(map[string]map[string]any)
	}
	id, _ := obj[objects.FieldKeyID].(string)
	s.objs[id] = obj
	return nil
}

func (s *wave5StubStorage) Read(_ context.Context, _ *SecurityContext, id string) (map[string]any, error) {
	if s.err != nil {
		return nil, s.err
	}
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, ErrObjectNotFound
}

func (s *wave5StubStorage) List(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return &QueryResult{}, nil
}

func TestStorageWave5_DependentsLookup_RegistryInferAndExtract(t *testing.T) {
	reg := NewReferenceDependencyRegistry()
	reg.Register("", "ignored")
	reg.Register("custom_target")
	reg.Register("custom_target", "", "kind_a", "kind_a", "kind_b")
	assert.Equal(t, []string{"kind_a", "kind_b"}, reg.GetReferencingKinds("custom_target"))
	assert.Nil(t, reg.GetReferencingKinds(""))
	var nilReg *ReferenceDependencyRegistry
	assert.Nil(t, nilReg.GetReferencingKinds("custom_target"))

	assert.Equal(t, "", InferKindFromID(""))
	assert.Equal(t, objects.KindCriteria, InferKindFromID("zqk:kernel:criteria:CRIT-001"))
	assert.Equal(t, "", InferKindFromID("ZZZUNKNOWN-99999"))

	assert.Nil(t, ExtractReferenceIDs(""))
	assert.Equal(t, []string{"REQ-1"}, ExtractReferenceIDs("REQ-1"))
	assert.Equal(t, []string{"REQ-1", "REQ-2"}, ExtractReferenceIDs([]any{"REQ-1", "", 123, "REQ-2"}))
	assert.Equal(t, []string{"REQ-3"}, ExtractReferenceIDs([]string{"REQ-3"}))
	assert.Nil(t, ExtractReferenceIDs(999))
	assert.False(t, hasDraftPlaneRoot(""))
	assert.Empty(t, appendDraftPlaneDependentsForKind(nil, "REQ-1", objects.KindCriteria, map[string]struct{}{}, nil, nil))
}

func TestStorageWave5_DependentsLookup_StubScanAndDraftPlane(t *testing.T) {
	ctx := context.Background()
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	assert.Nil(t, DependentsForID(ctx, nil, ""))
	assert.Nil(t, DependentsForID(canceledCtx, nil, "REQ-1"))

	// Stub storage fallback scan exercises appendCASDependentsForKind & BindValidationLookups.
	stub := &wave5StubStorage{
		objs: map[string]map[string]any{
			"REQ-W5-1": {objects.FieldKeyID: "REQ-W5-1", objects.FieldKeyStatus: objects.ObjectStatusActive},
		},
		listFn: func(_ context.Context, _ *SecurityContext, _ *StorageContext, f ListFilter) (*QueryResult, error) {
			if f.Kind == objects.KindCriteria {
				return &QueryResult{Objects: []map[string]any{
					{objects.FieldKeyID: "", "requirement_ref": "REQ-W5-1"},
					{objects.FieldKeyID: "CRI-W5-1", "requirement_ref": "REQ-W5-1"},
					{objects.FieldKeyID: "CRI-W5-1", "requirement_ref": "REQ-W5-1"},
					{objects.FieldKeyID: "CRI-W5-2", "requirement_ref": "REQ-OTHER"},
				}}, nil
			}
			return &QueryResult{}, nil
		},
	}
	deps := DependentsForID(ctx, stub, "zqk:kernel:requirement:REQ-W5-1")
	assert.Empty(t, deps)
	deps = DependentsForID(ctx, stub, "REQ-W5-1")
	assert.Contains(t, deps, "CRI-W5-1")

	BindValidationLookups(nil, ctx, stub, pkgctx.NewSystemSecurityContext())
	opts := &validation.ValidationOptions{}
	BindValidationLookups(opts, ctx, nil, pkgctx.NewSystemSecurityContext())
	BindValidationLookups(opts, ctx, stub, pkgctx.NewSystemSecurityContext())
	status, err := opts.ObjectStatusLookup("REQ-W5-1")
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusActive, status)
	_, err = opts.ObjectStatusLookup("REQ-MISSING")
	require.Error(t, err)
	assert.Contains(t, opts.DependentsLookup("REQ-W5-1"), "CRI-W5-1")

	// Draft-plane augmentation with FileObjectStorage and ready reverse-reference index.
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fos, err := NewFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, RunProjectTestTeardown(TempProjectTeardown(tmpDir, fos)))
	})

	revIdx := GetReverseReferenceIndexForProject(tmpDir)
	revIdx.isReady.Store(true)

	activeDraft := ObjectDraftPlanePath(tmpDir, objects.KindCriteria, "CRI-DRAFT-1")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(activeDraft)))
	require.NoError(t, fileutil.WriteFile(activeDraft, []byte("id: CRI-DRAFT-1\nkind: criteria\nstatus: draft\nrequirement_ref: REQ-W5-DRAFT\n"), paths.FilePerm644))

	archivedDraft := ObjectDraftPlanePath(tmpDir, objects.KindCriteria, "CRI-DRAFT-ARCH")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(archivedDraft)))
	require.NoError(t, fileutil.WriteFile(archivedDraft, []byte("id: CRI-DRAFT-ARCH\nkind: criteria\nstatus: archived\nrequirement_ref: REQ-W5-DRAFT\n"), paths.FilePerm644))

	gotDraftDeps := DependentsForID(ctx, fos, "REQ-W5-DRAFT")
	assert.Contains(t, gotDraftDeps, "CRI-DRAFT-1")
	assert.NotContains(t, gotDraftDeps, "CRI-DRAFT-ARCH")
}

func TestStorageWave5_DirectoryLocationValidator_AllBranches(t *testing.T) {
	// Restricted external brain directories rejected.
	for _, badPath := range []string{"/tmp/.gemini/state.yaml", "/tmp/.ide/task.yaml", "/tmp/.claude/plan.yaml"} {
		require.Error(t, ValidateObjectFileLocation(badPath, objects.KindGoal))
	}

	// Unknown kind accepted (no expected directory).
	require.NoError(t, ValidateObjectFileLocation("/tmp/anywhere/file.yaml", "unknown_kind_wave5"))

	// Valid flat and deep bucketed paths accepted; wrong directory rejected.
	reqDir := objects.GetDirectoryFromKind(objects.KindRequirement)
	require.NoError(t, ValidateObjectFileLocation(filepath.Join("/tmp/proj", reqDir, "REQ-1.yaml"), objects.KindRequirement))
	require.NoError(t, ValidateObjectFileLocation(filepath.Join("/tmp/proj", objects.GetDirectoryFromKind(objects.KindAuditEvent), "2026-03", "AUD-1.yaml"), objects.KindAuditEvent))
	require.Error(t, ValidateObjectFileLocation("/tmp/proj/wrong_folder/REQ-1.yaml", objects.KindRequirement))

	// FindMisplacedObjectFiles: missing process dir returns error.
	_, err := FindMisplacedObjectFiles(t.TempDir())
	require.Error(t, err)

	// Populated process dir covering _internal skip, appledouble, non-yaml, hidden, broken link, indented kind, valid, misplaced.
	root := t.TempDir()
	procDir := datacell.ProcessPrimaryDir(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(procDir, "_internal")))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, "_internal", "ignored.yaml"), []byte("kind: requirement\n"), paths.FilePerm644))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(procDir, reqDir)))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, reqDir, "._appledouble.yaml"), []byte("kind: requirement\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, reqDir, "notes.txt"), []byte("kind: requirement\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, reqDir, ".hashes.yaml"), []byte("kind: requirement\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, reqDir, "no_top_kind.yaml"), []byte("examples: |\n  kind: goal\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, reqDir, "REQ-OK.yaml"), []byte("id: REQ-OK\nkind: requirement\n"), paths.FilePerm644))
	require.NoError(t, os.Symlink(filepath.Join(root, "dangling-target"), filepath.Join(procDir, reqDir, "broken.yaml")))

	goalsDir := objects.GetDirectoryFromKind(objects.KindGoal)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(procDir, goalsDir)))
	misplacedFile := filepath.Join(procDir, goalsDir, "REQ-WRONG.yaml")
	require.NoError(t, fileutil.WriteFile(misplacedFile, []byte("id: REQ-WRONG\nkind: requirement\n"), paths.FilePerm644))

	misplaced, err := FindMisplacedObjectFiles(root)
	require.NoError(t, err)
	assert.Equal(t, []string{misplacedFile}, misplaced[objects.KindRequirement])
}

func TestStorageWave5_DocEntryIntegrity_ContainmentAndValidation(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.md")
	require.NoError(t, fileutil.WriteFile(outsideFile, []byte("secret"), paths.FilePerm600))

	// ResolveContainedDocEntryPath edge cases.
	_, err := ResolveContainedDocEntryPath("", "docs/a.md")
	require.ErrorIs(t, err, ErrDocPathOutsideRoot)
	_, err = ResolveContainedDocEntryPath(root, "")
	require.ErrorIs(t, err, ErrDocPathOutsideRoot)
	_, err = ResolveContainedDocEntryPath(filepath.Join(root, "no-such-root"), "docs/a.md")
	require.ErrorIs(t, err, ErrDocPathOutsideRoot)
	_, err = ResolveContainedDocEntryPath(root, "../../etc/passwd")
	require.ErrorIs(t, err, ErrDocPathOutsideRoot)

	// Non-existent target inside valid root resolves without error.
	missingResolved, err := ResolveContainedDocEntryPath(root, "docs/future.md")
	require.NoError(t, err)
	assert.Contains(t, missingResolved, "future.md")

	// Symlink escaping root rejected.
	docsDir := filepath.Join(root, "docs")
	require.NoError(t, fileutil.EnsureDir(docsDir))
	escapeLink := filepath.Join(docsDir, "escape.md")
	require.NoError(t, os.Symlink(outsideFile, escapeLink))
	_, err = ResolveContainedDocEntryPath(root, "docs/escape.md")
	require.ErrorIs(t, err, ErrDocPathOutsideRoot)

	// Direct isDocPathContainedWithinRoot checks (missing root fallback, missing target, symlink escape, lexical escape).
	assert.False(t, isDocPathContainedWithinRoot(root, outsideFile))
	assert.True(t, isDocPathContainedWithinRoot(filepath.Join(root, "missing-root"), filepath.Join(root, "missing-root", "a.md")))
	assert.False(t, isDocPathContainedWithinRoot(root, escapeLink))

	// ComputeFileIntegrity error on missing file.
	_, _, err = ComputeFileIntegrity(filepath.Join(root, "missing.md"))
	require.Error(t, err)
}

func TestStorageWave5_DocEntryIntegrity_ViolationMatrix(t *testing.T) {
	root := t.TempDir()
	docsDir := filepath.Join(root, "docs")
	require.NoError(t, fileutil.EnsureDir(docsDir))
	docFile := filepath.Join(docsDir, "guide.md")
	require.NoError(t, fileutil.WriteFile(docFile, []byte("# Guide\nhello world\n"), paths.FilePerm644))

	hash, size, err := ComputeFileIntegrity(docFile)
	require.NoError(t, err)

	// 1. Empty path -> DOC_TARGET_MISSING.
	v := ValidateDocEntryIntegrity(root, map[string]any{objects.FieldKeyID: "DOC-1"})
	require.Len(t, v, 1)
	assert.Equal(t, DocIntegrityCodeTargetMissing, v[0].Code)

	// 2. Escaping path -> DOC_TARGET_UNREADABLE.
	v = ValidateDocEntryIntegrity(root, map[string]any{objects.FieldKeyID: "DOC-2", objects.FieldKeyPath: "../../escape.md"})
	require.Len(t, v, 1)
	assert.Equal(t, DocIntegrityCodeTargetUnreadable, v[0].Code)

	// 3. Missing file -> DOC_TARGET_MISSING.
	v = ValidateDocEntryIntegrity(root, map[string]any{objects.FieldKeyID: "DOC-3", objects.FieldKeyPath: "docs/missing.md"})
	require.Len(t, v, 1)
	assert.Equal(t, DocIntegrityCodeTargetMissing, v[0].Code)

	// 4. Directory target -> DOC_TARGET_UNREADABLE.
	v = ValidateDocEntryIntegrity(root, map[string]any{objects.FieldKeyID: "DOC-4", objects.FieldKeyPath: "docs"})
	require.Len(t, v, 1)
	assert.Equal(t, DocIntegrityCodeTargetUnreadable, v[0].Code)

	// 5. Published without hash -> DOC_UNSEALED_PUBLISHED.
	v = ValidateDocEntryIntegrity(root, map[string]any{
		objects.FieldKeyID:     "DOC-5",
		objects.FieldKeyPath:   "docs/guide.md",
		objects.FieldKeyStatus: "published",
	})
	require.Len(t, v, 1)
	assert.Equal(t, DocIntegrityCodeUnsealedPublished, v[0].Code)

	// 6. Hash and size mismatch (exercises int/int64/float64 extraction).
	v = ValidateDocEntryIntegrity(root, map[string]any{
		objects.FieldKeyID:     "DOC-6",
		objects.FieldKeyPath:   "docs/guide.md",
		objects.FieldKeyStatus: "active",
		"content_hash":         "deadbeef",
		"content_size":         float64(size + 99),
	})
	require.Len(t, v, 2)
	assert.Equal(t, DocIntegrityCodeHashMismatch, v[0].Code)
	assert.Equal(t, DocIntegrityCodeSizeMismatch, v[1].Code)

	// 7. Valid sealed doc with int and int64 content_size -> 0 violations.
	assert.Empty(t, ValidateDocEntryIntegrity(root, map[string]any{
		objects.FieldKeyID:     "DOC-7",
		objects.FieldKeyPath:   "docs/guide.md",
		objects.FieldKeyStatus: "published",
		"content_hash":         hash,
		"content_size":         int(size),
	}))
	assert.Equal(t, size, extractDocIntegrityMeta(map[string]any{"content_size": size}).expectedSize)
}

func TestStorageWave5_DSIAStorage_CRUDTransactionsAndErrors(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	defaultProv := NewDSIAStorageProvider()
	assert.Equal(t, paths.ProcessDir, defaultProv.baseDir)

	baseDir := filepath.Join(t.TempDir(), "dsia")
	prov := NewDSIAStorageProvider(baseDir)

	// Missing baseDir Read/Delete/Move/Rename return ErrObjectNotFound.
	_, err := prov.Read(ctx, secCtx, "OBJ-MISSING")
	require.ErrorIs(t, err, ErrObjectNotFound)
	require.ErrorIs(t, prov.Delete(ctx, secCtx, "OBJ-MISSING", false), ErrObjectNotFound)
	require.ErrorIs(t, prov.Move(ctx, secCtx, "OBJ-MISSING", "goal", false), ErrObjectNotFound)
	require.ErrorIs(t, prov.Rename(ctx, secCtx, "OBJ-MISSING", "OBJ-NEW", false), ErrObjectNotFound)

	// AtomicWriteFile failure when parent path is a file.
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644))
	require.Error(t, prov.AtomicWriteFile(filepath.Join(blocker, "child.yaml"), []byte("a"), paths.FilePerm644))

	// Create validation errors & happy path.
	require.Error(t, prov.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "OBJ-1"}))
	require.Error(t, prov.Create(ctx, secCtx, map[string]any{objects.FieldKeyKind: "goal"}))
	require.NoError(t, prov.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "OBJ-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "One"}))
	require.Error(t, prov.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "OBJ-1", objects.FieldKeyKind: "goal"}))

	// Update validation errors & happy path.
	require.Error(t, prov.Update(ctx, secCtx, "OBJ-1", map[string]any{objects.FieldKeyID: "OBJ-1"}))
	require.Error(t, prov.Update(ctx, secCtx, "OBJ-NOPE", map[string]any{objects.FieldKeyID: "OBJ-NOPE", objects.FieldKeyKind: "goal"}))
	require.NoError(t, prov.Update(ctx, secCtx, "OBJ-1", map[string]any{objects.FieldKeyID: "OBJ-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "Updated"}))

	// Move, Rename, Count, Exists, Shutdown.
	require.NoError(t, prov.Move(ctx, secCtx, "OBJ-1", "requirement", false))
	require.NoError(t, prov.Rename(ctx, secCtx, "OBJ-1", "OBJ-1R", false))
	ok, err := prov.Exists(ctx, secCtx, "OBJ-1R")
	require.NoError(t, err)
	assert.True(t, ok)
	cnt, err := prov.Count(ctx, secCtx, ListFilter{Kind: "requirement"})
	require.NoError(t, err)
	assert.Equal(t, 1, cnt)
	require.NoError(t, prov.Shutdown(ctx))
}

func TestStorageWave5_DSIAStorage_TransactionCommitAndRollbackEdges(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	prov := NewDSIAStorageProvider(filepath.Join(t.TempDir(), "dsia-tx"))
	require.NoError(t, prov.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "Seed"}))
	require.NoError(t, prov.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G-DEL", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "ToDelete"}))

	// Rollback makes transaction inactive.
	txRB, err := prov.BeginTransaction(ctx)
	require.NoError(t, err)
	require.Error(t, txRB.Create(ctx, secCtx, map[string]any{objects.FieldKeyKind: "goal"}))
	require.NoError(t, txRB.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G-TMP", objects.FieldKeyKind: "goal"}))
	gotStaged, err := txRB.Read(ctx, secCtx, "G-TMP")
	require.NoError(t, err)
	assert.Equal(t, "G-TMP", gotStaged[objects.FieldKeyID])
	gotProv, err := txRB.Read(ctx, secCtx, "G-1")
	require.NoError(t, err)
	assert.Equal(t, "Seed", gotProv[objects.FieldKeyTitle])
	require.NoError(t, txRB.Delete(ctx, secCtx, "G-TMP", false))
	_, err = txRB.Read(ctx, secCtx, "G-TMP")
	require.ErrorIs(t, err, ErrObjectNotFound)
	require.NoError(t, txRB.Rollback(ctx))
	require.Error(t, txRB.Rollback(ctx))

	// Commit happy path (delete + update + create).
	txOK, err := prov.BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, txOK.Delete(ctx, secCtx, "G-DEL", false))
	require.NoError(t, txOK.Update(ctx, secCtx, "G-1", map[string]any{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "SeedV2"}))
	require.NoError(t, txOK.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G-2", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "New"}))
	require.NoError(t, txOK.Commit(ctx))
	require.Error(t, txOK.Commit(ctx))

	// Commit error branches: delete missing, staged missing id, staged update missing kind, staged create missing kind.
	txBadDel, err := prov.BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, txBadDel.Delete(ctx, secCtx, "NO-SUCH-ID", false))
	require.Error(t, txBadDel.Commit(ctx))

	txNoID, err := prov.BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, txNoID.Update(ctx, secCtx, "G-1", map[string]any{objects.FieldKeyKind: "goal"}))
	require.Error(t, txNoID.Commit(ctx))

	txBadUpd, err := prov.BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, txBadUpd.Update(ctx, secCtx, "G-1", map[string]any{objects.FieldKeyID: "G-1"}))
	require.Error(t, txBadUpd.Commit(ctx))

	txBadCreate, err := prov.BeginTransaction(ctx)
	require.NoError(t, err)
	require.NoError(t, txBadCreate.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "G-NOKIND"}))
	require.Error(t, txBadCreate.Commit(ctx))
}

func TestStorageWave5_DSIAStorageQuery_ListSearchAggregateAndGraph(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	baseDir := filepath.Join(t.TempDir(), "dsia-q")
	prov := NewDSIAStorageProvider(baseDir)

	require.NoError(t, prov.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:    "G-TARGET",
		objects.FieldKeyKind:  "goal",
		objects.FieldKeyTitle: "Alpha",
	}))
	require.NoError(t, prov.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:    "R-SRC",
		objects.FieldKeyKind:  "requirement",
		objects.FieldKeyTitle: "Alpha Requirement",
		"priority":            1,
		"goal_ref":            "G-TARGET",
		"extra_refs":          []any{"G-TARGET", 42, "MISSING-ID"},
		"other_field":         "ignored",
	}))

	// Add non-yaml, subdir, broken symlink, and invalid YAML to exercise List skip branches.
	goalsDir := filepath.Join(baseDir, "goals")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(goalsDir, "nested")))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalsDir, "readme.txt"), []byte("x"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(goalsDir, "corrupt.yaml"), []byte(":::bad:::\n\t["), paths.FilePerm644))
	require.NoError(t, os.Symlink(filepath.Join(baseDir, "dangling"), filepath.Join(goalsDir, "dangling.yaml")))

	// List all kinds and missing kind.
	allRes, err := prov.List(ctx, secCtx, nil, ListFilter{})
	require.NoError(t, err)
	assert.Len(t, allRes.Objects, 2)
	emptyRes, err := prov.Query(ctx, secCtx, nil, Query{Kind: "nonexistent_kind"})
	require.NoError(t, err)
	assert.Empty(t, emptyRes.Objects)

	// Search exact + substring scoring with single kind and all kinds.
	searchRes, err := prov.Search(ctx, secCtx, nil, SearchQuery{Query: "alpha"})
	require.NoError(t, err)
	assert.Equal(t, 2, searchRes.TotalCount)
	singleKindRes, err := prov.Search(ctx, secCtx, nil, SearchQuery{Query: "alpha", Kinds: []string{"goal"}})
	require.NoError(t, err)
	assert.Equal(t, 1, singleKindRes.TotalCount)

	// Aggregate with explicit alias, derived alias with field, and default function.
	aggRes, err := prov.Aggregate(ctx, secCtx, nil, ListFilter{}, []Aggregation{
		{Function: AggregationCount, Alias: "explicit"},
		{Function: AggregationCount, Field: "status"},
		{Function: AggregationFunction("custom")},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, aggRes.Aggregations["explicit"])
	assert.Equal(t, 2, aggRes.Aggregations["count_status"])
	assert.Equal(t, 2, aggRes.Aggregations["custom"])

	// GetRelated, GetNeighbors, GetPath (success & errors).
	rel, err := prov.GetRelated(ctx, secCtx, "R-SRC", "goal_ref", 1)
	require.NoError(t, err)
	assert.NotEmpty(t, rel)
	_, err = prov.GetRelated(ctx, secCtx, "NO-SUCH", "", 1)
	require.Error(t, err)

	neighbors, err := prov.GetNeighbors(ctx, secCtx, "R-SRC", "out")
	require.NoError(t, err)
	assert.NotEmpty(t, neighbors)

	pathObjs, err := prov.GetPath(ctx, secCtx, "R-SRC", "G-TARGET")
	require.NoError(t, err)
	assert.Len(t, pathObjs, 2)
	_, err = prov.GetPath(ctx, secCtx, "NO-SUCH", "G-TARGET")
	require.Error(t, err)
	_, err = prov.GetPath(ctx, secCtx, "R-SRC", "NO-SUCH")
	require.Error(t, err)
}

func TestStorageWave5_EnsureCreateLifecycleStatus_AllBranches(t *testing.T) {
	ctx := context.Background()
	cliCtx := WithCLIOperation(ctx)

	// Empty kind and unknown kind -> no-op.
	emptyObj := map[string]any{}
	ensureCreateLifecycleStatus(ctx, emptyObj, false)
	assert.Empty(t, emptyObj)

	unknownObj := map[string]any{objects.FieldKeyKind: "unknown_kind_wave5"}
	ensureCreateLifecycleStatus(ctx, unknownObj, false)
	assert.NotEmpty(t, unknownObj[objects.FieldKeyStatus])

	// Missing status -> set to lifecycle origin.
	missingStatus := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}
	ensureCreateLifecycleStatus(ctx, missingStatus, false)
	assert.NotEmpty(t, missingStatus[objects.FieldKeyStatus])

	// Invalid status -> coerced to origin.
	badStatus := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: "not_a_real_status"}
	ensureCreateLifecycleStatus(ctx, badStatus, false)
	assert.NotEqual(t, "not_a_real_status", badStatus[objects.FieldKeyStatus])

	// Preliminary status with promoteOnCreate=true advances via NextProgressLifecycleStatus.
	loader := objects.GetGlobalLifecycleLoader()
	origin, err := loader.GetOriginStatus(objects.KindBacklogItem)
	require.NoError(t, err)
	promoObj := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: origin}
	ensureCreateLifecycleStatus(cliCtx, promoObj, true)
	assert.NotEmpty(t, promoObj[objects.FieldKeyStatus])

	// Non-preliminary status on non-CLI create preserved.
	nonCLIObj := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusInProgress}
	ensureCreateLifecycleStatus(ctx, nonCLIObj, false)
	assert.Equal(t, objects.ObjectStatusInProgress, nonCLIObj[objects.FieldKeyStatus])

	// Non-preliminary CLI create on preliminary-origin kind coerced back to origin.
	cliCoerceObj := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusInProgress}
	ensureCreateLifecycleStatus(cliCtx, cliCoerceObj, false)
	assert.Equal(t, origin, cliCoerceObj[objects.FieldKeyStatus])

	// Non-preliminary CLI create on kind whose origin is itself non-preliminary (e.g. glossary_term).
	glossaryOrigin, err := loader.GetOriginStatus(objects.KindGlossaryTerm)
	if err == nil && glossaryOrigin != "" {
		gObj := map[string]any{objects.FieldKeyKind: objects.KindGlossaryTerm, objects.FieldKeyStatus: glossaryOrigin}
		ensureCreateLifecycleStatus(cliCtx, gObj, false)
		assert.Equal(t, glossaryOrigin, gObj[objects.FieldKeyStatus])
	}
}

func TestStorageWave5_FileFacade_AllWrappers(t *testing.T) {
	tmpDir := t.TempDir()
	metaPath := filepath.Join(tmpDir, "lock.meta")
	wantMeta := &LockMetadata{PID: os.Getpid(), CreatedAt: time.Now().UTC().Truncate(time.Second), JobID: "job-wave5"}
	require.NoError(t, WriteLockMetadata(metaPath, wantMeta))
	gotMeta, err := ReadLockMetadata(metaPath)
	require.NoError(t, err)
	assert.Equal(t, wantMeta.PID, gotMeta.PID)
	assert.Equal(t, wantMeta.JobID, gotMeta.JobID)

	lockA, err := NewFileLock(filepath.Join(tmpDir, "a.lock"))
	require.NoError(t, err)
	require.NotNil(t, lockA)

	lockB, err := NewFileLockWithConfig(filepath.Join(tmpDir, "b.lock"), FileLockConfig{
		StaleLockTTL: DefaultStaleLockTTL,
	})
	require.NoError(t, err)
	require.NotNil(t, lockB)

	assert.NotNil(t, NewAutoCleanupStrategy())
	assert.NotNil(t, GetFileLockStrategyMetrics())
	assert.NotNil(t, GetFileLockMetrics())
	ResetFileLockMetrics()
	snap, derived := GetFileLockSnapshotAndDerived()
	assert.GreaterOrEqual(t, snap.TotalAcquisitions, int64(0))
	assert.GreaterOrEqual(t, derived.ContentionRate, 0.0)
}

func TestStorageWave5_ChangeJournalIDCache_RefillAndNilContext(t *testing.T) {
	tmpDir := t.TempDir()
	stateDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	t.Cleanup(func() {
		changeJournalCachesMu.Lock()
		delete(changeJournalCaches, stateDir)
		changeJournalCachesMu.Unlock()
	})

	// Nil context defaults to system context and creates cache.
	cache := getChangeJournalIDCache(nil, tmpDir) //nolint:staticcheck // intentionally testing nil context fallback
	require.NotNil(t, cache)

	// Empty cache triggers sync refill; popping below threshold triggers async refill.
	firstID, err := cache.nextID(context.Background())
	require.NoError(t, err)
	assert.NotEmpty(t, firstID)

	// Drain cached IDs down to changeJournalIDRefillBelow so next pop triggers async refill.
	cache.mu.Lock()
	cache.ids = []string{"CHA-LOW-1"}
	cache.mu.Unlock()
	allocBefore, dispBefore := cache.GetIDCacheStats()

	lowID, err := cache.nextID(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "CHA-LOW-1", lowID)

	// Wait deterministically for async refill to complete before TempDir cleanup.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		allocNow, dispNow := cache.GetIDCacheStats()
		if allocNow > allocBefore && dispNow >= dispBefore {
			break
		}
		runtime.Gosched()
	}
	allocAfter, dispAfter := cache.GetIDCacheStats()
	assert.Greater(t, allocAfter, allocBefore)
	assert.Greater(t, dispAfter, dispBefore)
}

func TestStorageWave5_ChangeJournalHealth_AllBranches(t *testing.T) {
	ctx := context.Background()

	// Empty projectRoot or empty monitorID returns nil immediately.
	require.NoError(t, CreateHealthCheckChangeJournalEntry(ctx, "", nil, "MON-1", "ok", "s", nil))
	require.NoError(t, CreateHealthCheckChangeJournalEntry(ctx, t.TempDir(), nil, "", "ok", "s", nil))

	// Non-empty projectRoot with ctx security context and nil details takes the ctx secCtx branch.
	tmpDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProcessDir, "change_journal_entry"), paths.DirPerm755))

	customSec := &pkgctx.SecurityContext{AccountID: "ACC-HEALTH"}
	ctxWithSec := pkgctx.WithSecurityContext(ctx, customSec)

	createdBefore, failedBefore := GetHealthCheckJournalStats()
	okStub := &wave5StubStorage{}
	require.NoError(t, CreateHealthCheckChangeJournalEntry(ctxWithSec, tmpDir, okStub, "MON-NODETAILS", "degraded", "disk full", nil))
	require.NoError(t, CreateHealthCheckChangeJournalEntry(ctxWithSec, tmpDir, okStub, "MON-OK", "healthy", "all green", map[string]any{"latency_ms": 2}))
	createdAfter, failedAfter := GetHealthCheckJournalStats()
	assert.Equal(t, createdBefore+2, createdAfter)
	assert.Equal(t, failedBefore, failedAfter)
}
