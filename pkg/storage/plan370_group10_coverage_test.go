package storage

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestPlan370Group10_SignificantCacheChange_EdgePaths(t *testing.T) {
	NoteSignificantCacheChange("", "ignored")
	NoteSignificantCacheChangeDetail(t.TempDir(), "", 1, 1)
	if _, ok := PeekSignificantCacheChange(""); ok {
		t.Fatal("expected false for empty projectRoot peek")
	}
	if _, ok := ConsumeSignificantCacheChange(""); ok {
		t.Fatal("expected false for empty projectRoot consume")
	}
	ResetSignificantCacheChangeForTest("")

	rootAsFile := filepath.Join(t.TempDir(), "not_a_dir")
	if err := fileutil.WriteFile(rootAsFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	NoteSignificantCacheChangeDetail(rootAsFile, "reason", 2, 3)

	root := t.TempDir()
	markerPath := significantCacheChangePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(markerPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(markerPath, []byte("{bad-json"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile corrupt: %v", err)
	}
	if _, ok := PeekSignificantCacheChange(root); ok {
		t.Fatal("expected false on corrupt JSON")
	}
	if _, ok := ConsumeSignificantCacheChange(root); ok {
		t.Fatal("expected false consuming corrupt JSON")
	}
	if _, err := fileutil.Stat(markerPath); !fileutil.IsNotExist(err) {
		t.Fatalf("expected corrupt marker removed on consume, err=%v", err)
	}

	NoteSignificantCacheChangeDetail(root, SignificantChangeReasonPendingDrain, 4, 7)
	got, ok := ConsumeSignificantCacheChange(root)
	if !ok || got.PendingN != 4 || got.Mutations != 7 || got.Reason != SignificantChangeReasonPendingDrain {
		t.Fatalf("unexpected marker: %+v ok=%v", got, ok)
	}
}

type plan370G10StorageCtx = pkgctx.StorageContext

type plan370FailingStorage struct {
	ObjectStorageProvider
	failCreate bool
	failRead   bool
	failList   bool
}

func (f *plan370FailingStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if f.failCreate {
		return errors.New("injected create error")
	}
	return f.ObjectStorageProvider.Create(ctx, secCtx, obj)
}

func (f *plan370FailingStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if f.failRead {
		return nil, errors.New("injected read error")
	}
	return f.ObjectStorageProvider.Read(ctx, secCtx, id)
}

//nolint:gocritic // Interface requires value semantics for ListFilter
func (f *plan370FailingStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *plan370G10StorageCtx, filter ListFilter) (*QueryResult, error) {
	if f.failList {
		return nil, errors.New("injected list error")
	}
	return f.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
}

func TestPlan370Group10_SnapshotManager_LifecycleErrors(t *testing.T) {
	var nilMeta *SnapshotMetadata
	if r, c := nilMeta.CountHashSources(); r != 0 || c != 0 {
		t.Fatalf("nil CountHashSources = (%d,%d), want (0,0)", r, c)
	}

	base := &plan370FailingStorage{ObjectStorageProvider: &MockObjectStorage{objects: map[string]map[string]any{}}, failCreate: true}
	queue := NewSnapshotOperationQueue(10)
	proxy := NewProxyStorage(base, queue)
	sm := NewSnapshotManager(proxy, queue, base, t.TempDir())

	if err := sm.EndSnapshot(context.Background()); err == nil {
		t.Fatal("expected EndSnapshot error when inactive")
	}
	if _, err := sm.CaptureMetadata(context.Background(), []string{"GOAL-1"}); err == nil {
		t.Fatal("expected CaptureMetadata error when inactive")
	}
	ts, err := sm.BeginSnapshot()
	if err != nil || ts.IsZero() || sm.GetSnapshotTimestamp().IsZero() {
		t.Fatalf("BeginSnapshot failed: ts=%v err=%v", ts, err)
	}
	if _, err := sm.BeginSnapshot(); err == nil {
		t.Fatal("expected BeginSnapshot error when already active")
	}
	if err := proxy.Create(context.Background(), pkgctx.NewSystemSecurityContext(), map[string]any{objects.FieldKeyID: "GOAL-1"}); err != nil {
		t.Fatalf("proxy.Create: %v", err)
	}
	if err := sm.EndSnapshot(context.Background()); err != nil {
		t.Fatalf("EndSnapshot should tolerate replay errors, got: %v", err)
	}
	if !sm.GetSnapshotTimestamp().IsZero() || sm.IsActive() {
		t.Fatal("expected inactive state and zero timestamp after EndSnapshot")
	}
}

func seedRegistryForSnapshotTest(t *testing.T, root, kind, key, hash string) {
	t.Helper()
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind(kind))
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	reg := NewHashRegistry(pkgctx.NewSystemContext(), kind, kindDir)
	reg.SetHash(key, hash)
	if err := reg.Save(); err != nil {
		t.Fatalf("reg.Save: %v", err)
	}
}

func TestPlan370Group10_SnapshotManager_CaptureMetadataWithFileStorage(t *testing.T) {
	root := t.TempDir()
	fs, err := NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		if tdErr := RunProjectTestTeardown(TempProjectTeardown(root, fs)); tdErr != nil {
			t.Log(tdErr)
		}
	})
	secCtx := pkgctx.NewSystemSecurityContext()
	obj := map[string]any{
		objects.FieldKeyID:        "GOAL-100",
		objects.FieldKeyKind:      objects.KindGoal,
		objects.FieldKeyTitle:     "Snapshot Hash Test",
		objects.FieldKeyUpdatedAt: "2026-01-01T00:00:00Z",
	}
	if err := fs.Create(context.Background(), secCtx, obj); err != nil {
		t.Fatalf("fs.Create: %v", err)
	}
	readObj, err := fs.Read(context.Background(), secCtx, "GOAL-100")
	if err != nil {
		t.Fatalf("fs.Read: %v", err)
	}
	sm := NewSnapshotManager(NewProxyStorage(fs, NewSnapshotOperationQueue(10)), NewSnapshotOperationQueue(10), fs, root)
	calcHash, err := sm.calculateObjectHash(readObj)
	if err != nil {
		t.Fatalf("calculateObjectHash: %v", err)
	}

	cases := []struct {
		name       string
		regKey     string
		regHash    string
		wantSource string
	}{
		{name: "id_filename", regKey: "GOAL-100.yaml", regHash: calcHash, wantSource: "registry"},
		{name: "hash_filename", regKey: calcHash + ".yaml", regHash: calcHash, wantSource: "registry"},
		{name: "direct_hash", regKey: calcHash, regHash: calcHash, wantSource: "registry"},
		{name: "mismatch_fallback", regKey: "GOAL-100.yaml", regHash: "deadbeef", wantSource: "calculated"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kindDir := filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind(objects.KindGoal))
			if rmErr := fileutil.Remove(filepath.Join(kindDir, ".hashes.yaml")); rmErr != nil {
				t.Log(rmErr)
			}
			seedRegistryForSnapshotTest(t, root, objects.KindGoal, tc.regKey, tc.regHash)
			if _, err := sm.BeginSnapshot(); err != nil {
				t.Fatalf("BeginSnapshot: %v", err)
			}
			defer func() {
				if endErr := sm.EndSnapshot(context.Background()); endErr != nil {
					t.Log(endErr)
				}
			}()
			meta, err := sm.CaptureMetadata(context.Background(), []string{"GOAL-100", "GOAL-MISSING"})
			if err != nil {
				t.Fatalf("CaptureMetadata: %v", err)
			}
			if meta.HashSources["GOAL-100"] != tc.wantSource || meta.Hashes["GOAL-100"] != calcHash {
				t.Fatalf("got source=%q hash=%q, want source=%q hash=%q", meta.HashSources["GOAL-100"], meta.Hashes["GOAL-100"], tc.wantSource, calcHash)
			}
			if mtime, hasTime := meta.ModificationTimes["GOAL-100"]; hasTime && mtime.IsZero() {
				t.Fatal("expected non-zero ModificationTime when populated")
			}
		})
	}
}

