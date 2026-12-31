package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/file"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type group06QueryConn struct {
	mockGraphConnection
	execFn func(ctx context.Context, q provider.Query) (*provider.QueryResult, error)
}

func (c *group06QueryConn) ExecuteQuery(ctx context.Context, q provider.Query) (*provider.QueryResult, error) {
	if c.execFn != nil {
		return c.execFn(ctx, q)
	}
	return &provider.QueryResult{Rows: []map[string]any{}}, nil
}

type group06Reader struct {
	obj map[string]any
	err error
}

func (r group06Reader) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	return r.obj, r.err
}

func newGroup06GraphStorage(t *testing.T, conn provider.GraphConnection) *GraphObjectStorage {
	t.Helper()
	g, err := NewGraphObjectStorage(conn, "")
	if err != nil {
		t.Fatalf("NewGraphObjectStorage: %v", err)
	}
	return g
}

func TestPlan370Group06_UpdateLockPathsAndErrors(t *testing.T) {
	tmp := t.TempDir()
	fProcess := &FileObjectStorage{processDir: filepath.Join(tmp, "process")}
	if p := fProcess.objectUpdateLockPath("BLI-1"); !strings.Contains(p, "locks") {
		t.Fatalf("expected processDir fallback lock path, got %q", p)
	}
	fEmpty := &FileObjectStorage{}
	if p := fEmpty.objectUpdateLockPath("BLI-1"); p != "" {
		t.Fatalf("expected empty lock path, got %q", p)
	}
	called := false
	if err := fEmpty.withObjectUpdateLock(context.Background(), "BLI-1", func() error {
		called = true
		return nil
	}); err != nil || !called {
		t.Fatalf("expected fn called on empty lock path, err=%v called=%v", err, called)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := fProcess.withObjectUpdateLock(canceled, "BLI-1", func() error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected Canceled, got %v", err)
	}
}

func TestPlan370Group06_UpdateLockContentionAndRefresh(t *testing.T) {
	st := newDeadlineTestFileStorage(t)
	lockPath := st.objectUpdateLockPath("BLI-LOCK-CONTEND")
	if err := fileutil.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	fl, err := file.NewFileLockWithConfig(lockPath, file.FileLockConfig{StaleLockTTL: 10 * time.Second})
	if err != nil {
		t.Fatalf("NewFileLockWithConfig: %v", err)
	}
	defer func() {
		if err := fl.Close(); err != nil {
			t.Log(err)
		}
	}()
	if err := fl.LockWithTimeout(time.Second); err != nil {
		t.Fatalf("LockWithTimeout: %v", err)
	}
	defer func() {
		if err := fl.Unlock(); err != nil {
			t.Log(err)
		}
	}()

	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	if err := st.withObjectUpdateLock(expiredCtx, "BLI-LOCK-CONTEND", func() error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}

	shortCtx, cancelShort := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancelShort()
	if err := st.withObjectUpdateLock(shortCtx, "BLI-LOCK-CONTEND", func() error { return nil }); err == nil {
		t.Fatal("expected lock timeout error under contention")
	}

	(&FileObjectStorage{}).refreshCASIndexBeforeUpdate("BLI-1")
	st.refreshCASIndexBeforeUpdate("UNKNOWN-PREFIX-1")
	st.refreshCASIndexBeforeUpdate("BLI-1")
}

func TestPlan370Group06_MergeFieldLifecycleAndSlices(t *testing.T) {
	if ft, lm := extractSpecFieldLifecycleRules(nil, "a"); ft != "" || lm != "" {
		t.Fatalf("expected empty for nil spec, got %q %q", ft, lm)
	}
	spec := &objects.Spec{ResolvedFields: map[string]any{
		"bad":  "not-a-map",
		"nocl": map[string]any{"type": "string"},
		"ro":   map[string]any{"type": "string", "checklist": map[string]any{"lifecycle": "read-only"}},
		"app":  map[string]any{"type": "list", "checklist": map[string]any{"origin_lifecycle": "append-only"}},
	}}
	if _, lm := extractSpecFieldLifecycleRules(spec, "bad"); lm != "" {
		t.Fatalf("expected empty lifecycle for non-map, got %q", lm)
	}
	if _, lm := extractSpecFieldLifecycleRules(spec, "ro"); lm != "read-only" {
		t.Fatalf("expected read-only, got %q", lm)
	}
	if !isImmutableUpdateField("ro", "read-only") || !isImmutableUpdateField("hash", "") {
		t.Fatal("expected immutable fields")
	}
	if !isAppendOnlyUpdateField(objects.KindConvergenceSession, objects.FieldKeyActivityLog, "", "") {
		t.Fatal("expected convergence_session activity_log to be append-only")
	}
	if _, ok := mergeAppendOnlyUpdateSlice([]string{"a"}, []string{}); ok {
		t.Fatal("expected empty slice merge to return false")
	}
	if got, ok := mergeAppendOnlyUpdateSlice([]string{"a"}, []int{1, 2}); !ok || len(got) != 3 {
		t.Fatalf("expected merged slice len 3, got %v %v", got, ok)
	}
	if got, ok := mergeAppendOnlyUpdateSlice("not-slice", "scalar"); !ok || len(got) != 1 {
		t.Fatalf("expected scalar fallback len 1, got %v %v", got, ok)
	}
}

func TestPlan370Group06_MergeMetadataPriorityAndMetadataValue(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		obj  map[string]any
		key  string
		want bool
	}{
		{nil, "k", false},
		{map[string]any{}, "k", false},
		{map[string]any{"k": nil}, "k", false},
		{map[string]any{"k": "  "}, "k", false},
		{map[string]any{"k": "ok"}, "k", true},
		{map[string]any{"k": time.Time{}}, "k", false},
		{map[string]any{"k": now}, "k", true},
		{map[string]any{"k": 42}, "k", true},
	}
	for _, tc := range cases {
		if got := hasNonEmptyMetadataValue(tc.obj, tc.key); got != tc.want {
			t.Fatalf("hasNonEmptyMetadataValue(%v, %q)=%v want %v", tc.obj, tc.key, got, tc.want)
		}
	}

	existing := map[string]any{objects.FieldKeyPriority: "P0"}
	syncBacklogPriorityPairOnUpdate(objects.KindBacklogItem, existing, map[string]any{objects.FieldKeyPriority: "P0"})
	if existing[objects.FieldKeyPriorityTier] == "" {
		t.Fatal("expected priority_tier synced from priority")
	}
	existing2 := map[string]any{objects.FieldKeyPriorityTier: "tier_1"}
	syncBacklogPriorityPairOnUpdate(objects.KindBacklogItem, existing2, map[string]any{objects.FieldKeyPriorityTier: "tier_1"})
	if existing2[objects.FieldKeyPriority] == "" {
		t.Fatal("expected priority synced from priority_tier")
	}
	syncBacklogPriorityPairOnUpdate(objects.KindGoal, existing2, map[string]any{objects.FieldKeyPriority: "P2"})
}

