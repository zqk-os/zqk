package object

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type objectWave2StubStorage struct {
	storage.ObjectStorageProvider
	listFn    func(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *storage.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
	createFn  func(ctx context.Context, secCtx *storage.SecurityContext, obj map[string]any) error
	updateFn  func(ctx context.Context, secCtx *storage.SecurityContext, id string, updates map[string]any) error
	readFn    func(ctx context.Context, secCtx *storage.SecurityContext, id string) (map[string]any, error)
	countFn   func(ctx context.Context, secCtx *storage.SecurityContext, filter storage.ListFilter) (int, error)
	bulkGetFn func(ctx context.Context, secCtx *storage.SecurityContext, ids []string) (*storage.BulkResult, error)
}

func (s *objectWave2StubStorage) Create(ctx context.Context, secCtx *storage.SecurityContext, obj map[string]any) error {
	if s.createFn != nil {
		return s.createFn(ctx, secCtx, obj)
	}
	return nil
}

func (s *objectWave2StubStorage) BulkGet(ctx context.Context, secCtx *storage.SecurityContext, ids []string) (*storage.BulkResult, error) {
	if s.bulkGetFn != nil {
		return s.bulkGetFn(ctx, secCtx, ids)
	}
	return &storage.BulkResult{}, nil
}

func newWave2ProcessorWithStub(t *testing.T, stub *objectWave2StubStorage) (*cobra.Command, *bytes.Buffer, *cli.Processor) {
	t.Helper()
	root := t.TempDir()
	cmd, out := newWave2OutputCmd(t, "json")
	cmd.SetContext(cli.WithStorageProvider(cmd.Context(), stub))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("NewProcessor: %v", err)
	}
	return cmd, out, proc
}

func (s *objectWave2StubStorage) List(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *wave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, storageCtx, filter)
	}
	return &storage.QueryResult{}, nil
}

func (s *objectWave2StubStorage) Update(ctx context.Context, secCtx *storage.SecurityContext, id string, updates map[string]any) error {
	if s.updateFn != nil {
		return s.updateFn(ctx, secCtx, id, updates)
	}
	return nil
}

func (s *objectWave2StubStorage) Read(ctx context.Context, secCtx *storage.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return nil, storage.ErrObjectNotFound
}

func (s *objectWave2StubStorage) Count(ctx context.Context, secCtx *storage.SecurityContext, filter storage.ListFilter) (int, error) {
	if s.countFn != nil {
		return s.countFn(ctx, secCtx, filter)
	}
	return 0, nil
}

func newWave2OutputCmd(t *testing.T, format string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "test"}
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cmd.Flags().String("format", "", "")
	if format != "" {
		if err := cmd.Flags().Set("format", format); err != nil {
			t.Fatalf("set format flag %q: %v", format, err)
		}
	}
	cmd.Flags().String("columns", "", "")
	cmd.Flags().StringArray("fields", nil, "")
	cmd.Flags().Bool("federated", false, "")
	cmd.Flags().Bool("all-namespaces", false, "")
	cmd.Flags().String("namespace", "", "")
	return cmd, &out
}