func TestPlan370Group10_ProxyStorage_PassthroughAndInactive(t *testing.T) {
	mock := &MockObjectStorage{objects: map[string]map[string]any{}}
	proxy := NewProxyStorage(mock, NewSnapshotOperationQueue(10))
	ctx, secCtx := context.Background(), pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	obj := map[string]any{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal}
	if err := proxy.Create(ctx, secCtx, obj); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := proxy.Update(ctx, secCtx, "GOAL-1", map[string]any{"title": "updated"}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if err := proxy.Move(ctx, secCtx, "GOAL-1", objects.KindEpic, false); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := proxy.Rename(ctx, secCtx, "GOAL-1", "GOAL-2", false); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, err := proxy.List(ctx, secCtx, storageCtx, ListFilter{}); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := proxy.Query(ctx, secCtx, storageCtx, Query{}); err != nil {
		t.Fatalf("Query: %v", err)
	}
	if _, err := proxy.Search(ctx, secCtx, storageCtx, SearchQuery{}); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if _, err := proxy.BeginTransaction(ctx); err != nil {
		t.Fatalf("BeginTransaction: %v", err)
	}
	if _, err := proxy.BulkCreate(ctx, secCtx, []map[string]any{obj}); err != nil {
		t.Fatalf("BulkCreate: %v", err)
	}
	if _, err := proxy.BulkUpdate(ctx, secCtx, []BulkUpdateItem{{ID: "GOAL-1"}}); err != nil {
		t.Fatalf("BulkUpdate: %v", err)
	}
	if _, err := proxy.BulkGet(ctx, secCtx, []string{"GOAL-1"}); err != nil {
		t.Fatalf("BulkGet: %v", err)
	}
	if _, err := proxy.BulkDelete(ctx, secCtx, []string{"GOAL-1"}, false); err != nil {
		t.Fatalf("BulkDelete: %v", err)
	}
	if _, err := proxy.GetRelated(ctx, secCtx, "GOAL-1", "", 1); err != nil {
		t.Fatalf("GetRelated: %v", err)
	}
	if _, err := proxy.GetPath(ctx, secCtx, "GOAL-1", "GOAL-2"); err != nil {
		t.Fatalf("GetPath: %v", err)
	}
	if _, err := proxy.GetNeighbors(ctx, secCtx, "GOAL-1", "out"); err != nil {
		t.Fatalf("GetNeighbors: %v", err)
	}
	if err := proxy.Delete(ctx, secCtx, "GOAL-1", false); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestPlan370Group10_ProxyStorage_ActiveMoveRenameAndDeleteFallthrough(t *testing.T) {
	mock := &MockObjectStorage{objects: map[string]map[string]any{
		"GOAL-1": {objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal},
	}}
	queue := NewSnapshotOperationQueue(10)
	proxy := NewProxyStorage(mock, queue)
	ctx, secCtx := context.Background(), pkgctx.NewSystemSecurityContext()

	proxy.BeginSnapshot()
	if err := proxy.Delete(ctx, secCtx, "GOAL-1", true); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	// Delete marks pending write, GetDataFromPendingWrite fails, so Read falls through to underlying.
	got, err := proxy.Read(ctx, secCtx, "GOAL-1")
	if err != nil || got[objects.FieldKeyID] != "GOAL-1" {
		t.Fatalf("Read fallthrough got=%v err=%v", got, err)
	}
	if err := proxy.Move(ctx, secCtx, "GOAL-1", objects.KindEpic, true); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if err := proxy.Rename(ctx, secCtx, "GOAL-1", "GOAL-2", true); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if proxy.GetQueueSize() != 3 {
		t.Fatalf("GetQueueSize = %d, want 3", proxy.GetQueueSize())
	}
}

func TestPlan370Group10_ProxyStorage_QueueOverflowErrors(t *testing.T) {
	queue := NewSnapshotOperationQueue(1)
	proxy := NewProxyStorage(&MockObjectStorage{objects: map[string]map[string]any{}}, queue)
	ctx, secCtx := context.Background(), pkgctx.NewSystemSecurityContext()

	proxy.BeginSnapshot()
	if err := proxy.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "GOAL-1"}); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if err := proxy.Create(ctx, secCtx, map[string]any{objects.FieldKeyID: "GOAL-2"}); err == nil {
		t.Fatal("expected Create overflow error")
	}
	if err := proxy.Update(ctx, secCtx, "GOAL-2", map[string]any{"a": 1}); err == nil {
		t.Fatal("expected Update overflow error")
	}
	if err := proxy.Delete(ctx, secCtx, "GOAL-2", false); err == nil {
		t.Fatal("expected Delete overflow error")
	}
	if _, err := proxy.BulkCreate(ctx, secCtx, []map[string]any{{objects.FieldKeyID: "GOAL-2"}}); err == nil {
		t.Fatal("expected BulkCreate overflow error")
	}
	if _, err := proxy.BulkUpdate(ctx, secCtx, []BulkUpdateItem{{ID: "GOAL-2"}}); err == nil {
		t.Fatal("expected BulkUpdate overflow error")
	}
	if _, err := proxy.BulkDelete(ctx, secCtx, []string{"GOAL-2"}, false); err == nil {
		t.Fatal("expected BulkDelete overflow error")
	}
	if err := proxy.Move(ctx, secCtx, "GOAL-2", objects.KindEpic, false); err == nil {
		t.Fatal("expected Move overflow error")
	}
	if err := proxy.Rename(ctx, secCtx, "GOAL-2", "GOAL-3", false); err == nil {
		t.Fatal("expected Rename overflow error")
	}
}