func TestPlan370Group06_MergeFieldsAndBreakGlass(t *testing.T) {
	st := newDeadlineTestFileStorage(t)
	ctx := pkgctx.WithLifecycleBreakGlass(pkgctx.NewSystemContext(), "plan370-test")
	sec := pkgctx.NewSystemSecurityContext()
	p := &fileObjectUpdatePrep{
		ctx:          ctx,
		secCtx:       sec,
		kind:         objects.KindBacklogItem,
		id:           "BLI-MERGE-1",
		isBuiltIn:    true,
		hasAdminRole: true,
		spec: &objects.Spec{ResolvedFields: map[string]any{
			"tags": map[string]any{"type": "list", "checklist": map[string]any{"origin_lifecycle": "append-only"}},
		}},
		existing: map[string]any{
			objects.FieldKeyID:     "BLI-MERGE-1",
			objects.FieldKeyKind:   objects.KindBacklogItem,
			"tags":                 []any{"t1"},
			"obsolete":             "drop",
			objects.FieldKeyStatus: objects.ObjectStatusExploring,
		},
		updates: map[string]any{
			objects.FieldKeyID:        "BLI-MERGE-2",
			objects.FieldKeyKind:      objects.KindGoal,
			"obsolete":                nil,
			"tags":                    []any{"t2"},
			objects.FieldKeyUpdatedAt: "2026-01-01T00:00:00Z",
			objects.FieldKeyUpdatedBy: "custom-actor",
		},
		idUpdated: true,
	}
	mergeUpdateFieldsIntoExisting(p)
	if p.existing[objects.FieldKeyID] != "BLI-MERGE-2" || p.existing["obsolete"] != nil {
		t.Fatalf("unexpected merged id/unset: %v", p.existing)
	}
	st.preserveAndEnsureUpdateMetadata(ctx, sec, p.existing, p.updates, map[string]any{}, p.kind, p.id, true, true)
	if p.existing[objects.FieldKeyUpdatedAt] != "2026-01-01T00:00:00Z" || p.existing[objects.FieldKeyUpdatedBy] != "custom-actor" {
		t.Fatalf("expected break-glass updated_at/by preserved, got %v", p.existing)
	}
}

