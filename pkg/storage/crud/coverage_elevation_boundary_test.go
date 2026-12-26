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
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestListFilter_FluentMethodsAndImmutability(t *testing.T) {
	base := ListFilter{
		Kind:    objects.KindBacklogItem,
		Filters: map[string]any{"existing": "keep"},
		Fields:  []string{objects.FieldKeyID},
	}

	if got := base.Build(); got.Kind != objects.KindBacklogItem {
		t.Fatalf("Build().Kind = %q, want %q", got.Kind, objects.KindBacklogItem)
	}
	if got := base.ToFilter(); got.Kind != objects.KindBacklogItem {
		t.Fatalf("ToFilter().Kind = %q, want %q", got.Kind, objects.KindBacklogItem)
	}

	f1 := base.IncludeFields(objects.FieldKeyTitle, objects.FieldKeyStatus).
		AndFilter("priority", 1).
		Status(objects.ObjectStatusActive).
		WithLimit(25).
		WithSort(objects.FieldKeyUpdatedAt, false)
	if len(f1.Fields) != 2 || f1.Limit != 25 || f1.SortBy != objects.FieldKeyUpdatedAt || f1.SortAsc {
		t.Fatalf("unexpected fluent ListFilter state: %+v", f1)
	}
	if _, mutated := base.Filters["priority"]; mutated {
		t.Fatal("WithFilter mutated base filter map")
	}
	if len(base.Fields) != 1 {
		t.Fatal("WithFields mutated base Fields slice")
	}

	f2 := base.StatusIn("active", "in_progress")
	inMap, ok := f2.Filters[objects.FieldKeyStatus].(map[string]any)
	if !ok {
		t.Fatalf("expected status $in map, got %T", f2.Filters[objects.FieldKeyStatus])
	}
	if vals, ok := inMap["$in"].([]any); !ok || len(vals) != 2 {
		t.Fatalf("unexpected $in values: %#v", inMap["$in"])
	}

	f3 := base.StatusNotIn("archived", "complete")
	ninMap := f3.Filters[objects.FieldKeyStatus].(map[string]any)
	if vals, ok := ninMap["$nin"].([]any); !ok || len(vals) != 2 {
		t.Fatalf("unexpected $nin values: %#v", ninMap["$nin"])
	}

	f4 := base.StatusNot("archived")
	neMap := f4.Filters[objects.FieldKeyStatus].(map[string]any)
	if neMap["$ne"] != "archived" {
		t.Fatalf("unexpected $ne map: %#v", neMap)
	}

	f5 := base.FilterOp("score", "$gt", 10).Id("BLI-1")
	opMap := f5.Filters["score"].(map[string]any)
	if opMap["$gt"] != 10 || f5.Filters[objects.FieldKeyID] != "BLI-1" {
		t.Fatalf("unexpected FilterOp/Id result: %+v", f5.Filters)
	}
}

func TestReferenceHelpers_BoundaryCoverage(t *testing.T) {
	cases := []struct {
		oldRef string
		oldID  string
		newID  string
		want   string
	}{
		{"zqk:workflow:backlog_item:BLI-1", "BLI-1", "BLI-2", "zqk:workflow:backlog_item:BLI-2"},
		{"zqk:backlog_item:BLI-1", "BLI-1", "BLI-2", "zqk:backlog_item::BLI-2"},
		{"backlog_item:BLI-1", "BLI-1", "BLI-2", "zqk:kernel:backlog_item:BLI-2"},
		{"BLI-1", "BLI-1", "BLI-2", "BLI-2"},
		{"custom:part1:part2", "part1:part2", "BLI-2", "custom:BLI-2"},
		{"unrelated:REQ-9", "BLI-1", "BLI-2", "unrelated:REQ-9"},
	}
	for _, tc := range cases {
		if got := BuildReferenceWithNewID(tc.oldRef, tc.oldID, tc.newID); got != tc.want {
			t.Errorf("BuildReferenceWithNewID(%q, %q, %q) = %q, want %q", tc.oldRef, tc.oldID, tc.newID, got, tc.want)
		}
	}

	if !ReferenceMatches("custom_kind:sub:OBJ-1", "sub:OBJ-1", "custom_kind") {
		t.Fatal("expected colon-split ReferenceMatches to match kind:id")
	}
	if ReferenceMatches("other_kind:sub:OBJ-1", "sub:OBJ-1", "custom_kind") {
		t.Fatal("expected mismatched kind not to match")
	}

	if got := BuildNewReference("zqk:goal:GOL-1", "GOL-2", "requirement"); got != "zqk:goal:requirement:GOL-2" {
		t.Fatalf("BuildNewReference 3-part = %q", got)
	}
	if got := BuildNewReference("zqk:work:goal:GOL-1", "GOL-2", "requirement"); got != "zqk:work:requirement:GOL-2" {
		t.Fatalf("BuildNewReference 4-part = %q", got)
	}
	if got := BuildNewReference("GOL-1", "GOL-2", "requirement"); got != "requirement:GOL-2" {
		t.Fatalf("BuildNewReference plain = %q", got)
	}
}