func TestPlan370Group10_StorageCommon_ClampAndTimeWindow(t *testing.T) {
	t.Parallel()
	if got := ClampInt(-5, 0, 10); got != 0 {
		t.Fatalf("ClampInt(-5) = %d, want 0", got)
	}
	if got := ClampInt(5, 0, 10); got != 5 {
		t.Fatalf("ClampInt(5) = %d, want 5", got)
	}
	if got := ClampInt(25, 0, 10); got != 10 {
		t.Fatalf("ClampInt(25) = %d, want 10", got)
	}
	if _, _, ok := ParseTimeWindowRFC3339("bad", "2026-01-01T00:00:00Z"); ok {
		t.Fatal("expected false for bad start")
	}
	if _, _, ok := ParseTimeWindowRFC3339("2026-01-01T00:00:00Z", "bad"); ok {
		t.Fatal("expected false for bad end")
	}
	s, e, ok := ParseTimeWindowRFC3339("2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z")
	if !ok || !e.After(s) {
		t.Fatalf("expected valid window, got s=%v e=%v ok=%v", s, e, ok)
	}
}

func TestPlan370Group10_StorageCommon_Permissions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		secCtx  *pkgctx.SecurityContext
		op      string
		kind    string
		wantErr bool
	}{
		{name: "nil_ctx", secCtx: nil, op: "read", kind: objects.KindGoal, wantErr: true},
		{name: "system", secCtx: pkgctx.NewSystemSecurityContext(), op: OpDelete, kind: objects.KindGoal},
		{name: "wildcard", secCtx: &pkgctx.SecurityContext{AccountID: "u1", Permissions: []string{"read:*"}}, op: "read", kind: objects.KindGoal},
		{name: "exact", secCtx: &pkgctx.SecurityContext{AccountID: "u1", Permissions: []string{"read:goal"}}, op: "read", kind: objects.KindGoal},
		{name: "delete_core", secCtx: &pkgctx.SecurityContext{AccountID: "u1", Permissions: []string{pkgctx.PermissionDeleteCore}}, op: OpDelete, kind: objects.KindGoal},
		{name: "admin_role", secCtx: &pkgctx.SecurityContext{AccountID: "u1", Roles: []string{"admin"}}, op: OpUpdate, kind: objects.KindGoal},
		{name: "denied", secCtx: &pkgctx.SecurityContext{AccountID: "u1"}, op: OpUpdate, kind: objects.KindGoal, wantErr: true},
	}
	for _, tc := range cases {
		err := CheckPermission(tc.secCtx, tc.op, tc.kind)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: CheckPermission err=%v, wantErr=%v", tc.name, err, tc.wantErr)
		}
	}
	if err := CheckPermissionWithKindSpecialCases(&pkgctx.SecurityContext{AccountID: "u1"}, "read", objects.KindKeystoreEntry); err != nil {
		t.Fatalf("keystore read: %v", err)
	}
	if err := CheckPermissionWithKindSpecialCases(&pkgctx.SecurityContext{AccountID: "u1", Roles: []string{"admin"}}, "write", objects.KindKeystoreEntry); err != nil {
		t.Fatalf("keystore write admin: %v", err)
	}
	if err := CheckPermissionWithKindSpecialCases(&pkgctx.SecurityContext{AccountID: "u1"}, "write", objects.KindKeystoreEntry); err != nil {
		t.Fatalf("keystore write non-admin: %v", err)
	}
	if err := CheckPermissionWithKindSpecialCases(&pkgctx.SecurityContext{AccountID: "u1"}, "write", objects.KindGoal); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
}