func TestPlan370Group06_MergeStripStreamEnvelopeAndWorkstream(t *testing.T) {
	existing := map[string]any{StreamFieldEntryHash: "e1", StreamFieldPrevHash: "p1", StreamFieldSigner: "s1"}
	prev := map[string]any{StreamFieldEntryHash: "e1", StreamFieldPrevHash: "p1", StreamFieldSigner: "s1"}
	updates := map[string]any{StreamFieldEntryHash: "e2"}
	spec := &objects.Spec{ResolvedFields: map[string]any{StreamFieldSigner: map[string]any{"type": "string"}}}
	stripStreamChainEnvelopeFields(existing, prev, updates, spec)
	if _, ok := existing[StreamFieldPrevHash]; ok {
		t.Fatal("expected undeclared prev_hash stripped")
	}
	if existing[StreamFieldEntryHash] != "e1" || existing[StreamFieldSigner] != "s1" {
		t.Fatalf("expected caller-supplied and spec-declared preserved, got %v", existing)
	}

	st := newDeadlineTestFileStorage(t)
	err := st.validateAndDispatchUpdateState(
		pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(),
		map[string]any{objects.FieldKeyID: "WS-1", objects.FieldKeyKind: objects.KindWorkstream},
		map[string]any{"title": "x"}, map[string]any{}, nil, objects.KindWorkstream, "WS-1", "",
	)
	if err == nil {
		t.Fatal("expected workstream validation error on incomplete object")
	}
}

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("marshal boom")
}

func TestPlan370Group06_NonCASImplAndHelpers(t *testing.T) {
	st := newDeadlineTestFileStorage(t)
	ctx := pkgctx.NewSystemContext()
	sec := pkgctx.NewSystemSecurityContext()
	if err := st.UpdateNonCASPathForTest(ctx, sec, "nonexistent_kind", "NOPE-1", "", false, nil, nil, nil, "", "", nil, ""); err == nil {
		t.Fatal("expected getObjectFilePath error for unknown kind")
	}
	syncAndCloseFileOrLog(nil)
	logUnexpectedNonCASUpdateErr(nil)
	logUnexpectedNonCASUpdateErr(ErrObjectNotFound)
	logUnexpectedNonCASUpdateErr(errors.New("unexpected disk failure"))

	fields := collectUpdateChangedFields(map[string]any{
		objects.FieldKeyUpdatedAt: "t",
		objects.FieldKeyUpdatedBy: "u",
		FieldKeyExpectedUpdatedAt: "e",
		"title":                   "new",
	})
	if len(fields) != 1 || fields[0] != "title" {
		t.Fatalf("unexpected changed fields: %v", fields)
	}
	if _, err := st.readOrMarshalNonCASFileData(objects.KindGoal, "GOAL-1", filepath.Join(t.TempDir(), "missing.yaml"), map[string]any{"bad": failingYAMLMarshaler{}}, true); err == nil {
		t.Fatal("expected error when both file missing and marshal fails")
	}
	if data, err := st.readOrMarshalNonCASFileData(objects.KindGoal, "GOAL-1", filepath.Join(t.TempDir(), "missing.yaml"), map[string]any{"bad": failingYAMLMarshaler{}}, false); err != nil || data != nil {
		t.Fatalf("expected nil,nil when failIfBothUnreadable=false, got %v %v", data, err)
	}
}