func TestAggregateAndListHelpers_BoundaryCoverage(t *testing.T) {
	ctx := context.Background()
	allowAll := func(*pkgctx.SecurityContext, string, string) error { return nil }

	// listFn error path
	_, err := AggregateObjects(ctx, nil, nil, ListFilter{Kind: "goal"}, []Aggregation{{Function: AggregationCount}},
		func(context.Context, *pkgctx.SecurityContext, *StorageContext, ListFilter) (*QueryResult, error) {
			return nil, errors.New("list boom")
		}, allowAll)
	if err == nil {
		t.Fatal("expected error when listFn fails")
	}

	// Pre-grouped result + default aliases + unknown aggregation + empty Max + toFloat64 reflection types.
	type customFloat float32
	type customInt int16
	type customUint uint16

	res, err := AggregateObjects(ctx, nil, nil, ListFilter{Kind: "goal", GroupBy: "status"}, []Aggregation{
		{Function: AggregationCount},
		{Function: AggregationSum, Field: "val"},
		{Function: AggregationMax, Field: "val"},
		{Function: AggregationFunction("unknown_fn"), Field: "val", Alias: "ignored"},
	}, func(context.Context, *pkgctx.SecurityContext, *StorageContext, ListFilter) (*QueryResult, error) {
		return &QueryResult{
			Groups: map[string][]map[string]any{
				"active": {
					{"val": customFloat(1.5)},
					{"val": customInt(2)},
					{"val": customUint(3)},
				},
				"empty": {},
			},
		}, nil
	}, allowAll)
	if err != nil {
		t.Fatalf("AggregateObjects pre-grouped: %v", err)
	}
	if res.Groups["active"].Aggregations["count"] != 3 {
		t.Fatalf("expected count=3, got %v", res.Groups["active"].Aggregations["count"])
	}
	if res.Groups["active"].Aggregations["sum_val"] != float64(6.5) {
		t.Fatalf("expected sum_val=6.5, got %v", res.Groups["active"].Aggregations["sum_val"])
	}
	if res.Groups["empty"].Aggregations["max_val"] != nil {
		t.Fatalf("expected nil max_val for empty group, got %v", res.Groups["empty"].Aggregations["max_val"])
	}

	// Create helper nil contexts
	if ctx1 := WithBulkCreateDeferFlush(nil); !DeferListingIndexFlushForBulkCreate(ctx1, objects.KindSchedulerJob) { //nolint:staticcheck // intentional nil context boundary test
		t.Fatal("expected WithBulkCreateDeferFlush(nil) to enable defer for scheduler_job")
	}
	if ctx2 := WithBulkCreateDeferFlushAll(nil); !DeferListingIndexFlushForBulkCreate(ctx2, objects.KindGoal) { //nolint:staticcheck // intentional nil context boundary test
		t.Fatal("expected WithBulkCreateDeferFlushAll(nil) to enable defer for all kinds")
	}

	// IdsFromListFilter & ParseCreatedAtOlderThan boundaries
	if ids := IdsFromListFilter(map[string]any{objects.FieldKeyID: 123}); ids != nil {
		t.Fatalf("expected nil for non-string/map id filter, got %v", ids)
	}
	if ids := IdsFromListFilter(map[string]any{objects.FieldKeyID: map[string]any{"$in": "not-a-slice"}}); ids != nil {
		t.Fatalf("expected nil for non-slice $in, got %v", ids)
	}
	if ids := IdsFromListFilter(map[string]any{objects.FieldKeyID: map[string]any{"$ne": "X"}}); ids != nil {
		t.Fatalf("expected nil for unsupported operator, got %v", ids)
	}
	if _, ok := ParseCreatedAtOlderThan(map[string]any{objects.FieldKeyCreatedAt: map[string]any{"$lt": "not-a-time"}}); ok {
		t.Fatal("expected false for invalid created_at $lt timestamp")
	}

	// Sorting equal values & nil values & GroupObjectsWithOptions ref resolution
	if compareOrderedValues("a", "a", true) {
		t.Fatal("expected equal values to return false")
	}
	parsed := []*objects.ParsedObject{{}, {}}
	SortParsedObjectsSlice(parsed, "missing_field", true)

	rawObjs := []map[string]any{
		{"id": "1"},
		{"id": "2", "score": 5},
		{"id": "3"},
	}
	SortObjects(rawObjs, "score", true)
	if rawObjs[0]["id"] != "2" {
		t.Fatalf("expected non-nil score object first, got %+v", rawObjs)
	}

	grouped := GroupObjectsWithOptions([]map[string]any{
		{"id": "BLI-1", objects.FieldKeyPriorityPlanRef: "PRI-1"},
		{"id": "BLI-2", objects.FieldKeyPriorityPlanRef: ""},
	}, objects.FieldKeyPriorityPlanRef, 0, true)
	if len(grouped) != 2 {
		t.Fatalf("expected 2 groups, got %+v", grouped)
	}
}