func TestPlan370Group10_StorageCommon_MetadataAndProvenance(t *testing.T) {
	t.Setenv("ZQK_AGENT_ID", "AGT-1")
	ctx := pkgctx.WithSessionID(pkgctx.WithHostSessionID(pkgctx.WithParentSessionID(context.Background(), "parent-1"), "host-1"), "sess-1")
	secCtx := &pkgctx.SecurityContext{AccountID: "acct-1", Roles: []string{"dev"}, PersonaID: "PER-1"}
	obj := map[string]any{
		objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal,
		"cas_address": "abc", "hash": "def",
	}
	EnsureObjectMetadata(ctx, obj, secCtx, true, nil)
	if _, hasCAS := obj["cas_address"]; hasCAS {
		t.Fatal("expected cas_address stripped for standard actor")
	}
	if obj[ConstVersionContext] != "default" {
		t.Fatalf("version_context = %v, want default", obj[ConstVersionContext])
	}
	EnsureObjectMetadata(ctx, obj, secCtx, false, nil)
	prov, _ := obj[objects.FieldKeyProvenance].(map[string]any)
	if _, ok := prov["last_modified_by"].(map[string]any); !ok {
		t.Fatal("expected last_modified_by on update")
	}
	// System actor create preserves created_by and existing provenance; update without provenance creates it.
	sysObj := map[string]any{objects.FieldKeyID: "GOAL-2", objects.FieldKeyCreatedBy: "custom-actor"}
	EnsureObjectMetadata(ctx, sysObj, pkgctx.NewSystemSecurityContext(), true, nil)
	delete(sysObj, objects.FieldKeyProvenance)
	EnsureObjectMetadata(ctx, sysObj, pkgctx.NewSystemSecurityContext(), false, nil)
	if _, ok := sysObj[objects.FieldKeyProvenance].(map[string]any); !ok {
		t.Fatal("expected provenance created on update when missing")
	}
	ensureCreateProvenance(ctx, nil, secCtx, "a", "t")
	ensureUpdateProvenance(ctx, nil, secCtx, "a", "t")
}