func TestPlan370Group06_NonCASOptimisticAndLifecycleHook(t *testing.T) {
	st := newDeadlineTestFileStorage(t)
	ctx := pkgctx.WithRelaxedValidation(pkgctx.NewSystemContext(), true)
	sec := pkgctx.NewSystemSecurityContext()
	obj := map[string]any{
		objects.FieldKeyID:          "PRI-G06-1",
		objects.FieldKeyKind:        objects.KindPriorityPlan,
		objects.FieldKeyTitle:       "Plan",
		objects.FieldKeyDescription: "Plan description",
		objects.FieldKeyStatus:      "grooming",
	}
	if err := st.Create(ctx, sec, obj); err != nil {
		t.Fatalf("Create: %v", err)
	}
	fpath, err := st.getObjectFilePath("PRI-G06-1", objects.KindPriorityPlan)
	if err != nil {
		t.Fatalf("getObjectFilePath: %v", err)
	}
	latest, err := st.readObjectFileNoCache(fpath)
	if err != nil {
		t.Fatalf("readObjectFileNoCache: %v", err)
	}
	exp := objects.GetString(latest, objects.FieldKeyUpdatedAt)
	if err := st.applyTestModeOptimisticWrite(ctx, sec, objects.KindPriorityPlan, "PRI-G06-1", fpath, latest, map[string]any{"title": "X"}, "wrong-ts"); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
	bgCtx := pkgctx.WithLifecycleBreakGlass(ctx, "plan370-test")
	ups := map[string]any{"title": "Updated", objects.FieldKeyUpdatedAt: "2026-02-02T00:00:00Z", objects.FieldKeyUpdatedBy: "bg"}
	if err := st.UpdateNonCASPathNormalForTest(bgCtx, sec, objects.KindPriorityPlan, "PRI-G06-1", fpath, latest, ups, latest, "grooming", "grooming", ups, exp); err != nil {
		t.Fatalf("UpdateNonCASPathNormalForTest test-mode: %v", err)
	}
	if err := st.triggerNonCASUpdateLifecycleHook(ctx, sec, objects.KindPriorityPlan, "PRI-G06-MISSING", "grooming", "active", latest, true); err == nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := st.triggerNonCASUpdateLifecycleHook(ctx, sec, objects.KindPriorityPlan, "PRI-G06-1", "grooming", "grooming", latest, false); err != nil {
		t.Fatalf("expected nil for unchanged state, got %v", err)
	}
	t.Setenv(config.TestingMode().Name, "false")
	if err := st.updateNonCASOptimistic(ctx, sec, objects.KindPriorityPlan, "PRI-G06-1", fpath, latest, map[string]any{"title": "NonTest"}, latest, "grooming", "grooming", exp); err != nil {
		t.Fatalf("updateNonCASOptimistic non-test-mode: %v", err)
	}
}

func TestPlan370Group06_PrepareTDEAndPermissions(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	for _, badID := range []string{"", ".", "..", "a/b", `a\b`, "a..b"} {
		if _, ok := tdeInboxFilePath("/tmp/root", badID, now); ok {
			t.Fatalf("expected invalid tdeInboxFilePath for %q", badID)
		}
	}
	if _, ok := tdeInboxFilePath("", "CRIT-1", now); ok {
		t.Fatal("expected false for empty root")
	}
	if p, ok := tdeInboxFilePath("/tmp/root", "CRIT-1", now); !ok || !strings.Contains(p, "tde_CRIT-1_20260501120000.json") {
		t.Fatalf("unexpected tde path: %q %v", p, ok)
	}
	nonAdmin := &pkgctx.SecurityContext{AccountID: "user-1", Roles: []string{"viewer"}}
	ksObj := map[string]any{objects.FieldKeyAccountID: "user-2"}
	if err := validateKeystoreUpdatePermissions(nonAdmin, objects.KindKeystoreEntry, ksObj, map[string]any{}); err == nil {
		t.Fatal("expected permission error for other account keystore")
	}
	ownKS := map[string]any{objects.FieldKeyAccountID: "user-1"}
	if err := validateKeystoreUpdatePermissions(nonAdmin, objects.KindKeystoreEntry, ownKS, map[string]any{objects.FieldKeyCredentialHash: "h"}); err == nil {
		t.Fatal("expected error updating credential_hash")
	}
	if err := validateKeystoreUpdatePermissions(nonAdmin, objects.KindKeystoreEntry, ownKS, map[string]any{objects.FieldKeySalt: "s"}); err == nil {
		t.Fatal("expected error updating salt")
	}
}