func TestSearchHelpers_BoundaryCoverage(t *testing.T) {
	ctx := context.Background()
	allowAll := func(*pkgctx.SecurityContext, string, string) error { return nil }
	denyAll := func(*pkgctx.SecurityContext, string, string) error { return errors.New("denied") }

	// SearchObjects context canceled & perm error & listFn error
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := SearchObjects(canceledCtx, nil, nil, SearchQuery{Query: "test", Kinds: []string{"goal"}}, nil, allowAll); err == nil {
		t.Fatal("expected canceled context error")
	}
	if _, err := SearchObjects(ctx, nil, nil, SearchQuery{Query: "test", Kinds: []string{"goal"}}, nil, denyAll); err == nil {
		t.Fatal("expected permission error")
	}
	if _, err := SearchObjects(ctx, nil, nil, SearchQuery{Query: "test", Kinds: []string{"goal"}},
		func(context.Context, *pkgctx.SecurityContext, *StorageContext, ListFilter) (*QueryResult, error) {
			return nil, errors.New("list error")
		}, allowAll); err == nil {
		t.Fatal("expected listFn error in SearchObjects")
	}

	// searchKind canceled context
	if _, err := searchKind(canceledCtx, nil, nil, "goal", SearchQuery{Query: "x"}, nil); err == nil {
		t.Fatal("expected canceled context error in searchKind")
	}

	// resolveSearchFields with kernel ref field, extractSearchFieldValue missing/scalar, HighlightMatch len > text
	obj := map[string]any{
		"id":                     "BLI-1",
		"count":                  42,
		objects.FieldKeyGoalRefs: []string{"GOL-99"},
	}
	fields := resolveSearchFields(obj, nil)
	if len(fields) == 0 {
		t.Fatal("expected resolved search fields including ref field")
	}
	if v, ok := extractSearchFieldValue(obj, objects.FieldKeyGoalRefs); !ok || !strings.Contains(v, "GOL-99") {
		t.Fatalf("unexpected ref field extraction: ok=%v val=%q", ok, v)
	}
	if _, ok := extractSearchFieldValue(obj, "does_not_exist"); ok {
		t.Fatal("expected false for missing field")
	}
	if v, ok := extractSearchFieldValue(obj, "count"); !ok || v != "42" {
		t.Fatalf("unexpected scalar extraction: ok=%v val=%q", ok, v)
	}
	if got := HighlightMatch("hi", "longer-term"); got != "hi" {
		t.Fatalf("expected HighlightMatch unchanged when term > text, got %q", got)
	}

	// SearchObjects with explicit field containing missing field + scalar
	sRes, err := SearchObjects(ctx, nil, nil, SearchQuery{
		Query:  "42",
		Kinds:  []string{"backlog_item"},
		Fields: []string{"missing", "count"},
	}, func(context.Context, *pkgctx.SecurityContext, *StorageContext, ListFilter) (*QueryResult, error) {
		return &QueryResult{Objects: []map[string]any{obj}}, nil
	}, allowAll)
	if err != nil || sRes.TotalCount != 1 {
		t.Fatalf("SearchObjects scalar field failed: res=%+v err=%v", sRes, err)
	}
}