func TestPlan370Group10_StorageCommon_NamespaceAndIDValidation(t *testing.T) {
	t.Parallel()
	nilAdapter := &IDValidatorAdapter{}
	if got := nilAdapter.InferKindFromID("GOAL-1"); got != "" {
		t.Fatalf("nil adapter InferKindFromID = %q, want empty", got)
	}
	if err := ValidateIDFormatStrict(nil, "anything", objects.KindGoal); err != nil {
		t.Fatalf("ValidateIDFormatStrict(nil) = %v, want nil", err)
	}
	v := validation.NewIDValidator(t.TempDir())
	adapter := &IDValidatorAdapter{IDValidator: v}
	infKind := adapter.InferKindFromID("GOAL-1")
	if infKind == "" {
		t.Fatal("empty infKind")
	}
	if err := ValidateIDFormatStrict(v, "bad-id", objects.KindGoal); err == nil {
		t.Fatal("expected error for invalid goal ID")
	}
	if err := formatInvalidIDFormatError(nil, objects.KindGoal, "bad-id"); err == nil {
		t.Fatal("expected error from formatInvalidIDFormatError(nil)")
	}
	obj := map[string]any{
		objects.FieldKeyID:          "GOAL-1",
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyNamespaceID: "invalid namespace!",
	}
	ensureObjectNamespaceMetadata(obj, adapter)
	obj2 := map[string]any{objects.FieldKeyID: "GOAL-2"}
	ensureObjectNamespaceMetadata(obj2, adapter)
}

