package crud

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

type fakeReadFacade struct {
	projectRoot      string
	idValidator      *validation.IDValidator
	permErr          error
	pendingOp        string
	pendingData      []byte
	pendingOK        bool
	streamBacked     bool
	streamObj        map[string]any
	streamErr        error
	cachedLivePath   string
	usesCAS          bool
	cas              *filecas.ContentAddressableStorage
	casErr           error
	objectFilePath   string
	objectFileErr    error
	readObj          map[string]any
	readObjErr       error
	verifyCASErr     error
	streamSegPath    string
	streamSegOffset  int64
	streamSegOK      bool
	recordAtObj      map[string]any
	recordAtErr      error
	parseCache       map[string]map[string]any
	keystoreApplied  bool
	isStreamCurrent  bool
	isDraftPlane     bool
	runtimeDelta     bool
	runtimeDeltaData map[string]any
}

func (f *fakeReadFacade) ApplyKeystoreAccessControl(obj map[string]any, _ *pkgctx.SecurityContext) map[string]any {
	f.keystoreApplied = true
	return obj
}

func (f *fakeReadFacade) CheckPermission(_ *pkgctx.SecurityContext, _ string, _ string) error {
	return f.permErr
}

func (f *fakeReadFacade) GetContentAddressableStorage(_ string) (*filecas.ContentAddressableStorage, error) {
	return f.cas, f.casErr
}

func (f *fakeReadFacade) GetObjectFilePath(_, _ string) (string, error) {
	return f.objectFilePath, f.objectFileErr
}

func (f *fakeReadFacade) GetIDValidator() *validation.IDValidator {
	return f.idValidator
}

func (f *fakeReadFacade) GetProjectRoot() string {
	return f.projectRoot
}

func (f *fakeReadFacade) ReadObjectFile(_ context.Context, _ string) (map[string]any, error) {
	return f.readObj, f.readObjErr
}

func (f *fakeReadFacade) ReadStreamBacked(_, _ string, _ *pkgctx.SecurityContext) (map[string]any, error) {
	return f.streamObj, f.streamErr
}

func (f *fakeReadFacade) UsesContentAddressableStorage(_ string) bool {
	return f.usesCAS
}

func (f *fakeReadFacade) VerifyOrReconcileCASHash(_ context.Context, _, _, _ string, _ []byte) error {
	return f.verifyCASErr
}

func (f *fakeReadFacade) HasWriteBufferContent() bool {
	return f.pendingOK
}

func (f *fakeReadFacade) GetWriteBufferObjectPending(_, _ string) (string, []byte, bool) {
	return f.pendingOp, f.pendingData, f.pendingOK
}

func (f *fakeReadFacade) StreamStorageEnabledForKind(_ string) bool {
	return f.streamBacked
}

func (f *fakeReadFacade) RuntimeDeltaEnabledForKind(_, _ string) bool {
	return f.runtimeDelta
}

func (f *fakeReadFacade) ReadRuntimeDeltaCurrentState(_, _, _ string) map[string]any {
	return f.runtimeDeltaData
}

func (f *fakeReadFacade) CachedLivePath(_ string) string {
	return f.cachedLivePath
}

func (f *fakeReadFacade) IsStreamCurrentPath(_, _ string) bool {
	return f.isStreamCurrent
}

func (f *fakeReadFacade) IsObjectDraftPlanePath(_, _ string) bool {
	return f.isDraftPlane
}

func (f *fakeReadFacade) StreamPathAndOffset(_ string) (string, int64, bool) {
	return f.streamSegPath, f.streamSegOffset, f.streamSegOK
}

func (f *fakeReadFacade) ReadRecordAt(_ string, _ int64) (map[string]any, error) {
	return f.recordAtObj, f.recordAtErr
}

func (f *fakeReadFacade) ApplyRuntimeDeltaOverlay(projectRoot, kind, id string, base map[string]any) map[string]any {
	return ApplyRuntimeDeltaOverlay(f, projectRoot, kind, id, base)
}