func TestUpdateRenameAndNormalizeHelpers_BoundaryCoverage(t *testing.T) {

	// EffectiveUpdateFieldsForClassification boundaries
	if got := EffectiveUpdateFieldsForClassification(map[string]any{"a": 1}, nil, map[string]any{"a": 2}); len(got) != 0 {
		t.Fatalf("expected empty map when current is nil, got %+v", got)
	}
	eff := EffectiveUpdateFieldsForClassification(
		map[string]any{"title": "old", "drop_me": "bye", objects.FieldKeyUpdatedAt: "t1"},
		map[string]any{"title": "new"},
		map[string]any{"expected_updated_at": "t1", "title": "new", "drop_me": nil},
	)
	if _, hasExp := eff["expected_updated_at"]; hasExp {
		t.Fatal("expected_updated_at must be skipped")
	}
	if v, ok := eff["drop_me"]; !ok || v != nil {
		t.Fatalf("expected deleted field drop_me=nil, got %+v", eff)
	}
	if v, ok := eff[objects.FieldKeyUpdatedAt]; !ok || v != nil {
		t.Fatalf("expected deleted updated_at=nil, got %+v", eff)
	}

	// RewriteObjectIDForRawRename invalid YAML
	if _, err := RewriteObjectIDForRawRename([]byte(":\n\t[invalid"), "GOL-2"); err == nil {
		t.Fatal("expected YAML decode error from RewriteObjectIDForRawRename")
	}

	// NormalizeObjectValues numeric conversions + timestamp formatting
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	normTime := map[string]any{"id": "BLI-1", "title": now}
	NormalizeObjectValues(normTime, objects.KindBacklogItem)
	if _, ok := normTime["title"].(string); !ok {
		t.Fatalf("expected timestamp formatted to string, got %T", normTime["title"])
	}
	reg := objects.GetGlobalFieldRegistry()
	if loadErr := reg.LoadFields(); loadErr == nil {
		if kinds, kErr := reg.GetAllKinds(); kErr == nil {
			for _, k := range kinds {
				kf, kfErr := reg.GetFieldsForKind(k)
				if kfErr != nil {
					continue
				}
				var floatField string
				for i := range kf.AllFields {
					if kf.AllFields[i].Type == "number" || kf.AllFields[i].Type == "float" {
						floatField = kf.AllFields[i].Name
						break
					}
				}
				if floatField != "" {
					for _, numVal := range []any{int(5), int32(6), int64(7)} {
						m := map[string]any{"id": "OBJ-NUM-1", floatField: numVal}
						NormalizeObjectValues(m, k)
						if _, ok := m[floatField].(float64); !ok {
							t.Fatalf("expected float64 for %T on %s.%s, got %T", numVal, k, floatField, m[floatField])
						}
					}
					break
				}
			}
		}
	}
}