func TestPlan370Group10_StreamCurrentState_EdgeCases(t *testing.T) {
	t.Parallel()
	if err := WriteStreamBackedCurrentState("", "k", "id", []byte("a")); err != nil {
		t.Fatalf("empty root WriteStreamBackedCurrentState = %v", err)
	}
	if data, ok := ReadStreamBackedCurrentState("", "k", "id"); ok || data != nil {
		t.Fatalf("expected (nil,false), got (%v,%v)", data, ok)
	}
	if StreamCurrentPathExists("", "k", "id") {
		t.Fatal("expected false for empty root")
	}
	if err := RemoveStreamBackedCurrentState("", "k", "id"); err != nil {
		t.Fatalf("empty root RemoveStreamBackedCurrentState = %v", err)
	}

	rootAsFile := filepath.Join(t.TempDir(), "file")
	if err := fileutil.WriteFile(rootAsFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := WriteStreamBackedCurrentState(rootAsFile, objects.KindAuditEvent, "AUD:1/2", []byte("id: AUD:1/2\n")); err == nil {
		t.Fatal("expected error writing under file root")
	}

	root := t.TempDir()
	if got := GetStreamBackedObjectFilePath(root, objects.KindAuditEvent, "AUD-1"); got != "" {
		t.Fatalf("expected empty path before write, got %q", got)
	}
	if err := WriteStreamBackedCurrentState(root, objects.KindAuditEvent, "AUD:1/2", []byte("id: AUD:1/2\n")); err != nil {
		t.Fatalf("WriteStreamBackedCurrentState: %v", err)
	}
	gotPath := GetStreamBackedObjectFilePath(root, objects.KindAuditEvent, "AUD:1/2")
	if !IsStreamCurrentPath(root, gotPath) {
		t.Fatalf("expected IsStreamCurrentPath=true for %q", gotPath)
	}
	readBytes, ok := ReadStreamBackedCurrentState(root, objects.KindAuditEvent, "AUD:1/2")
	if !ok {
		t.Fatal("expected ReadStreamBackedCurrentState to succeed")
	}
	if parsed, err := ParseStreamBackedCurrentState(readBytes); err != nil || parsed[objects.FieldKeyID] != "AUD:1/2" {
		t.Fatalf("ParseStreamBackedCurrentState = (%v,%v)", parsed, err)
	}
	if _, err := ParseStreamBackedCurrentState([]byte(":\n\t[invalid")); err == nil {
		t.Fatal("expected YAML parse error")
	}
	if err := RemoveStreamBackedCurrentState(root, objects.KindAuditEvent, "AUD:1/2"); err != nil {
		t.Fatalf("RemoveStreamBackedCurrentState: %v", err)
	}
}

func TestPlan370Group10_StreamDeltaConfig_Resolution(t *testing.T) {
	if got := getStreamDeltaFieldsForKind("", objects.KindChangeJournalEntry); len(got) == 0 {
		t.Fatal("expected builtin change journal fields")
	}
	if got := getStreamDeltaFieldsForKind("", objects.KindCommandMetric); len(got) == 0 {
		t.Fatal("expected builtin command metric fields")
	}
	if got := getStreamDeltaFieldsForKind("", "custom_metric"); len(got) == 0 {
		t.Fatal("expected builtin metric fields")
	}
	if got := getStreamDeltaFieldsForKind("", objects.KindGoal); got != nil {
		t.Fatalf("expected nil for non-stream kind, got %v", got)
	}

	root := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "delta.yaml")
	if err := fileutil.WriteFile(cfgPath, []byte("change_journal_entry:\n  - id\nmetric:\n  - id\n  - metric_type\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile cfg: %v", err)
	}
	t.Setenv("ZQK_STREAM_DELTA_FIELDS_CONFIG", cfgPath)
	if got := getStreamDeltaFieldsForKind(root, "custom_metric"); !slices.Contains(got, "metric_type") {
		t.Fatalf("expected metric fallback fields, got %v", got)
	}

	// Spec with storage_role: runtime_delta merges into delta fields.
	specsDir := filepath.Join(root, paths.ProcessInternalDir, "object_specs")
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll specsDir: %v", err)
	}
	specYAML := "kind: change_journal_entry\nfields:\n  extra_delta_field:\n    type: string\n    checklist:\n      storage_role: runtime_delta\n"
	if err := fileutil.WriteFile(filepath.Join(specsDir, "change_journal_entry.yaml"), []byte(specYAML), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile spec: %v", err)
	}
	if got := getStreamDeltaFieldsForKind(root, objects.KindChangeJournalEntry); !slices.Contains(got, "extra_delta_field") {
		t.Fatalf("expected spec runtime_delta field merged, got %v", got)
	}
}