func TestWave2ObjectNamespaceScope_BoundariesMetaAndFormat(t *testing.T) {
	if len(defaultLocalNamespaces()) == 0 || defaultNamespaceScopeLabel() == "" {
		t.Fatal("expected non-empty default local namespaces")
	}

	cmd, outBuf := newWave2OutputCmd(t, "table")
	if outBuf == nil {
		t.Fatal("expected non-nil output buffer")
	}
	// nil filters returns default scope
	sNil := applyNamespaceBoundaries(cmd, nil)
	if sNil.Mode != namespaceScopeModeDefault || !sNil.IsolationActive {
		t.Fatalf("unexpected nil-filter scope: %+v", sNil)
	}

	// default local filter injected
	fDefault := map[string]any{}
	sDef := applyNamespaceBoundaries(cmd, fDefault)
	if sDef.Mode != namespaceScopeModeDefault || fDefault[objects.FieldKeyNamespaceID] == nil {
		t.Fatalf("expected default namespace filter, scope=%+v filters=%v", sDef, fDefault)
	}

	// existing namespace filter preserved
	fExist := map[string]any{objects.FieldKeyNamespaceID: "custom:ns"}
	sExist := applyNamespaceBoundaries(cmd, fExist)
	if sExist.Mode != namespaceScopeModeFilter || sExist.NamespaceScope != "custom:ns" {
		t.Fatalf("unexpected existing-filter scope: %+v", sExist)
	}

	// explicit --namespace flag
	if err := cmd.Flags().Set("namespace", "explicit:ns"); err != nil {
		t.Fatalf("set namespace flag: %v", err)
	}
	fExp := map[string]any{}
	sExp := applyNamespaceBoundaries(cmd, fExp)
	if sExp.Mode != namespaceScopeModeExplicit || fExp[objects.FieldKeyNamespaceID] != "explicit:ns" {
		t.Fatalf("unexpected explicit scope: %+v", sExp)
	}

	// federated flag disables isolation
	if err := cmd.Flags().Set("federated", "true"); err != nil {
		t.Fatalf("set federated flag: %v", err)
	}
	sFed := applyNamespaceBoundaries(cmd, map[string]any{})
	if sFed.Mode != namespaceScopeModeFederated || sFed.IsolationActive {
		t.Fatalf("unexpected federated scope: %+v", sFed)
	}
	if !strings.Contains(formatNamespaceScopeTableLine(sFed), "federated") {
		t.Fatalf("unexpected federated line: %q", formatNamespaceScopeTableLine(sFed))
	}
}

func TestWave2ObjectNamespaceScope_MetaHiddenAndUnscopedQuery(t *testing.T) {
	sExp := NamespaceQueryScope{Mode: namespaceScopeModeExplicit, NamespaceScope: "explicit:ns", IsolationActive: true}
	sFed := NamespaceQueryScope{Mode: namespaceScopeModeFederated, IsolationActive: false}

	// meta round-trip, hidden clamping, footer, and prepareHiddenOutsideScopeQuery
	setHiddenOutsideScope(&sExp, 3, 5)
	if sExp.HiddenOutsideScope == nil || *sExp.HiddenOutsideScope != 0 || formatHiddenOutsideScopeFooter(sExp) != "" {
		t.Fatalf("expected clamped 0 hidden, got %+v", sExp)
	}
	setHiddenOutsideScope(&sExp, 8, 3)
	if *sExp.HiddenOutsideScope != 5 || !strings.Contains(formatNamespaceScopeTableLine(sExp), "hiding 5") {
		t.Fatalf("expected 5 hidden, got %+v", sExp)
	}
	if !strings.Contains(formatHiddenOutsideScopeFooter(sExp), "5 object(s) hidden") {
		t.Fatalf("unexpected footer: %q", formatHiddenOutsideScopeFooter(sExp))
	}
	meta := attachNamespaceScopeMeta(nil, sExp)
	meta["total_count"] = 3
	if scopedCountFromMeta(meta) != 3 || scopedCountFromMeta(nil) != 0 {
		t.Fatalf("unexpected scopedCountFromMeta")
	}
	parsed, ok := namespaceScopeFromMeta(meta)
	if !ok || parsed.Mode != namespaceScopeModeExplicit || parsed.HiddenOutsideScope == nil || *parsed.HiddenOutsideScope != 5 {
		t.Fatalf("round-trip scope mismatch: ok=%v parsed=%+v", ok, parsed)
	}
	if _, ok := namespaceScopeFromMeta(nil); ok {
		t.Fatal("expected false for nil meta")
	}
	if _, ok := prepareHiddenOutsideScopeQuery(nil, nil, nil); ok {
		t.Fatal("expected false for nil scope")
	}
	if _, ok := prepareHiddenOutsideScopeQuery(nil, nil, &sFed); ok || sFed.HiddenOutsideScope == nil {
		t.Fatal("expected false and zero hidden for inactive isolation")
	}
	if _, ok := prepareHiddenOutsideScopeQuery(nil, map[string]any{"a": 1}, &sExp); ok {
		t.Fatal("expected false for nil proc")
	}
	unscoped := cloneFiltersWithoutNamespace(map[string]any{objects.FieldKeyNamespaceID: "x", "k": "v"})
	if _, exists := unscoped[objects.FieldKeyNamespaceID]; exists || unscoped["k"] != "v" {
		t.Fatalf("unexpected unscoped filters: %v", unscoped)
	}
}