func TestReadFacadeAndCASOrphanRemoval_BoundaryCoverage(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()

	// nil IDValidator fails closed
	nilValFacade := &fakeReadFacade{projectRoot: tmpRoot}
	if _, err := ReadFileObject(nilValFacade, ctx, nil, "GOL-1"); err == nil {
		t.Fatal("expected error when IDValidator is nil")
	}

	// readCachedLivePath: stale index mismatch and non-NotExist read error (directory path)
	kindDir := filepath.Join(tmpRoot, paths.ProcessDir, "goals")
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll kindDir: %v", err)
	}
	casStore := NewContentAddressableStorage(kindDir, objects.KindGoal)
	staleHash := strings.Repeat("a", 64)
	freshHash := strings.Repeat("b", 64)
	if err := casStore.GetIndex().SetMapping("GOL-1", freshHash); err != nil {
		t.Fatalf("SetMapping: %v", err)
	}
	staleFile := filepath.Join(kindDir, staleHash+".yaml")
	if err := fileutil.WriteStandardFile(staleFile, []byte("id: GOL-1\nstatus: active\n")); err != nil {
		t.Fatalf("WriteStandardFile staleFile: %v", err)
	}
	staleFacade := &fakeReadFacade{
		projectRoot: tmpRoot,
		usesCAS:     true,
		cas:         casStore,
	}
	if obj, err := readCachedLivePath(staleFacade, ctx, nil, "GOL-1", objects.KindGoal, staleFile); err != nil || obj != nil {
		t.Fatalf("expected (nil, nil) fallback on stale CAS hash, got (%v, %v)", obj, err)
	}

	// Non-NotExist error when cached path is a directory
	dirLive := filepath.Join(tmpRoot, "not-a-file")
	if err := fileutil.MkdirAll(dirLive, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll dirLive: %v", err)
	}
	if _, err := readCachedLivePath(staleFacade, ctx, nil, "GOL-1", objects.KindGoal, dirLive); err == nil {
		t.Fatal("expected read error when cached live path is a directory")
	}

	// readContentAddressable invalid YAML from cas.Read
	badYAML := []byte(":\n\t[bad")
	badHash := CalculateSHA256Hash(badYAML)
	badFile := filepath.Join(kindDir, badHash+".yaml")
	if err := fileutil.WriteStandardFile(badFile, badYAML); err != nil {
		t.Fatalf("WriteStandardFile badFile: %v", err)
	}
	if err := casStore.GetIndex().SetMapping("GOL-BAD", badHash); err != nil {
		t.Fatalf("SetMapping GOL-BAD: %v", err)
	}
	if _, err := readContentAddressable(staleFacade, ctx, nil, "GOL-BAD", objects.KindGoal); err == nil {
		t.Fatal("expected unmarshal error from readContentAddressable")
	}

	// readContentAddressable fallback path read error (directory at objectFilePath)
	fallbackFacade := &fakeReadFacade{
		projectRoot:    tmpRoot,
		usesCAS:        true,
		cas:            casStore,
		objectFilePath: dirLive,
	}
	if _, err := readContentAddressable(fallbackFacade, ctx, nil, "GOL-MISSING", objects.KindGoal); err == nil {
		t.Fatal("expected read error when fallback objectFilePath is a directory")
	}

	// ApplyRuntimeDeltaOverlay nil overlay & MaterializeCasYAMLMapAfterLoad empty ID hint
	deltaFacade := &fakeReadFacade{projectRoot: tmpRoot, runtimeDelta: true, runtimeDeltaData: nil}
	baseMap := map[string]any{"title": "keep"}
	if got := ApplyRuntimeDeltaOverlay(deltaFacade, tmpRoot, objects.KindGoal, "GOL-1", baseMap); got["title"] != "keep" {
		t.Fatalf("unexpected ApplyRuntimeDeltaOverlay result: %+v", got)
	}
	mat := MaterializeCasYAMLMapAfterLoad(deltaFacade, tmpRoot, objects.KindGoal, "", map[string]any{"title": "x"})
	if mat[objects.FieldKeyKind] != objects.KindGoal {
		t.Fatalf("expected kind set on MaterializeCasYAMLMapAfterLoad, got %+v", mat)
	}

	// RemoveOrphanCASFilesForObjectIDs with bucket dir, non-hash file, and hash file missing id.
	bucketDir := filepath.Join(kindDir, "ab")
	if err := fileutil.MkdirAll(bucketDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll bucketDir: %v", err)
	}
	noIDHash := filepath.Join(bucketDir, strings.Repeat("c", 64)+".yaml")
	if err := fileutil.WriteStandardFile(noIDHash, []byte("status: active\n")); err != nil {
		t.Fatalf("WriteStandardFile noIDHash: %v", err)
	}
	targetHash := filepath.Join(bucketDir, strings.Repeat("d", 64)+".yaml")
	if err := fileutil.WriteStandardFile(targetHash, []byte("id: GOL-ORPHAN\nstatus: active\n")); err != nil {
		t.Fatalf("WriteStandardFile targetHash: %v", err)
	}
	RemoveOrphanCASFilesForObjectID("GOL-ORPHAN", kindDir)
	if _, err := fileutil.Stat(targetHash); !fileutil.IsNotExist(err) {
		t.Fatalf("expected targetHash to be removed, stat err=%v", err)
	}
	if _, err := fileutil.Stat(noIDHash); err != nil {
		t.Fatalf("expected noIDHash to remain, stat err=%v", err)
	}
}