func TestPlan370Group10_StreamInstanceHelper_Append(t *testing.T) {
	t.Parallel()
	if err := AppendInstanceToStream("", map[string]any{"k": "v"}); err != nil {
		t.Fatalf("empty root: %v", err)
	}
	if err := AppendInstanceToStream(t.TempDir(), map[string]any{}); err != nil {
		t.Fatalf("empty instance: %v", err)
	}
	if err := AppendInstanceToStream(t.TempDir(), map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-1"}); err != nil {
		t.Fatalf("non-stream kind: %v", err)
	}
	if err := AppendInstanceToStream(t.TempDir(), map[string]any{objects.FieldKeyKind: objects.KindAuditEvent}); err != nil {
		t.Fatalf("missing id: %v", err)
	}

	// Uncached root triggers AppendToStream error.
	uncachedRoot := t.TempDir()
	err := AppendInstanceToStream(uncachedRoot, map[string]any{
		objects.FieldKeyKind: objects.KindAuditEvent,
		objects.FieldKeyID:   "AUD-1",
	})
	if err == nil {
		t.Fatal("expected error when path alias cache is not ready")
	}

	root := t.TempDir()
	if err := EnsurePathAliasCacheReady(root); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady: %v", err)
	}
	if err := AppendInstanceToStream(root, map[string]any{
		objects.FieldKeyKind:      objects.KindAuditEvent,
		objects.FieldKeyID:        "AUD-1",
		objects.FieldKeyCreatedAt: "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatalf("AppendInstanceToStream valid: %v", err)
	}
	if err := AppendInstanceToStream(root, map[string]any{
		objects.FieldKeyKind:      objects.KindAuditEvent,
		objects.FieldKeyID:        "AUD-2",
		objects.FieldKeyCreatedAt: "not-rfc3339",
	}); err != nil {
		t.Fatalf("AppendInstanceToStream invalid created_at fallback: %v", err)
	}
}

func TestPlan370Group10_StreamPathResolver_EdgeAndRefresh(t *testing.T) {
	t.Parallel()
	if m := BuildPathAliasMapForProject(""); m != nil {
		t.Fatalf("expected nil map for empty root, got %v", m)
	}
	BuildPathAliasCacheForProject("")
	if err := EnsurePathAliasCacheReady(""); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady empty: %v", err)
	}
	if dir, err := GetStreamSegmentDir("", objects.KindAuditEvent); err != nil || dir != "" {
		t.Fatalf("GetStreamSegmentDir empty = (%q,%v)", dir, err)
	}
	if _, err := GetStreamSegmentDir(t.TempDir(), objects.KindAuditEvent); err == nil {
		t.Fatal("expected error when cache not built")
	}

	root := t.TempDir()
	BuildStreamPathCache(root)
	if dir, err := GetStreamSegmentDir(root, objects.KindAuditEvent); err != nil || dir == "" {
		t.Fatalf("GetStreamSegmentDir = (%q,%v)", dir, err)
	}

	// Empty projectRoot with nil ctx.
	//nolint:staticcheck // Intentionally testing nil context handling
	if err := <-RefreshPathCacheForProject(nil, "", nil, nil); err != nil {
		t.Fatalf("RefreshPathCacheForProject empty root: %v", err)
	}

	// Pre-canceled context invokes OnComplete with context.Canceled.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var gotCancelErr error
	err := <-RefreshPathCacheForProject(canceledCtx, root, nil, &PathCacheRefreshOptions{
		OnComplete: func(e error) { gotCancelErr = e },
	})
	if !errors.Is(err, context.Canceled) || !errors.Is(gotCancelErr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got err=%v cb=%v", err, gotCancelErr)
	}

	// Failing provider List propagates error; valid provider indexes doc_entry paths.
	failing := &plan370FailingStorage{ObjectStorageProvider: &MockObjectStorage{objects: map[string]map[string]any{}}, failList: true}
	var completed atomic.Bool
	err = <-RefreshPathCacheForProject(context.Background(), root, failing, &PathCacheRefreshOptions{
		HeartbeatInterval: time.Millisecond,
		OnHeartbeat:       func(string) {},
		OnComplete:        func(error) { completed.Store(true) },
	})
	if err == nil || !completed.Load() {
		t.Fatalf("expected list error and OnComplete called, got err=%v completed=%v", err, completed.Load())
	}
	withDocs := &plan370DocListStorage{
		ObjectStorageProvider: &MockObjectStorage{objects: map[string]map[string]any{}},
		docs:                  []map[string]any{{objects.FieldKeyID: "DOC-1", objects.FieldKeyPath: "docs/guides/TEST.md"}},
	}
	if err := <-RefreshPathCacheForProject(context.Background(), root, withDocs, nil); err != nil {
		t.Fatalf("RefreshPathCacheForProject with docs: %v", err)
	}
	RefreshPathCacheForProjectAsync(root, nil)
}

type plan370DocListStorage struct {
	ObjectStorageProvider
	docs []map[string]any
}

//nolint:gocritic // Interface requires value semantics for ListFilter
func (d *plan370DocListStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *plan370G10StorageCtx, filter ListFilter) (*QueryResult, error) {
	return &QueryResult{Objects: d.docs}, nil
}