func TestWave2ObjectFieldsHelpers_AllTraitsAndOutputFormats(t *testing.T) {
	logger := logging.NewEventLogger(context.Background())
	kf := &objects.KindFields{
		Kind: "goal",
		CommonFields: []objects.FieldInfo{
			{Name: "id", Type: "string", Required: true, Description: `Quoted \"id\" field`},
		},
		SpecializedFields: []objects.FieldInfo{
			{Name: "vision", Type: "string", Traits: []string{"filterable"}, EnumValues: []string{"a", "b"}, Description: `Desc \"val\"`},
		},
		AllFields: []objects.FieldInfo{
			{Name: "id", Type: "string", Required: true, Description: `Quoted \"id\" field`},
			{Name: "vision", Type: "string", Traits: []string{"filterable"}, EnumValues: []string{"a", "b"}, Description: `Desc \"val\"`},
		},
	}

	if got, err := getFieldsByTrait("goal", logger, kf, "custom", func(string) ([]string, error) {
		return []string{"id", "missing"}, nil
	}); err != nil || len(got) != 1 || got[0].Name != "id" {
		t.Fatalf("getFieldsByTrait success: got=%+v err=%v", got, err)
	}
	if _, err := getFieldsByTrait("goal", logger, kf, "custom", func(string) ([]string, error) {
		return nil, errors.New("trait boom")
	}); err == nil {
		t.Fatal("expected error from getFieldsByTrait")
	}

	// getFieldsToShow branches
	if specOnly, err := getFieldsToShow(FieldsFlags{SpecializedOnly: true}, "goal", logger, kf); err != nil || len(specOnly) != 1 {
		t.Fatalf("SpecializedOnly: got=%+v err=%v", specOnly, err)
	}
	if allNil, err := getFieldsToShow(FieldsFlags{}, "goal", logger, kf); err != nil || allNil != nil {
		t.Fatalf("default getFieldsToShow: got=%+v err=%v", allNil, err)
	}
	if _, err := getFieldsToShow(FieldsFlags{Filterable: true}, objects.KindGoal, logger, kf); err != nil {
		t.Fatalf("Filterable failed: %v", err)
	}
	if _, err := getFieldsToShow(FieldsFlags{Sortable: true}, objects.KindGoal, logger, kf); err != nil {
		t.Fatalf("Sortable failed: %v", err)
	}
	if _, err := getFieldsToShow(FieldsFlags{Groupable: true}, objects.KindGoal, logger, kf); err != nil {
		t.Fatalf("Groupable failed: %v", err)
	}

	// Output formats for grouped KindFields and filtered FieldInfo lists
	for _, fmtName := range []string{objectFormatJSON, objectFormatYAML, "table"} {
		cmdAll, bufAll := newWave2OutputCmd(t, fmtName)
		if err := outputFieldsByFormat(cmdAll, fmtName, kf, nil); err != nil {
			t.Fatalf("outputFieldsByFormat(all, %s): %v", fmtName, err)
		}
		if bufAll.Len() == 0 {
			t.Fatalf("expected non-empty output for all/%s", fmtName)
		}

		cmdFilt, bufFilt := newWave2OutputCmd(t, fmtName)
		if err := outputFieldsByFormat(cmdFilt, fmtName, nil, kf.AllFields); err != nil {
			t.Fatalf("outputFieldsByFormat(filtered, %s): %v", fmtName, err)
		}
		if bufFilt.Len() == 0 {
			t.Fatalf("expected non-empty output for filtered/%s", fmtName)
		}
	}
	if got := unescapeFieldDescription(`hello \\"world\\"`); got != `hello "world"` {
		t.Fatalf("unescapeFieldDescription = %q", got)
	}
}