func TestPlan370Group06_PrepareOptimisticProvenanceAndTDE(t *testing.T) {
	ctx := pkgctx.NewSystemContext()
	existing := map[string]any{
		objects.FieldKeyUpdatedAt: "2026-01-01T00:00:00Z",
		objects.FieldKeyCreatedBy: "sys",
	}
	if _, err := validateOptimisticLockAndProvenance(ctx, existing, map[string]any{FieldKeyExpectedUpdatedAt: "wrong"}); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict, got %v", err)
	}
	if _, err := validateOptimisticLockAndProvenance(ctx, existing, map[string]any{objects.FieldKeyCreatedBy: "other"}); err == nil {
		t.Fatal("expected provenance violation error")
	}
	sameProv := map[string]any{objects.FieldKeyCreatedBy: "sys"}
	if _, err := validateOptimisticLockAndProvenance(ctx, existing, sameProv); err != nil {
		t.Fatalf("expected matching provenance stripped cleanly, got %v", err)
	}
	if _, ok := sameProv[objects.FieldKeyCreatedBy]; ok {
		t.Fatal("expected matching provenance key deleted from updates")
	}

	tmp := t.TempDir()
	userSec := &pkgctx.SecurityContext{AccountID: "user-1", Roles: []string{"developer"}}
	critUpdates := map[string]any{objects.FieldKeyStatus: "complete"}
	applyOccupiableAndTDEGuards(tmp, userSec, objects.KindCriteria, "CRIT-1", map[string]any{}, critUpdates)
	if critUpdates[objects.FieldKeyStatus] != "awaiting_verification" {
		t.Fatalf("expected awaiting_verification, got %v", critUpdates[objects.FieldKeyStatus])
	}
	tcUpdates := map[string]any{objects.FieldKeyStatus: "complete"}
	applyOccupiableAndTDEGuards(tmp, userSec, objects.KindTestCase, "TST-1", map[string]any{objects.FieldKeyStatus: "running"}, tcUpdates)
	if tcUpdates[objects.FieldKeyStatus] != "running" {
		t.Fatalf("expected preserved running status, got %v", tcUpdates[objects.FieldKeyStatus])
	}
	bliUpdates := map[string]any{objects.FieldKeyStatus: objects.ObjectStatusInProgress, objects.FieldKeyClaimedBy: "agent-1"}
	applyOccupiableAndTDEGuards(tmp, userSec, objects.KindBacklogItem, "BLI-1", map[string]any{}, bliUpdates)
	if bliUpdates[objects.FieldKeyClaimedAt] == "" {
		t.Fatal("expected claimed_at populated for occupiable kind")
	}
}

func TestPlan370Group06_PrepareIDAndLifecycle(t *testing.T) {
	sec := pkgctx.NewSystemSecurityContext()
	ctx := pkgctx.WithRelaxedValidation(pkgctx.NewSystemContext(), true)
	st := newDeadlineTestFileStorage(t)
	if err := st.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "GOAL-PREP-1", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "G1", objects.FieldKeyDescription: "Desc", objects.FieldKeyStatus: objects.ObjectStatusActive,
	}); err != nil {
		t.Fatalf("Create G1: %v", err)
	}
	if err := st.Create(ctx, sec, map[string]any{
		objects.FieldKeyID: "GOAL-PREP-2", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "G2", objects.FieldKeyDescription: "Desc", objects.FieldKeyStatus: objects.ObjectStatusActive,
	}); err != nil {
		t.Fatalf("Create G2: %v", err)
	}
	if _, _, err := st.validateNewObjectIDForUpdate(ctx, sec, objects.KindGoal, "GOAL-PREP-1", map[string]any{objects.FieldKeyID: "BAD-ID"}); err == nil {
		t.Fatal("expected invalid new ID error")
	}
	if _, _, err := st.validateNewObjectIDForUpdate(ctx, sec, objects.KindGoal, "GOAL-PREP-1", map[string]any{objects.FieldKeyID: "GOAL-PREP-2"}); err == nil {
		t.Fatal("expected existing new ID error")
	}
	if nid, ok, err := st.validateNewObjectIDForUpdate(ctx, sec, objects.KindGoal, "GOAL-PREP-1", map[string]any{objects.FieldKeyID: "GOAL-PREP-3"}); err != nil || !ok || nid != "GOAL-PREP-3" {
		t.Fatalf("expected valid new ID, got %q %v %v", nid, ok, err)
	}
	if err := st.validateAndApplyLifecycleTransitionForUpdate(ctx, sec, objects.KindGoal, "GOAL-PREP-1", map[string]any{objects.FieldKeyStatus: "complete"}, map[string]any{objects.FieldKeyStatus: "bogus_status"}); err == nil {
		t.Fatal("expected invalid status error")
	}
	if err := st.validateAndApplyLifecycleTransitionForUpdate(ctx, sec, objects.KindGoal, "GOAL-PREP-1", map[string]any{objects.FieldKeyStatus: "complete"}, map[string]any{objects.FieldKeyStatus: "active"}); err == nil {
		t.Fatal("expected illegal transition error")
	}
}