func (f *fakeReadFacade) MaterializeCasYAMLMapAfterLoad(projectRoot, kind, logicalIDHint string, base map[string]any) map[string]any {
	return MaterializeCasYAMLMapAfterLoad(f, projectRoot, kind, logicalIDHint, base)
}

func (f *fakeReadFacade) GetParseCacheEntry(hash string) (map[string]any, bool) {
	if f.parseCache == nil {
		return nil, false
	}
	v, ok := f.parseCache[hash]
	if !ok {
		return nil, false
	}
	cp := make(map[string]any, len(v))
	for k, val := range v {
		cp[k] = val
	}
	return cp, true
}

func (f *fakeReadFacade) PutParseCacheEntry(hash string, raw map[string]any) {
	if f.parseCache == nil {
		f.parseCache = make(map[string]map[string]any)
	}
	f.parseCache[hash] = raw
}

func newFakeFacadeForTest(t *testing.T) *fakeReadFacade {
	t.Helper()
	root := t.TempDir()
	return &fakeReadFacade{
		projectRoot: root,
		idValidator: validation.NewIDValidator(root),
		parseCache:  make(map[string]map[string]any),
	}
}

func TestReadFileObjectEdgePaths(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("ACC-TEST", []string{"admin"}, []string{"read:*"})

	t.Run("unknown kind returns error", func(t *testing.T) {
		f := newFakeFacadeForTest(t)
		if _, err := ReadFileObject(f, ctx, secCtx, "UNKNOWN_PREFIX_XYZ_999"); err == nil {
			t.Fatal("expected error for unknown kind ID")
		}
	})

	t.Run("permission error propagates", func(t *testing.T) {
		f := newFakeFacadeForTest(t)
		f.permErr = errors.New("denied")
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-001"); err == nil || !strings.Contains(err.Error(), "denied") {
			t.Fatalf("expected permission denied error, got %v", err)
		}
	})

	t.Run("pending delete and pending yaml and malformed pending yaml", func(t *testing.T) {
		f := newFakeFacadeForTest(t)
		f.pendingOK = true
		f.pendingOp = "delete"
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-001"); !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("expected ErrObjectNotFound on pending delete, got %v", err)
		}

		f.pendingOp = "upsert"
		f.pendingData = []byte(":::bad_yaml")
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-001"); err == nil {
			t.Fatal("expected unmarshal error for malformed pending yaml")
		}

		f.pendingData = []byte("id: BLI-TEST-001\nstatus: exploring\ntitle: Pending\n")
		obj, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-001")
		if err != nil {
			t.Fatalf("unexpected error reading pending yaml: %v", err)
		}
		if obj[objects.FieldKeyStatus] != "exploring" {
			t.Fatalf("unexpected status: %v", obj[objects.FieldKeyStatus])
		}
	})

	t.Run("stream backed read", func(t *testing.T) {
		f := newFakeFacadeForTest(t)
		f.streamBacked = true
		f.streamObj = map[string]any{"id": "BLI-TEST-001", "status": "exploring"}
		obj, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-001")
		if err != nil || obj["id"] != "BLI-TEST-001" {
			t.Fatalf("unexpected stream-backed result: obj=%v err=%v", obj, err)
		}
	})

	t.Run("account prefix normalization and direct file read", func(t *testing.T) {
		f := newFakeFacadeForTest(t)
		f.objectFileErr = errors.New("not mapped")
		if _, err := ReadFileObject(f, ctx, secCtx, "account-alice"); err == nil {
			t.Fatal("expected direct file path error")
		}

		f.objectFileErr = nil
		f.objectFilePath = filepath.Join(f.projectRoot, "alice.yaml")
		f.readObjErr = errors.New("io boom")
		if _, err := ReadFileObject(f, ctx, secCtx, "account-alice"); err == nil {
			t.Fatal("expected ReadObjectFile error")
		}

		f.readObjErr = nil
		f.readObj = map[string]any{"id": "account:alice", "status": "active"}
		obj, err := ReadFileObject(f, ctx, secCtx, "account-alice")
		if err != nil || obj["id"] != "account:alice" {
			t.Fatalf("unexpected direct file read: obj=%v err=%v", obj, err)
		}
	})

	t.Run("cached live path CAS parse cache hit, verify error, malformed yaml, disk read, and missing fallthrough", func(t *testing.T) {
		f := newFakeFacadeForTest(t)
		hash := strings.Repeat("a", 64)
		casPath := filepath.Join(f.projectRoot, hash+".yaml")
		f.cachedLivePath = casPath

		// Parse cache hit
		f.parseCache[hash] = map[string]any{"id": "BLI-TEST-002", "status": "exploring"}
		obj, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-002")
		if err != nil || obj["id"] != "BLI-TEST-002" {
			t.Fatalf("expected parse cache hit, got obj=%v err=%v", obj, err)
		}

		// Clear parse cache -> missing file falls through to direct read
		delete(f.parseCache, hash)
		f.objectFilePath = filepath.Join(f.projectRoot, "fallback.yaml")
		f.readObj = map[string]any{"id": "BLI-TEST-002", "status": "exploring"}
		obj, err = ReadFileObject(f, ctx, secCtx, "BLI-TEST-002")
		if err != nil || obj["id"] != "BLI-TEST-002" {
			t.Fatalf("expected fallthrough to direct file, got obj=%v err=%v", obj, err)
		}

		// Write CAS file on disk -> verify error
		validYAML := []byte("id: BLI-TEST-002\nstatus: exploring\n")
		if err := fileutil.WriteFile(casPath, validYAML, paths.FilePerm644); err != nil {
			t.Fatalf("write casPath: %v", err)
		}
		f.verifyCASErr = errors.New("hash mismatch")
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-002"); err == nil {
			t.Fatal("expected verify error")
		}

		// Clear verify error -> disk read succeeds and populates parse cache
		f.verifyCASErr = nil
		obj, err = ReadFileObject(f, ctx, secCtx, "BLI-TEST-002")
		if err != nil || obj["status"] != "exploring" {
			t.Fatalf("expected disk read success, got obj=%v err=%v", obj, err)
		}
		if _, ok := f.parseCache[hash]; !ok {
			t.Fatal("expected parse cache to be populated")
		}

		// Malformed YAML on cached live path
		delete(f.parseCache, hash)
		if err := fileutil.WriteFile(casPath, []byte(":::bad"), paths.FilePerm644); err != nil {
			t.Fatalf("write bad yaml: %v", err)
		}
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-002"); err == nil {
			t.Fatal("expected unmarshal error on cached live path")
		}
	})

	t.Run("readContentAddressable fallback branches and finalizeLoadedObject", func(t *testing.T) {
		f := newFakeFacadeForTest(t)
		f.usesCAS = true

		// GetContentAddressableStorage error
		f.casErr = errors.New("cas init fail")
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); err == nil {
			t.Fatal("expected CAS init error")
		}

		// Real CAS dir with missing object -> GetObjectFilePath ErrObjectNotFound
		kindDir := filepath.Join(f.projectRoot, "backlog")
		if err := paths.EnsureDir(kindDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir kindDir: %v", err)
		}
		f.casErr = nil
		f.cas = NewContentAddressableStorage(kindDir, objects.KindBacklogItem)
		f.objectFileErr = ErrObjectNotFound
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("expected ErrObjectNotFound, got %v", err)
		}

		// Non-NotFound GetObjectFilePath error
		f.objectFileErr = errors.New("path broken")
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); err == nil {
			t.Fatal("expected CAS path error")
		}

		// Stream segment offset fallback: success, not found, generic error
		f.objectFileErr = nil
		f.objectFilePath = "seg.jsonl:12"
		f.streamSegOK = true
		f.streamSegPath = "seg.jsonl"
		f.streamSegOffset = 12
		f.recordAtErr = ErrObjectNotFound
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("expected ErrObjectNotFound from ReadRecordAt, got %v", err)
		}
		f.recordAtErr = errors.New("corrupt offset")
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); err == nil {
			t.Fatal("expected ReadRecordAt error")
		}
		f.recordAtErr = nil
		f.recordAtObj = map[string]any{"id": "BLI-TEST-003", "status": "exploring"}
		obj, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003")
		if err != nil || obj["id"] != "BLI-TEST-003" {
			t.Fatalf("expected ReadRecordAt success, got obj=%v err=%v", obj, err)
		}

		// Missing status invariant violation
		f.recordAtObj = map[string]any{"id": "BLI-TEST-003"}
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); err == nil || !strings.Contains(err.Error(), "missing status") {
			t.Fatalf("expected missing status invariant error, got %v", err)
		}

		// Keystore access control hook in finalizeLoadedObject
		ksObj, err := finalizeLoadedObject(f, secCtx, objects.KindKeystoreEntry, "KEY-TEST-001", map[string]any{"id": "KEY-TEST-001"})
		if err != nil || ksObj == nil || !f.keystoreApplied {
			t.Fatalf("expected keystore access control applied, obj=%v err=%v applied=%v", ksObj, err, f.keystoreApplied)
		}

		// Direct disk read fallback after CAS discovery (missing -> not found, verify err, malformed YAML, valid YAML)
		f.streamSegOK = false
		discPath := filepath.Join(f.projectRoot, "discovered.yaml")
		f.objectFilePath = discPath
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); !errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("expected ErrObjectNotFound for missing discovered file, got %v", err)
		}
		if err := fileutil.WriteFile(discPath, []byte("id: BLI-TEST-003\nstatus: exploring\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write discovered file: %v", err)
		}
		f.verifyCASErr = errors.New("verify fail")
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); err == nil {
			t.Fatal("expected verify error on discovered file")
		}
		f.verifyCASErr = nil
		obj, err = ReadFileObject(f, ctx, secCtx, "BLI-TEST-003")
		if err != nil || obj["status"] != "exploring" {
			t.Fatalf("expected discovered file read success, obj=%v err=%v", obj, err)
		}
		if err := fileutil.WriteFile(discPath, []byte(":::bad"), paths.FilePerm644); err != nil {
			t.Fatalf("write bad discovered yaml: %v", err)
		}
		if _, err := ReadFileObject(f, ctx, secCtx, "BLI-TEST-003"); err == nil {
			t.Fatal("expected unmarshal error on bad discovered yaml")
		}
	})
}