func TestWave2ObjectLifecycleUpdater_CompleteAndActivationBranches(t *testing.T) {
	ctx := context.Background()

	// Empty and uncached root paths
	if _, _, _, ok := resolveCachedPriorityPlanStorage(""); ok {
		t.Fatal("expected false for empty projectRoot")
	}
	RunPriorityPlanCompleteUpdater(ctx, "")
	RunPriorityPlanActivationUpdater(ctx, "", "PLAN-1", "active")

	if v, ok := toInt(7); !ok || v != 7 {
		t.Fatalf("toInt(int) = %d, %v", v, ok)
	}
	if v, ok := toInt(float64(9)); !ok || v != 9 {
		t.Fatalf("toInt(float64) = %d, %v", v, ok)
	}
	if _, ok := toInt("nope"); ok {
		t.Fatal("expected toInt(string) false")
	}

	// Complete updater: list error, empty plans (emit), multi-plan sorting & promote, update error
	root := t.TempDir()
	var updatedIDs []string
	var listObjs []map[string]any
	var listErr, updateErr error
	stub := &objectWave2StubStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *storage.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			if listErr != nil {
				return nil, listErr
			}
			return &storage.QueryResult{Objects: listObjs}, nil
		},
		updateFn: func(_ context.Context, _ *storage.SecurityContext, id string, _ map[string]any) error {
			updatedIDs = append(updatedIDs, id)
			return updateErr
		},
	}
	cli.RegisterStorageForProjectRoot(root, stub)
	t.Cleanup(func() { cli.UnregisterStorageForProjectRoot(root) })

	listErr = errors.New("list fail")
	RunPriorityPlanCompleteUpdater(ctx, root)
	RunPriorityPlanActivationUpdater(ctx, root, "PLAN-1", "active")

	listErr = nil
	listObjs = nil
	RunPriorityPlanCompleteUpdater(ctx, root)

	// Sort by active_order asc, nil last, then plan_date desc
	listObjs = []map[string]any{
		{objects.FieldKeyID: "PLAN-NIL-OLD", objects.FieldKeyPlanDate: "2025-01-01"},
		{objects.FieldKeyID: "PLAN-2", objects.FieldKeyActiveOrder: 2, objects.FieldKeyPlanDate: "2025-02-01"},
		{objects.FieldKeyID: "PLAN-1", objects.FieldKeyActiveOrder: 1, objects.FieldKeyPlanDate: "2025-01-15"},
	}
	RunPriorityPlanCompleteUpdater(ctx, root)
	if len(updatedIDs) != 1 || updatedIDs[0] != "PLAN-1" {
		t.Fatalf("expected PLAN-1 promoted, got %v", updatedIDs)
	}

	// Activation updater: active (max+1) and in_progress (clear + renumber skipping self)
	updatedIDs = nil
	RunPriorityPlanActivationUpdater(ctx, root, "PLAN-NEW", "active")
	if len(updatedIDs) != 1 || updatedIDs[0] != "PLAN-NEW" {
		t.Fatalf("expected PLAN-NEW updated, got %v", updatedIDs)
	}
	updatedIDs = nil
	updateErr = errors.New("update err")
	RunPriorityPlanActivationUpdater(ctx, root, "PLAN-1", "in_progress")
	if len(updatedIDs) < 2 {
		t.Fatalf("expected clear + renumber updates, got %v", updatedIDs)
	}
}