func TestPlan370Group06_GraphAggregateValidationAndErrors(t *testing.T) {
	conn := &group06QueryConn{}
	g := newGroup06GraphStorage(t, conn)
	ctx, sec := pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext()
	if _, err := g.Aggregate(ctx, sec, nil, ListFilter{Kind: objects.KindGoal}, nil); err == nil {
		t.Fatal("expected error for empty aggregations")
	}
	for _, fn := range []AggregationFunction{AggregationSum, AggregationAvg, AggregationMin, AggregationMax, AggregationFunction("unknown")} {
		if _, err := g.Aggregate(ctx, sec, nil, ListFilter{Kind: objects.KindGoal}, []Aggregation{{Function: fn}}); err == nil {
			t.Fatalf("expected error for %s without field", fn)
		}
	}
	conn.execFn = func(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
		return nil, errors.New("connection reset by peer")
	}
	if _, err := g.Aggregate(ctx, sec, nil, ListFilter{Kind: objects.KindGoal}, []Aggregation{{Function: AggregationCount}}); err == nil {
		t.Fatal("expected query execution error")
	}
}

func TestPlan370Group06_GraphAggregateResultsAndGrouping(t *testing.T) {
	conn := &group06QueryConn{execFn: func(_ context.Context, q provider.Query) (*provider.QueryResult, error) {
		if strings.Contains(q.Query, "group_key") {
			return &provider.QueryResult{Rows: []map[string]any{
				{},
				{"no_group_key": 1},
				{"group_key": "active", "count": 3, "sum_points": 10},
			}}, nil
		}
		return &provider.QueryResult{Rows: []map[string]any{}}, nil
	}}
	g := newGroup06GraphStorage(t, conn)
	ctx, sec := pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext()
	aggs := []Aggregation{
		{Function: AggregationCount},
		{Function: AggregationSum, Field: "points"},
		{Function: AggregationAvg, Field: "points", Alias: "avg_pts"},
		{Function: AggregationMin, Field: "points", Alias: "min_pts"},
		{Function: AggregationMax, Field: "points", Alias: "max_pts"},
	}
	resEmpty, err := g.Aggregate(ctx, sec, nil, ListFilter{
		Kind:    objects.KindBacklogItem,
		Filters: map[string]any{"status": "active", "points": map[string]any{"$gt": 0}},
	}, aggs)
	if err != nil || resEmpty.Aggregations["count"] != 0 || resEmpty.Aggregations["sum_points"] != 0 {
		t.Fatalf("unexpected empty aggregate result: %+v err=%v", resEmpty, err)
	}
	resGrouped, err := g.Aggregate(ctx, sec, nil, ListFilter{Kind: objects.KindBacklogItem, GroupBy: "status"}, aggs)
	if err != nil || resGrouped.Meta["group_count"] != 1 || resGrouped.Groups["active"].Aggregations["count"] != 3 {
		t.Fatalf("unexpected grouped aggregate result: %+v err=%v", resGrouped, err)
	}
}

