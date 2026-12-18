package rollback

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const testEmptyID = ""

func TestCapture_Disabled(t *testing.T) {
	_ = zqkenv.RollbackCaptureDisabled().Set("1")
	defer func() {
		_ = zqkenv.RollbackCaptureDisabled().Unset()
		_ = DefaultConfig()
	}()
	// Reset config cache by running DefaultConfig after env set
	_ = DefaultConfig()

	dir := t.TempDir()
	id, err := Capture(dir, ScopeTypeLifecycle, "plan:1", func() ([]ObjectState, error) {
		return []ObjectState{{Kind: "backlog_item", ID: "BLI-1", State: map[string]any{objects.FieldKeyStatus: "complete"}}}, nil
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if id != testEmptyID {
		t.Errorf("Capture with disabled: expected empty ID, got %q", id)
	}
}

func TestCapture_Apply_List(t *testing.T) {
	t.Parallel()
	if config.StorageRollbackCaptureDisabled().Safe() {
		t.Skip("capture disabled by env")
	}
	dir := t.TempDir()
	states := []ObjectState{
		{Kind: "backlog_item", ID: "BLI-1", State: map[string]any{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: "backlog_item", objects.FieldKeyStatus: "complete"}},
	}
	id, err := Capture(dir, ScopeTypeMaintenance, "task-1", func() ([]ObjectState, error) { return states, nil })
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if id == testEmptyID {
		t.Error("Capture: expected non-empty ID")
	}

	metas, err := List(dir, 10, 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 || metas[0].ID != id {
		t.Errorf("List: got %+v", metas)
	}

	// Apply requires a storage provider that can Update; we only verify Get returns the point
	p, err := Get(dir, id)
	if err != nil || p == nil {
		t.Fatalf("Get: %v", err)
	}
	if len(p.ObjectStates) != 1 || p.ObjectStates[0].ID != "BLI-1" {
		t.Errorf("Get: got %+v", p)
	}
}

func TestSnapshotObjectStates_EmptyRefs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	got, err := SnapshotObjectStates(ctx, nil, nil)
	if err != nil {
		t.Fatalf("SnapshotObjectStates: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected 0 states, got %d", len(got))
	}
}

func TestSnapshotObjectStates_MockStorage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mock := &mockRollbackStorage{
		objects: map[string]map[string]any{
			"BLI-1": {objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: "backlog_item", objects.FieldKeyStatus: "complete"},
			"PRI-1": {objects.FieldKeyID: "PRI-1", objects.FieldKeyKind: "priority_plan", objects.FieldKeyStatus: "active"},
		},
	}
	refs := []ObjectRef{{Kind: "backlog_item", ID: "BLI-1"}, {Kind: "priority_plan", ID: "PRI-1"}}
	got, err := SnapshotObjectStates(ctx, mock, refs)
	if err != nil {
		t.Fatalf("SnapshotObjectStates: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 states, got %d", len(got))
	}
	byID := make(map[string]ObjectState)
	for _, s := range got {
		byID[s.ID] = s
	}
	if byID["BLI-1"].State[objects.FieldKeyStatus] != "complete" || byID["PRI-1"].State[objects.FieldKeyStatus] != "active" {
		t.Errorf("SnapshotObjectStates: got %+v", got)
	}
}

type mockRollbackStorage struct {
	objects map[string]map[string]any
}

func (m *mockRollbackStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := m.objects[id]; ok {
		return obj, nil
	}
	return nil, fileutil.ErrNotExist
}

func (m *mockRollbackStorage) GenerateID(ctx context.Context, kind string) (string, error) {
	return "MOCK-123", nil
}

func (m *mockRollbackStorage) Create(context.Context, *pkgctx.SecurityContext, map[string]any) error {
	return nil
}
func (m *mockRollbackStorage) Update(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
	return nil
}
func (m *mockRollbackStorage) Delete(context.Context, *pkgctx.SecurityContext, string, bool) error {
	return nil
}
func (m *mockRollbackStorage) List(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
	// Return empty list so ReconstructStateAtTimestamp returns current state (no journal entries after snapshot).
	return &storage.QueryResult{Objects: []map[string]any{}}, nil
}
func (m *mockRollbackStorage) Count(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (int, error) {
	return 0, nil
}
func (m *mockRollbackStorage) GetRelated(context.Context, *pkgctx.SecurityContext, string, string, int) ([]map[string]any, error) {
	return nil, nil
}
func (m *mockRollbackStorage) GetPath(context.Context, *pkgctx.SecurityContext, string, string) ([]map[string]any, error) {
	return nil, nil
}
func (m *mockRollbackStorage) GetNeighbors(context.Context, *pkgctx.SecurityContext, string, string) ([]map[string]any, error) {
	return nil, nil
}
func (m *mockRollbackStorage) Exists(context.Context, *pkgctx.SecurityContext, string) (bool, error) {
	return false, nil
}
func (m *mockRollbackStorage) BeginTransaction(context.Context) (storage.ObjectTransaction, error) {
	return nil, nil
}
func (m *mockRollbackStorage) Query(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.Query) (*storage.QueryResult, error) {
	return nil, nil
}
func (m *mockRollbackStorage) Aggregate(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.ListFilter, []storage.Aggregation) (*storage.AggregateResult, error) {
	return nil, nil
}
func (m *mockRollbackStorage) Search(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.SearchQuery) (*storage.SearchResult, error) {
	return nil, nil
}
func (m *mockRollbackStorage) BulkCreate(context.Context, *pkgctx.SecurityContext, []map[string]any) (*storage.BulkResult, error) {
	return nil, nil
}
func (m *mockRollbackStorage) BulkUpdate(context.Context, *pkgctx.SecurityContext, []storage.BulkUpdateItem) (*storage.BulkResult, error) {
	return nil, nil
}
func (m *mockRollbackStorage) BulkGet(context.Context, *pkgctx.SecurityContext, []string) (*storage.BulkResult, error) {
	return nil, nil
}
func (m *mockRollbackStorage) BulkDelete(context.Context, *pkgctx.SecurityContext, []string, bool) (*storage.BulkResult, error) {
	return nil, nil
}
func (m *mockRollbackStorage) Move(context.Context, *pkgctx.SecurityContext, string, string, bool) error {
	return nil
}
func (m *mockRollbackStorage) Rename(context.Context, *pkgctx.SecurityContext, string, string, bool) error {
	return nil
}

// TestApplyReconstruct_NoJournalEntries runs ApplyReconstruct when there are no change journal
// entries after the target timestamp (reconstruction returns current state, then we "apply" it).
func TestApplyReconstruct_NoJournalEntries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	mock := &mockRollbackStorage{
		objects: map[string]map[string]any{
			"BLI-1": {objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: "backlog_item", objects.FieldKeyStatus: "complete"},
		},
	}
	refs := []ObjectRef{{Kind: "backlog_item", ID: "BLI-1"}}
	targetTimestamp := time.Now().UTC().Add(-time.Hour)
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	err := ApplyReconstruct(ctx, t.TempDir(), targetTimestamp, refs, mock, logger)
	if err != nil {
		t.Fatalf("ApplyReconstruct: %v", err)
	}
}

func (m *mockRollbackStorage) Shutdown(context.Context) error { return nil }

type recordingRollbackStorage struct {
	mockRollbackStorage
	failUpdateIDs map[string]error
	failReadIDs   map[string]error
	updateLog     []string
}

func (r *recordingRollbackStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if err, fail := r.failReadIDs[id]; fail {
		return nil, err
	}
	obj, err := r.mockRollbackStorage.Read(ctx, secCtx, id)
	if err != nil {
		return nil, err
	}
	return maps.Clone(obj), nil
}

func (r *recordingRollbackStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	r.updateLog = append(r.updateLog, id+":"+stringValue(updates[objects.FieldKeyStatus]))
	if err, fail := r.failUpdateIDs[id]; fail {
		return err
	}
	r.objects[id] = maps.Clone(updates)
	return nil
}

func stringValue(v any) string {
	s, _ := v.(string)
	return s
}

// Acceptance evidence for BLI-1797584612150166000-18208ad6: F-REL-006 mid-batch rollback compensation.
func TestApply_MidBatchFailureCompensatesInReverseOrder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	pointID := "rb-midbatch-apply"
	if err := store.Append(&RollbackPoint{
		ID:        pointID,
		Timestamp: time.Now().UTC(),
		ScopeType: ScopeTypeLifecycle,
		ScopeID:   "PRI-1",
		ObjectStates: []ObjectState{
			{Kind: "goal", ID: "G-1", State: map[string]any{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyStatus: "restored-g1"}},
			{Kind: "requirement", ID: "R-1", State: map[string]any{objects.FieldKeyID: "R-1", objects.FieldKeyKind: "requirement", objects.FieldKeyStatus: "restored-r1"}},
			{Kind: "backlog_item", ID: "B-1", State: map[string]any{objects.FieldKeyID: "B-1", objects.FieldKeyKind: "backlog_item", objects.FieldKeyStatus: "restored-b1"}},
		},
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	rec := &recordingRollbackStorage{
		mockRollbackStorage: mockRollbackStorage{
			objects: map[string]map[string]any{
				"G-1": {objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyStatus: "current-g1"},
				"R-1": {objects.FieldKeyID: "R-1", objects.FieldKeyKind: "requirement", objects.FieldKeyStatus: "current-r1"},
				"B-1": {objects.FieldKeyID: "B-1", objects.FieldKeyKind: "backlog_item", objects.FieldKeyStatus: "current-b1"},
			},
		},
		failUpdateIDs: map[string]error{
			"B-1": errors.New("injected mid-batch failure"),
		},
	}

	err = Apply(context.Background(), dir, pointID, rec)
	if err == nil {
		t.Fatal("expected Apply to fail on B-1")
	}
	if !strings.Contains(err.Error(), "backlog_item/B-1") {
		t.Fatalf("expected error mentioning backlog_item/B-1, got: %v", err)
	}

	wantOrder := []string{
		"G-1:restored-g1",
		"R-1:restored-r1",
		"B-1:restored-b1",
		"R-1:current-r1",
		"G-1:current-g1",
	}
	if !slices.Equal(rec.updateLog, wantOrder) {
		t.Fatalf("unexpected update/compensation order: got %v, want %v", rec.updateLog, wantOrder)
	}
	if rec.objects["G-1"][objects.FieldKeyStatus] != "current-g1" ||
		rec.objects["R-1"][objects.FieldKeyStatus] != "current-r1" ||
		rec.objects["B-1"][objects.FieldKeyStatus] != "current-b1" {
		t.Fatalf("expected all objects restored to pre-batch state, got: %+v", rec.objects)
	}
}

func TestApply_CompensationFailureSurfaced(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	pointID := "rb-comp-fail"
	if err := store.Append(&RollbackPoint{
		ID:        pointID,
		Timestamp: time.Now().UTC(),
		ScopeType: ScopeTypeLifecycle,
		ScopeID:   "PRI-2",
		ObjectStates: []ObjectState{
			{Kind: "goal", ID: "G-1", State: map[string]any{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyStatus: "restored-g1"}},
			{Kind: "requirement", ID: "R-1", State: map[string]any{objects.FieldKeyID: "R-1", objects.FieldKeyKind: "requirement", objects.FieldKeyStatus: "restored-r1"}},
			{Kind: "backlog_item", ID: "B-1", State: map[string]any{objects.FieldKeyID: "B-1", objects.FieldKeyKind: "backlog_item", objects.FieldKeyStatus: "restored-b1"}},
		},
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}

	calls := 0
	rec := &cycle202MockStorage{
		mockRollbackStorage: mockRollbackStorage{
			objects: map[string]map[string]any{
				"G-1": {objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyStatus: "current-g1"},
				"R-1": {objects.FieldKeyID: "R-1", objects.FieldKeyKind: "requirement", objects.FieldKeyStatus: "current-r1"},
				"B-1": {objects.FieldKeyID: "B-1", objects.FieldKeyKind: "backlog_item", objects.FieldKeyStatus: "current-b1"},
			},
		},
	}
	rec.readFn = func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
		return maps.Clone(rec.objects[id]), nil
	}
	rec.updateFn = func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
		calls++
		if id == "B-1" {
			return errors.New("primary update boom")
		}
		if id == "R-1" && updates[objects.FieldKeyStatus] == "current-r1" {
			return errors.New("compensation r1 boom")
		}
		rec.objects[id] = maps.Clone(updates)
		return nil
	}

	err = Apply(context.Background(), dir, pointID, rec)
	if err == nil {
		t.Fatal("expected error from Apply")
	}
	if !strings.Contains(err.Error(), "primary update boom") || !strings.Contains(err.Error(), "compensation r1 boom") {
		t.Fatalf("expected both primary and compensation errors surfaced, got: %v", err)
	}
	// G-1 compensation still ran even though R-1 compensation failed.
	if rec.objects["G-1"][objects.FieldKeyStatus] != "current-g1" {
		t.Fatalf("expected G-1 compensated despite R-1 compensation failure, got: %+v", rec.objects["G-1"])
	}
	if calls != 5 {
		t.Fatalf("expected 5 update calls (3 forward + 2 reverse compensations), got %d", calls)
	}
}

func TestApplyReconstruct_MidBatchFailureCompensatesInReverseOrder(t *testing.T) {
	t.Parallel()

	rec := &recordingRollbackStorage{
		mockRollbackStorage: mockRollbackStorage{
			objects: map[string]map[string]any{
				"G-1": {objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyStatus: "pre-g1"},
				"R-1": {objects.FieldKeyID: "R-1", objects.FieldKeyKind: "requirement", objects.FieldKeyStatus: "pre-r1"},
				"B-1": {objects.FieldKeyID: "B-1", objects.FieldKeyKind: "backlog_item", objects.FieldKeyStatus: "pre-b1"},
			},
		},
		failReadIDs: map[string]error{
			"B-1": errors.New("read b1 failed mid-batch"),
		},
	}

	refs := []ObjectRef{
		{Kind: "goal", ID: "G-1"},
		{Kind: "requirement", ID: "R-1"},
		{Kind: "backlog_item", ID: "B-1"},
	}
	err := ApplyReconstruct(context.Background(), t.TempDir(), time.Now().UTC().Add(-time.Hour), refs, rec, nil)
	if err == nil {
		t.Fatal("expected ApplyReconstruct to fail on B-1 read")
	}
	if !strings.Contains(err.Error(), "rollback reconstruct read backlog_item/B-1") {
		t.Fatalf("unexpected error: %v", err)
	}

	wantOrder := []string{
		"G-1:pre-g1",
		"R-1:pre-r1",
		"R-1:pre-r1",
		"G-1:pre-g1",
	}
	if !slices.Equal(rec.updateLog, wantOrder) {
		t.Fatalf("unexpected reconstruct update/compensation order: got %v, want %v", rec.updateLog, wantOrder)
	}
	if rec.objects["G-1"][objects.FieldKeyStatus] != "pre-g1" || rec.objects["R-1"][objects.FieldKeyStatus] != "pre-r1" {
		t.Fatalf("expected G-1 and R-1 restored, got: %+v", rec.objects)
	}
}