func TestWave2ObjectListHelpers_EpicSortAndStatusFilters(t *testing.T) {
	// parseStatusFilterValues & applyStatusFilterFlag (0, 1, multi)
	cmd := &cobra.Command{Use: "list"}
	cmd.Flags().StringArray(bldr_cli_cmd_v1.FlagObjectListStatus, nil, "")
	cmd.Flags().Bool(bldr_cli_cmd_v1.FlagObjectListSortDesc, false, "")
	cmd.Flags().Bool(listFlagSortAsc, true, "")
	cmd.Flags().String(bldr_cli_cmd_v1.FlagObjectListEpic, "", "")

	filters := map[string]any{}
	if err := applyStatusFilterFlag(cmd, filters); err != nil || len(filters) != 0 {
		t.Fatalf("empty status filter: filters=%v err=%v", filters, err)
	}
	if err := cmd.Flags().Set(bldr_cli_cmd_v1.FlagObjectListStatus, "active"); err != nil {
		t.Fatalf("set status: %v", err)
	}
	if err := applyStatusFilterFlag(cmd, filters); err != nil || filters[objects.FieldKeyStatus] != "active" {
		t.Fatalf("single status filter: filters=%v err=%v", filters, err)
	}
	if err := cmd.Flags().Set(bldr_cli_cmd_v1.FlagObjectListStatus, "planned,in_progress"); err != nil {
		t.Fatalf("set multi status: %v", err)
	}
	if err := applyStatusFilterFlag(cmd, filters); err != nil {
		t.Fatalf("multi status filter failed: %v", err)
	}

	// applySortDescFlag: false, true, and conflict with explicit --sort-asc=true
	lf := &ListFlags{SortAsc: true}
	if err := applySortDescFlag(cmd, lf); err != nil || !lf.SortAsc {
		t.Fatalf("sort-desc=false: lf=%+v err=%v", lf, err)
	}
	if err := cmd.Flags().Set(bldr_cli_cmd_v1.FlagObjectListSortDesc, "true"); err != nil {
		t.Fatalf("set sort-desc: %v", err)
	}
	if err := applySortDescFlag(cmd, lf); err != nil || lf.SortAsc {
		t.Fatalf("sort-desc=true: lf=%+v err=%v", lf, err)
	}
	lf.SortAsc = true
	if err := cmd.Flags().Set(listFlagSortAsc, "true"); err != nil {
		t.Fatalf("set sort-asc: %v", err)
	}
	if err := applySortDescFlag(cmd, lf); err == nil {
		t.Fatal("expected conflicting sort flags error")
	}

	// Epic plan ref filter encoding, extraction, and remapping for priority_plan
	if err := cmd.Flags().Set(bldr_cli_cmd_v1.FlagObjectListEpic, "EPC-1"); err != nil {
		t.Fatalf("set epic: %v", err)
	}
	for _, refs := range [][]string{{}, {"P-1"}, {"P-1", "P-2"}} {
		ef := map[string]any{}
		applyEpicPlanRefFilter(ef, refs)
		remapEpicFilterForKind(cmd, objects.KindPriorityPlan, ef)
		if _, hasID := ef[objects.FieldKeyID]; !hasID {
			t.Fatalf("expected remapped id filter for refs=%v, got %v", refs, ef)
		}
	}
	if _, ok := extractEpicPlanRefsFromFilters(map[string]any{
		"$or": []any{map[string]any{objects.FieldKeyPriorityPlanRef: "P-9"}, "skip"},
	}); !ok {
		t.Fatal("expected $or []any extraction to succeed")
	}
	if len(stringSliceFromAny([]any{"a", 123, "b"})) != 2 || stringSliceFromAny(42) != nil {
		t.Fatal("unexpected stringSliceFromAny result")
	}

	// listTableFieldOrder, calculateEffectiveLimitFromContext, buildListFilter
	if order := listTableFieldOrder(&ListFlags{Fields: []string{"id", "title"}, SortBy: "status", GroupBy: "kind"}); len(order) < 2 {
		t.Fatalf("unexpected field order: %v", order)
	}
	sc := pkgctx.GetStorageContext()
	if calculateEffectiveLimitFromContext(0, sc) != 0 || calculateEffectiveLimitFromContext(5, sc) != 5 {
		t.Fatal("unexpected calculateEffectiveLimitFromContext")
	}
	bf := buildListFilter(objects.KindGoal, &ListFlags{Filters: map[string]any{}, Limit: 0}, sc)
	if bf.Kind != objects.KindGoal || bf.Limit != 0 {
		t.Fatalf("unexpected buildListFilter: %+v", bf)
	}
}