func TestPlan370Group06_GraphBulkDeletePaths(t *testing.T) {
	conn := &group06QueryConn{}
	g := newGroup06GraphStorage(t, conn)
	sec := pkgctx.NewSystemSecurityContext()
	if _, err := g.BulkDelete(context.Background(), &pkgctx.SecurityContext{AccountID: "u1"}, []string{"SCH-1"}, false); err == nil {
		t.Fatal("expected CLI operation error")
	}
	cliCtx := WithTestHardDelete(context.Background())
	if res, err := g.BulkDelete(cliCtx, sec, nil, false); err != nil || res.TotalCount != 0 {
		t.Fatalf("expected empty bulk delete ok, got %+v err=%v", res, err)
	}
	viewer := &pkgctx.SecurityContext{AccountID: "v1", Roles: []string{"viewer"}}
	resPerm, err := g.BulkDelete(cliCtx, viewer, []string{"SCH-1"}, false)
	if err != nil || resPerm.FailureCount != 1 {
		t.Fatalf("expected 1 permission failure for leaf, got %+v err=%v", resPerm, err)
	}
	conn.execFn = func(_ context.Context, q provider.Query) (*provider.QueryResult, error) {
		if strings.Contains(q.Query, "DETACH DELETE") {
			return nil, errors.New("connection refused")
		}
		return &provider.QueryResult{}, nil
	}
	if _, err := g.BulkDelete(cliCtx, sec, []string{"SCH-1"}, false); err == nil {
		t.Fatal("expected detach delete query error")
	}
}