func TestQueryBuilderAndFactoryUncoveredMethods(t *testing.T) {
	qb := &QueryBuilder{}
	qb.Kind(objects.KindBacklogItem).
		IncludeFieldsSlice([]string{"id", "title", ""}).
		Filter("owner", "alice").
		AndFilterMap(map[string]any{"priority": "high"}).
		IdIn("BLI-1", "BLI-2").
		SortDesc("created_at")

	// OrFilter with nil filters, initial []map[string]any, and append to []map[string]any
	qbOr := &QueryBuilder{}
	qbOr.OrFilter(map[string]any{"status": "exploring"}).
		OrFilter(map[string]any{"status": "planned"})
	builtOr := qbOr.Build()
	if conds, ok := builtOr.Filters["$or"].([]map[string]any); !ok || len(conds) != 2 {
		t.Fatalf("expected 2 $or conditions, got %#v", builtOr.Filters["$or"])
	}

	// OrFilter appending to []any
	qbAny := NewQueryBuilder(objects.KindBacklogItem)
	qbAny.AndFilter("$or", []any{map[string]any{"status": "a"}})
	qbAny.OrFilter(map[string]any{"status": "b"})
	builtAny := qbAny.Build()
	if conds, ok := builtAny.Filters["$or"].([]any); !ok || len(conds) != 2 {
		t.Fatalf("expected 2 []any $or conditions, got %#v", builtAny.Filters["$or"])
	}

	built := qb.Build()
	if built.Kind != objects.KindBacklogItem || built.SortAsc || built.SortBy != "created_at" {
		t.Fatalf("unexpected built query: %+v", built)
	}

	qf := Query()
	_ = NewQueryFactory()
	if qf.Builder(objects.KindGoal).Build().Kind != objects.KindGoal {
		t.Fatal("expected Builder kind goal")
	}
	if qf.Active(objects.KindGoal).Build().Filters[objects.FieldKeyStatus] != objects.ObjectStatusActive {
		t.Fatal("expected Active status filter")
	}
	if qf.ByStatus(objects.KindGoal, "draft").Build().Filters[objects.FieldKeyStatus] != "draft" {
		t.Fatal("expected ByStatus draft filter")
	}
	_ = qf.IdTitle(objects.KindGoal).Build()
	_ = qf.IdTitleStatus(objects.KindGoal).Build()
	_ = qf.IdTitleStatusActive(objects.KindGoal).Build()
	_ = qf.IdTitleStatusNotArchived(objects.KindGoal).Build()
	_ = qf.NotArchived(objects.KindGoal).Build()
	_ = qf.ActiveNotComplete(objects.KindGoal).Build()
	_ = qf.ById(objects.KindGoal, "GOL-1").Build()
	_ = qf.ForPlan(objects.KindBacklogItem, "PRI-1").Build()
	_ = qf.ForPlanNotArchived(objects.KindBacklogItem, "PRI-1").Build()
	_ = qf.ForPlanNonTerminal(objects.KindBacklogItem, "PRI-1").Build()
	_ = qf.ForMilestone(objects.KindPriorityPlan, "MIL-1").Build()
	_ = qf.ForRequirement(objects.KindBacklogItem, "REQ-1").Build()
}