func TestWave2ObjectListOutput_TablesStructuredAndColumns(t *testing.T) {
	// parseColumnsFromFlag, formatColumnHeader, idColumnWidthExplicit, widenImplicitIDColumn
	fields, widths, headers := parseColumnsFromFlag(" id:12 , badpair , badw:0 , title:30 , ")
	if len(fields) != 2 || widths[0] != 12 || headers[1] != "Title" || formatColumnHeader("") != "" {
		t.Fatalf("parseColumnsFromFlag: f=%v w=%v h=%v", fields, widths, headers)
	}

	cmd, out := newWave2OutputCmd(t, "table")
	longID := strings.Repeat("A", 300)
	widened := widenImplicitIDColumn([]string{"id", "title"}, []int{10, 20}, []map[string]any{{objects.FieldKeyID: longID}}, cmd, nil)
	if widened[0] != implicitIDColumnCap {
		t.Fatalf("expected capped width %d, got %d", implicitIDColumnCap, widened[0])
	}
	if err := cmd.Flags().Set("fields", "id:18,title:40"); err != nil {
		t.Fatalf("set fields: %v", err)
	}
	if !idColumnWidthExplicit(cmd, nil) {
		t.Fatal("expected idColumnWidthExplicit true for --fields id:18")
	}
	pf, pw, ph := projectionTableColumns(cmd, nil, []string{"id", "title", "status", "custom_col"})
	if len(pf) != 4 || pw[0] != 18 || pw[1] != 40 || len(ph) != 4 {
		t.Fatalf("projectionTableColumns: f=%v w=%v", pf, pw)
	}

	// Grouped and ungrouped table + structured JSON/YAML output
	hidden := 2
	meta := attachNamespaceScopeMeta(map[string]any{"total_count": 2, "total_groups": 2}, NamespaceQueryScope{
		Mode: namespaceScopeModeDefault, NamespaceScope: "zqk:kernel", IsolationActive: true, HiddenOutsideScope: &hidden,
	})
	ungrouped := &storage.QueryResult{
		Objects: []map[string]any{{objects.FieldKeyID: "G-1", objects.FieldKeyTitle: "One", objects.FieldKeyStatus: "active"}},
		Meta:    meta,
	}
	if err := outputListTable(cmd, ungrouped, objects.KindGoal, "", nil); err != nil || out.Len() == 0 {
		t.Fatalf("outputListTable(ungrouped): err=%v len=%d", err, out.Len())
	}

	grouped := &storage.QueryResult{
		Groups: map[string][]map[string]any{
			"beta":  {{objects.FieldKeyID: "G-2", objects.FieldKeyTitle: "Two", objects.FieldKeyStatus: "active"}},
			"alpha": {{objects.FieldKeyID: "G-1", objects.FieldKeyTitle: "One", objects.FieldKeyStatus: "active"}},
		},
		Meta: meta,
	}
	if err := outputListTable(cmd, grouped, objects.KindGoal, "status", nil); err != nil {
		t.Fatalf("outputListTable(grouped): %v", err)
	}
	if err := outputListTableGroupedByKind(cmd, grouped, nil); err != nil {
		t.Fatalf("outputListTableGroupedByKind: %v", err)
	}
	if err := outputListTableGroupedByKind(cmd, &storage.QueryResult{Meta: meta}, nil); err != nil {
		t.Fatalf("outputListTableGroupedByKind(empty): %v", err)
	}

	jsonCmd, jsonOut := newWave2OutputCmd(t, "json")
	if err := outputListStructured(jsonCmd, grouped); err != nil || !strings.Contains(jsonOut.String(), `"total_groups"`) {
		t.Fatalf("outputListStructured(grouped): err=%v out=%s", err, jsonOut.String())
	}
}

func TestWave2ObjectDemoteDryRun_FormatAndWriteReports(t *testing.T) {
	report := DemoteDryRunReport{
		DryRun:                  true,
		TargetStatus:            "planned",
		TotalObjects:            3,
		ReadyCount:              1,
		AlreadyAtTargetCount:    1,
		BlockedCount:            1,
		TotalAffectedDependents: 2,
		Steps: []DemoteDryRunStep{
			{Order: 1, ID: "G-1", Kind: "goal", CurrentStatus: "active", NextStatus: "planned", PlannedHops: []string{"planned"}, Action: demoteDryRunActionDemote, DependentsCount: 2},
			{Order: 2, ID: "G-2", Kind: "goal", CurrentStatus: "planned", NextStatus: "planned", Action: demoteDryRunActionAlreadyAtTarget},
			{Order: 3, ID: "G-3", Kind: "goal", CurrentStatus: "archived", Action: demoteDryRunActionBlocked, Blockers: []string{"no transition"}},
		},
	}

	text := formatDemoteDryRunText(report)
	for _, want := range []string{"[READY]", "[NOOP]", "[BLOCKED]", "no transition", "Target status: planned"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in demote dry-run text:\n%s", want, text)
		}
	}

	for _, format := range []string{"json", "yaml", "table"} {
		cmd, out := newWave2OutputCmd(t, format)
		if err := writeDemoteDryRunReport(cmd, report); err != nil {
			t.Fatalf("writeDemoteDryRunReport(%s): %v", format, err)
		}
		if out.Len() == 0 {
			t.Fatalf("empty output for demote dry-run format %s", format)
		}
	}
}