func TestPlan370Group06_GraphBulkDeleteCascadeAndCancelled(t *testing.T) {
	conn := &group06QueryConn{mockGraphConnection: mockGraphConnection{nodes: map[string]provider.Node{
		"GOAL-BD-1": {ID: "GOAL-BD-1", Labels: []string{"Goal", "Entity"}, Properties: map[string]any{objects.FieldKeyKind: objects.KindGoal}},
	}}}
	g := newGroup06GraphStorage(t, conn)
	cliCtx := WithTestHardDelete(context.Background())
	sec := pkgctx.NewSystemSecurityContext()
	resCas, err := g.BulkDelete(cliCtx, sec, []string{"GOAL-BD-1", "GOAL-MISSING"}, true)
	if err != nil || resCas.SuccessCount != 1 || resCas.FailureCount != 1 {
		t.Fatalf("unexpected cascade result: %+v err=%v", resCas, err)
	}
	canceled, cancel := context.WithCancel(cliCtx)
	cancel()
	if err := g.bulkDetachDeleteByIDs(canceled, []string{"SCH-1"}, nil, &BulkResult{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected Canceled in bulkDetachDeleteByIDs, got %v", err)
	}
	if err := g.bulkDeleteNonLeafLegacy(canceled, sec, []string{"GOAL-1"}, map[string]int{"GOAL-1": 0}, &BulkResult{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected Canceled in bulkDeleteNonLeafLegacy, got %v", err)
	}
}

func TestPlan370Group06_GraphHelpersCypherAndNodes(t *testing.T) {
	g := newGroup06GraphStorage(t, &group06QueryConn{})
	ops := []FilterOperator{
		OpEqual, OpNotEqual, OpGreaterThan, OpGreaterThanOrEqual, OpLessThan, OpLessThanOrEqual,
		OpContains, OpStartsWith, OpEndsWith, OpIn, OpNotIn, OpHas, OpExists, OpHasAll, OpHasAny,
		OpIsNull, OpBefore, OpAfter, OpOn, OpOnOrBefore, OpOnOrAfter, OpBetween, OpWithin, OpRegex, FilterOperator("custom"),
	}
	for _, op := range ops {
		if c := g.buildCypherCondition("created_at", op, "p"); !strings.Contains(c, "toString(n.created_at)") {
			t.Fatalf("expected toString for _at op %s, got %q", op, c)
		}
	}
	if _, err := g.objectToNode(map[string]any{}); err == nil {
		t.Fatal("expected missing id error")
	}
	if _, err := g.objectToNode(map[string]any{objects.FieldKeyID: "G-1"}); err == nil {
		t.Fatal("expected missing kind error")
	}
	now := time.Now().UTC()
	node, err := g.objectToNode(map[string]any{objects.FieldKeyID: "G-1", objects.FieldKeyKind: objects.KindGoal, "t1": now, "t2": &now})
	if err != nil || node.ID != "G-1" {
		t.Fatalf("objectToNode failed: %v", err)
	}
	if g.nodeToObject(nil) != nil {
		t.Fatal("expected nil for nil node")
	}
	obj := g.nodeToObject(&provider.Node{
		ID:         "G-1",
		Labels:     []string{"Entity"},
		Properties: map[string]any{"t1": now, "t2": &now, "goal_refs": []any{"G-2", ""}},
	})
	if refs, ok := obj["goal_refs"].([]string); !ok || len(refs) != 1 || refs[0] != "G-2" {
		t.Fatalf("expected normalized goal_refs, got %T %v", obj["goal_refs"], obj["goal_refs"])
	}
	if NormalizeGraphListField(nil, "k") != nil || NormalizeGraphListField(map[string]any{"k": 123}, "k") != nil {
		t.Fatal("expected nil for nil/non-slice NormalizeGraphListField")
	}
}

func TestPlan370Group06_GraphHelpersMoveAndID(t *testing.T) {
	g := newGroup06GraphStorage(t, &group06QueryConn{})
	if _, _, err := readExistingKind(group06Reader{err: errors.New("boom")}, context.Background(), nil, "G-1"); err == nil {
		t.Fatal("expected read error")
	}
	if _, _, err := readExistingKind(group06Reader{obj: map[string]any{}}, context.Background(), nil, "G-1"); err == nil {
		t.Fatal("expected missing kind error")
	}
	if _, k, err := readExistingKind(group06Reader{obj: map[string]any{objects.FieldKeyKind: "goal"}}, context.Background(), nil, "G-1"); err != nil || k != "goal" {
		t.Fatalf("expected goal, got %q err=%v", k, err)
	}
	id, err := g.ensureObjectID(context.Background(), map[string]any{}, objects.KindGoal)
	if err != nil || !strings.HasPrefix(id, "GOAL-") {
		t.Fatalf("expected generated GOAL id, got %q err=%v", id, err)
	}
	if _, err := g.ensureObjectID(context.Background(), map[string]any{objects.FieldKeyID: "BAD"}, objects.KindGoal); err == nil {
		t.Fatal("expected invalid ID format error")
	}
	sec := pkgctx.NewSystemSecurityContext()
	cli := WithTestHardDelete(context.Background())
	if _, _, _, err := ValidateMovePreconditions(context.Background(), &pkgctx.SecurityContext{AccountID: "u"}, group06Reader{}, "G-1", "goal"); err == nil {
		t.Fatal("expected CLI error")
	}
	if _, _, _, err := ValidateMovePreconditions(cli, sec, group06Reader{err: errors.New("missing")}, "G-1", "goal"); err == nil {
		t.Fatal("expected read error")
	}
	if _, _, _, err := ValidateMovePreconditions(cli, sec, group06Reader{obj: map[string]any{}}, "G-1", "goal"); err == nil {
		t.Fatal("expected missing kind error")
	}
	if _, _, _, err := ValidateMovePreconditions(cli, sec, group06Reader{obj: map[string]any{objects.FieldKeyKind: "goal"}}, "G-1", ""); err == nil {
		t.Fatal("expected empty newKind error")
	}
	if _, _, _, err := ValidateMovePreconditions(cli, sec, group06Reader{obj: map[string]any{objects.FieldKeyKind: "goal"}}, "G-1", "goal"); err == nil {
		t.Fatal("expected same kind error")
	}
	if _, _, _, err := ValidateMovePreconditions(cli, sec, group06Reader{obj: map[string]any{objects.FieldKeyKind: "goal"}}, "G-1", "bogus_kind"); err == nil {
		t.Fatal("expected invalid newKind error")
	}
	if _, okKind, dir, err := ValidateMovePreconditions(cli, sec, group06Reader{obj: map[string]any{objects.FieldKeyKind: "goal"}}, "G-1", objects.KindBacklogItem); err != nil || okKind != "goal" || dir == "" {
		t.Fatalf("expected valid move preconditions, got %q %q err=%v", okKind, dir, err)
	}
}