func TestSearchHelpersMoveAndValidationEdgePaths(t *testing.T) {
	// ResolveKindsToSearch
	explicit, err := ResolveKindsToSearch([]string{objects.KindBacklogItem})
	if err != nil || len(explicit) != 1 {
		t.Fatalf("expected explicit kinds, got %v err=%v", explicit, err)
	}
	allKinds, err := ResolveKindsToSearch(nil)
	if err != nil || len(allKinds) == 0 {
		t.Fatalf("expected non-empty allKinds, got %d err=%v", len(allKinds), err)
	}

	// CheckReadPermissions & PrepareSearchKinds
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CheckReadPermissions(canceledCtx, nil, []string{objects.KindBacklogItem}, func(*pkgctx.SecurityContext, string, string) error { return nil }); err == nil {
		t.Fatal("expected context canceled error")
	}
	if err := CheckReadPermissions(context.Background(), nil, []string{objects.KindBacklogItem}, func(*pkgctx.SecurityContext, string, string) error { return errors.New("forbidden") }); err == nil {
		t.Fatal("expected forbidden error")
	}
	if _, err := PrepareSearchKinds(context.Background(), nil, []string{objects.KindBacklogItem}, func(*pkgctx.SecurityContext, string, string) error { return errors.New("denied") }); err == nil {
		t.Fatal("expected PrepareSearchKinds permission error")
	}
	gotKinds, err := PrepareSearchKinds(context.Background(), nil, []string{objects.KindBacklogItem}, func(*pkgctx.SecurityContext, string, string) error { return nil })
	if err != nil || len(gotKinds) != 1 {
		t.Fatalf("unexpected PrepareSearchKinds: %v err=%v", gotKinds, err)
	}

	// PaginateSearchMatches
	matches := []SearchMatch{{Score: 1.0}, {Score: 0.8}, {Score: 0.5}}
	if got := PaginateSearchMatches(matches, -1, 2); len(got) != 2 {
		t.Fatalf("expected 2 matches for negative offset, got %d", len(got))
	}
	if got := PaginateSearchMatches(matches, 10, 2); got != nil {
		t.Fatalf("expected nil for out-of-range offset, got %v", got)
	}
	if got := PaginateSearchMatches(matches, 1, 0); len(got) != 2 {
		t.Fatalf("expected remaining 2 matches for limit 0, got %d", len(got))
	}

	// BuildReferenceWithNewID & BuildNewReference
	if got := BuildReferenceWithNewID("zqk:project_mgmt:backlog_item:BLI-1", "BLI-1", "BLI-2"); got != "zqk:project_mgmt:backlog_item:BLI-2" {
		t.Fatalf("unexpected full namespace ref: %s", got)
	}
	if got := BuildReferenceWithNewID("zqk:backlog_item:BLI-1", "BLI-1", "BLI-2"); !strings.HasSuffix(got, "BLI-2") {
		t.Fatalf("unexpected layer+type ref: %s", got)
	}
	if got := BuildReferenceWithNewID("backlog_item:BLI-1", "BLI-1", "BLI-2"); !strings.HasSuffix(got, "backlog_item:BLI-2") {
		t.Fatalf("unexpected type:id ref: %s", got)
	}
	if got := BuildReferenceWithNewID("BLI-1", "BLI-1", "BLI-2"); got != "BLI-2" {
		t.Fatalf("unexpected bare id ref: %s", got)
	}
	if got := BuildReferenceWithNewID("OTHER-1", "BLI-1", "BLI-2"); got != "OTHER-1" {
		t.Fatalf("expected unchanged ref, got %s", got)
	}
	if got := BuildNewReference("zqk:project_mgmt:backlog_item:BLI-1", "BLI-1", "goal"); got != "zqk:project_mgmt:goal:BLI-1" {
		t.Fatalf("unexpected BuildNewReference full: %s", got)
	}
	if got := BuildNewReference("zqk:backlog_item:BLI-1", "BLI-1", "goal"); !strings.Contains(got, "goal:BLI-1") {
		t.Fatalf("unexpected BuildNewReference layer: %s", got)
	}
	if got := BuildNewReference("BLI-1", "BLI-1", "goal"); got != "goal:BLI-1" {
		t.Fatalf("unexpected BuildNewReference plain: %s", got)
	}

	// NormalizeObjectValues with time.Time and unknown kind
	ts := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	obj := map[string]any{
		"id":         "BLI-TEST-009",
		"title":      ts,
		"created_at": ts,
	}
	NormalizeObjectValues(obj, objects.KindBacklogItem)
	if s, ok := obj["title"].(string); !ok || !strings.HasPrefix(s, "2026-12-06T12:00:00") {
		t.Fatalf("expected RFC3339 string for title, got %#v", obj["title"])
	}
	NormalizeObjectValues(obj, "unknown_kind_does_not_exist")

	// NewContentAddressableStorageWithIndex & RemoveOrphanCASFilesForObjectIDs guards
	dir := t.TempDir()
	idx := NewContentAddressableStorage(dir, objects.KindBacklogItem).GetIndex()
	if cas := NewContentAddressableStorageWithIndex(idx); cas == nil {
		t.Fatal("expected non-nil CAS from NewContentAddressableStorageWithIndex")
	}
	RemoveOrphanCASFilesForObjectID("", dir)
	RemoveOrphanCASFilesForObjectID("BLI-1", "")
	RemoveOrphanCASFilesForObjectIDs(nil, dir)

	// Discovery & aggregate edge helpers
	if got := cleanBaseName("/tmp/noext"); got != "noext" {
		t.Fatalf("expected noext, got %q", got)
	}
	if IsHex("zzzz") || !IsHex("0123456789abcdefABCDEF") {
		t.Fatal("unexpected IsHex result")
	}
	if aggregateAvg(nil, "v") != 0 {
		t.Fatal("expected 0 avg for empty slice")
	}
	if aggregateMin(nil, "v") != nil {
		t.Fatal("expected nil min for empty slice")
	}
	if got := aggregateMin([]map[string]any{{"v": nil}, {"v": 5}, {"v": 2}}, "v"); got != 2 {
		t.Fatalf("expected min 2, got %v", got)
	}
}
