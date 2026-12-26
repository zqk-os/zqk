package internal

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/processing"
	"github.com/zqk-os/zqk/pkg/storage"
)

type elevatedStubStorage struct {
	storage.ObjectStorageProvider
	createErr     error
	updateErr     error
	deleteErr     error
	readErr       error
	readByID      map[string]map[string]any
	listErr       error
	listRes       *storage.QueryResult
	countVal      int
	countErr      error
	bulkCreateRes *storage.BulkResult
	bulkCreateErr error
	bulkUpdateRes *storage.BulkResult
	bulkUpdateErr error
	bulkGetRes    *storage.BulkResult
	bulkGetErr    error
	bulkDeleteRes *storage.BulkResult
	bulkDeleteErr error
}

func (s *elevatedStubStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return s.createErr
}

func (s *elevatedStubStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	if obj, ok := s.readByID[id]; ok {
		return obj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func (s *elevatedStubStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
	return s.updateErr
}

func (s *elevatedStubStorage) Delete(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ bool) error {
	return s.deleteErr
}

func (s *elevatedStubStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *queryCtxAlias, _ storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.listRes != nil {
		return &storage.QueryResult{
			Objects: append([]map[string]any(nil), s.listRes.Objects...),
			Meta:    map[string]any{"total_count": len(s.listRes.Objects)},
		}, nil
	}
	return &storage.QueryResult{Objects: []map[string]any{}, Meta: map[string]any{"total_count": 0}}, nil
}

func (s *elevatedStubStorage) Count(_ context.Context, _ *pkgctx.SecurityContext, _ storage.ListFilter) (int, error) {
	if s.countErr != nil {
		return 0, s.countErr
	}
	return s.countVal, nil
}

func (s *elevatedStubStorage) BulkCreate(_ context.Context, _ *pkgctx.SecurityContext, _ []map[string]any) (*storage.BulkResult, error) {
	if s.bulkCreateErr != nil {
		return nil, s.bulkCreateErr
	}
	if s.bulkCreateRes != nil {
		return s.bulkCreateRes, nil
	}
	return &storage.BulkResult{}, nil
}

func (s *elevatedStubStorage) BulkUpdate(_ context.Context, _ *pkgctx.SecurityContext, _ []storage.BulkUpdateItem) (*storage.BulkResult, error) {
	if s.bulkUpdateErr != nil {
		return nil, s.bulkUpdateErr
	}
	if s.bulkUpdateRes != nil {
		return s.bulkUpdateRes, nil
	}
	return &storage.BulkResult{}, nil
}

func (s *elevatedStubStorage) BulkGet(_ context.Context, _ *pkgctx.SecurityContext, _ []string) (*storage.BulkResult, error) {
	if s.bulkGetErr != nil {
		return nil, s.bulkGetErr
	}
	if s.bulkGetRes != nil {
		return s.bulkGetRes, nil
	}
	return &storage.BulkResult{}, nil
}

func (s *elevatedStubStorage) BulkDelete(_ context.Context, _ *pkgctx.SecurityContext, _ []string, _ bool) (*storage.BulkResult, error) {
	if s.bulkDeleteErr != nil {
		return nil, s.bulkDeleteErr
	}
	if s.bulkDeleteRes != nil {
		return s.bulkDeleteRes, nil
	}
	return &storage.BulkResult{}, nil
}

func isolatedBoundaryRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", "")
	t.Setenv("GRAPH_ENABLED", "")
	t.Setenv("ZQK_GRAPH_ENABLED", "")
	return root
}

func nilCtxCmd() *cobra.Command {
	cmd := &cobra.Command{}
	cli.SetContext(cmd, nil)
	return cmd
}

func TestCoverageElevation_BulkDryRunErrorsAndHelpers(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{
		readByID: map[string]map[string]any{
			"COMP-1": {
				objects.FieldKeyID:       "COMP-1",
				objects.FieldKeyKind:     "component",
				objects.FieldKeyTitle:    "Built-in Comp",
				objects.FieldKeyMetadata: map[string]any{"built_in": true},
			},
		},
		bulkCreateRes: &storage.BulkResult{SuccessCount: 1},
		bulkUpdateRes: &storage.BulkResult{SuccessCount: 1, Results: []map[string]any{{objects.FieldKeyID: "GOAL-1"}}},
		bulkGetErr:    errors.New("bulk get boom"),
		bulkDeleteRes: &storage.BulkResult{SuccessCount: 1, Results: []map[string]any{{objects.FieldKeyID: "GOAL-1"}}},
	}

	if err := runInternalBulkCreate(nilCtxCmd(), []string{"goal"}); err == nil {
		t.Fatal("expected error when bulk create has no CLI context")
	}
	if err := runInternalBulkUpdate(nilCtxCmd(), nil); err == nil {
		t.Fatal("expected error when bulk update has no CLI context")
	}
	if err := runInternalBulkGet(nilCtxCmd(), nil); err == nil {
		t.Fatal("expected error when bulk get has no CLI context")
	}
	if err := runInternalBulkDelete(nilCtxCmd(), nil); err == nil {
		t.Fatal("expected error when bulk delete has no CLI context")
	}

	bcCmd := NewInternalBulkCreateCmd()
	out := wireCommandWithStub(t, bcCmd, root, stub, cli.FormatJSON)
	if err := runInternalBulkCreate(bcCmd, []string{"goal"}); err == nil {
		t.Fatal("expected missing --file error on bulk create")
	}
	badYAML := filepath.Join(root, "bad.yaml")
	writeTestYAMLFile(t, badYAML, ":::\t[not-yaml")
	setFlagValue(t, bcCmd, "file", badYAML)
	if err := runInternalBulkCreate(bcCmd, []string{"goal"}); err == nil {
		t.Fatal("expected yaml parse error on bulk create")
	}
	okCreate := filepath.Join(root, "create.yaml")
	writeTestYAMLFile(t, okCreate, "- title: Bulk Goal\n")
	setFlagValue(t, bcCmd, "file", okCreate)
	setFlagValue(t, bcCmd, "dry-run", "true")
	if err := runInternalBulkCreate(bcCmd, []string{"goal"}); err != nil || !strings.Contains(out.String(), "Would create 1 internal objects") {
		t.Fatalf("bulk create dry-run failed: err=%v out=%q", err, out.String())
	}
	setFlagValue(t, bcCmd, "dry-run", "false")
	if err := runInternalBulkCreate(bcCmd, []string{"goal"}); err != nil {
		t.Fatalf("bulk create stub success failed: %v", err)
	}
}

func TestCoverageElevation_BulkUpdateGetDeleteAndIDInference(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{
		readByID: map[string]map[string]any{
			"COMP-1": {
				objects.FieldKeyID:       "COMP-1",
				objects.FieldKeyKind:     "component",
				objects.FieldKeyTitle:    "Built-in Comp",
				objects.FieldKeyMetadata: map[string]any{"built_in": true},
			},
		},
		bulkUpdateRes: &storage.BulkResult{SuccessCount: 1, Results: []map[string]any{{objects.FieldKeyID: "GOAL-1"}}},
		bulkGetErr:    errors.New("bulk get fail"),
		bulkDeleteRes: &storage.BulkResult{SuccessCount: 1, Results: []map[string]any{{objects.FieldKeyID: "GOAL-1"}}},
	}

	buCmd := NewInternalBulkUpdateCmd()
	out := wireCommandWithStub(t, buCmd, root, stub, cli.FormatJSON)
	updFile := filepath.Join(root, "upd.yaml")
	writeTestYAMLFile(t, updFile, "- id: GOAL-1\n  updates:\n    title: Updated\n")
	setFlagValue(t, buCmd, "file", updFile)
	setFlagValue(t, buCmd, "dry-run", "true")
	if err := runInternalBulkUpdate(buCmd, nil); err != nil || !strings.Contains(out.String(), "Would update 1 internal objects") {
		t.Fatalf("bulk update dry-run failed: err=%v out=%q", err, out.String())
	}
	setFlagValue(t, buCmd, "dry-run", "false")
	if err := runInternalBulkUpdate(buCmd, nil); err != nil {
		t.Fatalf("bulk update stub success failed: %v", err)
	}

	bgCmd := NewInternalBulkGetCmd()
	wireCommandWithStub(t, bgCmd, root, stub, cli.FormatJSON)
	if err := runInternalBulkGet(bgCmd, nil); err == nil {
		t.Fatal("expected bulk get error when no --ids/--file provided")
	}
	setFlagValue(t, bgCmd, "ids", "GOAL-1")
	if err := runInternalBulkGet(bgCmd, nil); err == nil {
		t.Fatal("expected bulk get storage error")
	}
	stub.bulkGetErr = nil
	stub.bulkGetRes = &storage.BulkResult{SuccessCount: 1}
	if err := runInternalBulkGet(bgCmd, nil); err != nil {
		t.Fatalf("bulk get stub success failed: %v", err)
	}

	bdCmd := NewInternalBulkDeleteCmd()
	bdOut := wireCommandWithStub(t, bdCmd, root, stub, cli.FormatJSON)
	setFlagValue(t, bdCmd, "ids", "COMP-1,MISSING-99")
	setFlagValue(t, bdCmd, "unlink-references", "true")
	setFlagValue(t, bdCmd, "dry-run", "true")
	if err := runInternalBulkDelete(bdCmd, nil); err != nil || !strings.Contains(bdOut.String(), "[BUILT-IN") || !strings.Contains(bdOut.String(), "(not found)") {
		t.Fatalf("bulk delete dry-run unlink failed: err=%v out=%q", err, bdOut.String())
	}
	setFlagValue(t, bdCmd, "unlink-references", "false")
	setFlagValue(t, bdCmd, "cascade", "true")
	if err := runInternalBulkDelete(bdCmd, nil); err != nil || !strings.Contains(bdOut.String(), "Cascade: true") {
		t.Fatalf("bulk delete dry-run cascade failed: err=%v out=%q", err, bdOut.String())
	}
	setFlagValue(t, bdCmd, "dry-run", "false")
	if err := runInternalBulkDelete(bdCmd, nil); err != nil {
		t.Fatalf("bulk delete stub success failed: %v", err)
	}

	if got := uniqueKindsFromObjectIDs([]string{"", "goal-1", "BLI-1", "unknownprefix"}); len(got) == 0 {
		t.Fatalf("expected inferred kinds, got %v", got)
	}
}

func TestCoverageElevation_CreateUpdateDeleteBoundaries(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{
		readByID: map[string]map[string]any{
			"GOAL-1": {
				objects.FieldKeyID:       "GOAL-1",
				objects.FieldKeyTitle:    "No Kind Builtin",
				objects.FieldKeyMetadata: map[string]any{"built_in": true},
			},
		},
	}

	// Create: dry-run, storage error, and file-based success.
	createCmd := NewInternalCreateCmd()
	wireCommandWithStub(t, createCmd, root, stub, cli.FormatJSON)
	if err := runInternalCreate(createCmd, []string{"totally_unknown_kind_xyz"}); err == nil {
		t.Fatal("expected invalid kind error on create")
	}
	createFile := filepath.Join(root, "create_goal.yaml")
	writeTestYAMLFile(t, createFile, "id: GOAL-99\ntitle: Sample Goal\n")
	setFlagValue(t, createCmd, "file", createFile)
	setFlagValue(t, createCmd, "dry-run", "true")
	if err := runInternalCreate(createCmd, []string{"goal"}); err != nil {
		t.Fatalf("create dry-run failed: %v", err)
	}
	setFlagValue(t, createCmd, "dry-run", "false")
	stub.createErr = errors.New("create boom")
	if err := runInternalCreate(createCmd, []string{"goal"}); err == nil {
		t.Fatal("expected create storage error")
	}
	stub.createErr = nil
	if err := runInternalCreate(createCmd, []string{"goal"}); err != nil {
		t.Fatalf("create stub success failed: %v", err)
	}

	// Update: missing context, dry-run, file/data/field paths, storage error, and success.
	if err := runInternalUpdate(nilCtxCmd(), []string{"GOAL-1"}); err == nil {
		t.Fatal("expected error when update has no CLI context")
	}
	updCmd := NewInternalUpdateCmd()
	wireCommandWithStub(t, updCmd, root, stub, cli.FormatJSON)
	setFlagValue(t, updCmd, "data", "title: Inline Update\n")
	setFlagValue(t, updCmd, "dry-run", "true")
	if err := runInternalUpdate(updCmd, []string{"GOAL-1"}); err != nil {
		t.Fatalf("update dry-run failed: %v", err)
	}
	setFlagValue(t, updCmd, "dry-run", "false")
	stub.updateErr = errors.New("update boom")
	if err := runInternalUpdate(updCmd, []string{"GOAL-1"}); err == nil {
		t.Fatal("expected update storage error")
	}
	stub.updateErr = nil
	if err := runInternalUpdate(updCmd, []string{"GOAL-1"}); err != nil {
		t.Fatalf("update stub success failed: %v", err)
	}

	// Delete: dry-run, built-in warning write error, and success with missing kind fallback.
	if err := runInternalDelete(nilCtxCmd(), []string{"GOAL-1"}); err == nil {
		t.Fatal("expected error when delete has no CLI context")
	}
	delCmd := NewInternalDeleteCmd()
	wireCommandWithStub(t, delCmd, root, stub, cli.FormatJSON)
	setFlagValue(t, delCmd, "cascade", "true")
	setFlagValue(t, delCmd, "dry-run", "true")
	if err := runInternalDelete(delCmd, []string{"GOAL-1"}); err != nil {
		t.Fatalf("delete dry-run failed: %v", err)
	}
	setFlagValue(t, delCmd, "dry-run", "false")
	if err := runInternalDelete(delCmd, []string{"GOAL-1"}); err != nil {
		t.Fatalf("delete stub success failed: %v", err)
	}

	failDelCmd := NewInternalDeleteCmd()
	failCtx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), failingWriter{})
	failDelCmd.SetContext(cli.WithStorageProvider(failCtx, stub))
	cli.SetContext(failDelCmd, cli.ContextForProjectRoot(root))
	setFlagValue(t, failDelCmd, "cascade", "true")
	if err := runInternalDelete(failDelCmd, []string{"GOAL-1"}); err == nil {
		t.Fatal("expected built-in warning write error on delete")
	}
}

func TestCoverageElevation_CountParallelWorkersAndHelpers(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{
		countVal: 3,
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyMetadata: map[string]any{"built_in": true}},
				{objects.FieldKeyID: "G-2", objects.FieldKeyKind: "goal"},
			},
			Meta: map[string]any{"total_count": 2},
		},
	}
	cmd, proc := newProcessorForStub(t, root, stub, cli.FormatJSON)
	secCtx := proc.SecurityContext()
	stCtx := proc.StorageContext()

	// CountAllKindsParallel success and error paths.
	counts, err := CountAllKindsParallel(proc, stub, secCtx, stCtx, []string{"goal", "requirement"}, &CountFlags{AllObjects: true})
	if err != nil || counts["goal"] != 3 || counts["requirement"] != 3 {
		t.Fatalf("CountAllKindsParallel success failed: counts=%v err=%v", counts, err)
	}
	errStub := &elevatedStubStorage{countErr: errors.New("count fail")}
	if _, err := CountAllKindsParallel(proc, errStub, secCtx, stCtx, []string{"goal"}, &CountFlags{AllObjects: true}); err == nil {
		t.Fatal("expected CountAllKindsParallel error")
	}

	// shouldUseListForCount, buildCountFilter, filterObjectsByVisibility, getCountFromResult.
	if shouldUseListForCount(&CountFlags{BuiltInOnly: true}) {
		t.Fatal("BuiltInOnly without filters should not use list")
	}
	if !shouldUseListForCount(&CountFlags{InternalOnly: true, Filters: map[string]any{"status": "active"}}) {
		t.Fatal("InternalOnly with filters should use list")
	}
	if shouldUseListForCount(&CountFlags{AllObjects: true}) {
		t.Fatal("AllObjects without filters should not use list")
	}
	if !shouldUseListForCount(&CountFlags{}) {
		t.Fatal("default count flags should use list")
	}
	bf := buildCountFilter("goal", &CountFlags{BuiltInOnly: true, InternalOnly: true, Filters: map[string]any{"status": "active"}})
	if bf.Filters["built_in"] != true || bf.Filters[objects.FieldKeyVisibility] != internalSourceInternal {
		t.Fatalf("unexpected buildCountFilter result: %+v", bf.Filters)
	}
	if got := filterObjectsByVisibility(stub.listRes.Objects, &CountFlags{AllObjects: true}); len(got) != 2 {
		t.Fatalf("AllObjects filter expected 2, got %d", len(got))
	}
	if got := filterObjectsByVisibility(stub.listRes.Objects, &CountFlags{}); len(got) != 1 {
		t.Fatalf("default visibility filter expected 1, got %d", len(got))
	}
	if got := getCountFromResult(&storage.QueryResult{Objects: stub.listRes.Objects, Meta: map[string]any{"total_count": 7}}); got != 7 {
		t.Fatalf("expected meta total_count=7, got %d", got)
	}

	// countMultipleKinds + collectKindCounts warning/skip/zero-filtering + countSingleKind list & count paths.
	if err := countMultipleKinds(cmd, proc, errStub, secCtx, stCtx, []string{"goal", "requirement"}, &CountFlags{AllObjects: true}); err != nil {
		t.Fatalf("countMultipleKinds with warnOnError should degrade gracefully: %v", err)
	}
	if err := countSingleKind(cmd, proc, stub, secCtx, stCtx, "goal", &CountFlags{Filters: map[string]any{"status": "active"}}); err != nil {
		t.Fatalf("countSingleKind list path failed: %v", err)
	}
	if err := countSingleKind(cmd, proc, stub, secCtx, stCtx, "goal", &CountFlags{GroupBy: "status"}); err != nil {
		t.Fatalf("countSingleKind grouped path failed: %v", err)
	}
	if err := countAllKinds(cmd, proc, errStub, secCtx, stCtx, &CountFlags{AllObjects: false, Filters: map[string]any{"status": "open"}}); err != nil {
		t.Fatalf("countAllKinds with skipped errors failed: %v", err)
	}
	if got := internalCountScopeNote(true); got != "" {
		t.Fatalf("expected empty scope note for allObjects, got %q", got)
	}
}

func TestCoverageElevation_CountCommandPreRunAndErrors(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	if err := runInternalCount(nilCtxCmd(), nil); err == nil {
		t.Fatal("expected error when count has no CLI context")
	}

	cntCmd := NewInternalCountCmd()
	wireCommandWithStub(t, cntCmd, root, &elevatedStubStorage{}, cli.FormatJSON)
	ensureCmdAnnotations(cntCmd)
	cntCmd.Annotations[AnnotationKindsJSON] = `["goal"]`
	kinds, err := resolveValidatedKindsForCount(cntCmd, root, []string{"goal"})
	if err != nil || len(kinds) != 1 || kinds[0] != "goal" {
		t.Fatalf("resolveValidatedKindsForCount pre-run annotation failed: %v %v", kinds, err)
	}

	badFilterCmd := NewInternalCountCmd()
	wireCommandWithStub(t, badFilterCmd, root, &elevatedStubStorage{}, cli.FormatJSON)
	setFlagValue(t, badFilterCmd, "filter", "bad_no_equals")
	if err := runInternalCount(badFilterCmd, nil); err == nil {
		t.Fatal("expected malformed filter error on runInternalCount")
	}

	// Pre-canceled worker context returns context.Canceled cleanly.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, proc := newProcessorForStub(t, root, &elevatedStubStorage{}, cli.FormatJSON)
	workCh := make(chan string, 1)
	workCh <- "goal"
	close(workCh)
	resCh := make(chan countKindResult, 1)
	if err := runCountWorker(canceledCtx, countWorkerConfig{proc: proc, storageProvider: &elevatedStubStorage{}, flags: &CountFlags{}}, workCh, resCh); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from runCountWorker, got %v", err)
	}

	// collectKindCounts zero-count pruning vs retention.
	cCh := make(chan countKindResult, 3)
	cCh <- countKindResult{kind: "goal", count: 0}
	cCh <- countKindResult{kind: "req", count: 2}
	cCh <- countKindResult{kind: "err_kind", err: errors.New("boom")}
	close(cCh)
	pruned := collectKindCounts(proc, cCh, false, false)
	if _, hasZero := pruned["goal"]; hasZero || pruned["req"] != 2 {
		t.Fatalf("expected zero-count pruned and error skipped, got %v", pruned)
	}
}

func TestCoverageElevation_SchedulerGuardPreRunAndKindFields(t *testing.T) {
	// Save and restore scheduler guard seams.
	origChecker := schedulerRunningChecker
	origEval := evaluateSchedulerGuard
	t.Cleanup(func() {
		schedulerRunningChecker = origChecker
		evaluateSchedulerGuard = origEval
	})

	if err := runInternalSchedulerGuard(nil, nil); err != nil {
		t.Fatalf("nil cmd guard must return nil, got %v", err)
	}
	if err := runInternalSchedulerGuard(&cobra.Command{Use: "internal"}, nil); err != nil {
		t.Fatalf("root internal cmd guard must return nil, got %v", err)
	}
	if err := runInternalSchedulerGuard(&cobra.Command{Use: "get"}, nil); err != nil {
		t.Fatalf("get cmd guard must return nil, got %v", err)
	}

	schedulerRunningChecker = func(string) bool { return false }
	evaluateSchedulerGuard = func(schedulerCommandRequirement, bool, bool) (bool, bool) { return true, false }
	listCmd := NewInternalListCmd()
	if err := runInternalSchedulerGuard(listCmd, nil); err == nil {
		t.Fatal("expected block error from runInternalSchedulerGuard")
	}
	evaluateSchedulerGuard = func(schedulerCommandRequirement, bool, bool) (bool, bool) { return false, true }
	if err := runInternalSchedulerGuard(listCmd, nil); err != nil {
		t.Fatalf("expected warn-only guard to return nil, got %v", err)
	}

	// internalListOptionalHook and RegisterDynamicInternalKindCommands idempotency.
	if k, skip := internalListOptionalHook("lifecycle"); !skip || k != internalKindLifecycle {
		t.Fatalf("unexpected lifecycle hook: %q %v", k, skip)
	}
	if _, skip := internalListOptionalHook("goal"); skip {
		t.Fatal("goal must not skip resolve")
	}
	internalRoot := NewInternalCmd()
	RegisterDynamicInternalKindCommands(internalRoot)

	// Kind fields command boundaries: orphan, empty kind, formats, and filters.
	orphanFields := newInternalKindFieldsCmd()
	if err := runInternalKindFields(orphanFields, nil); err == nil {
		t.Fatal("expected error for orphan fields command")
	}
	emptyParent := newInternalKindCmdWithUse("<kind>", cobra.ExactArgs(1), true, "")
	if err := emptyParent.PersistentPreRunE(emptyParent, []string{"object_spec"}); err != nil {
		t.Fatalf("kind PersistentPreRunE failed: %v", err)
	}
	emptyParent.SetOut(&bytes.Buffer{})
	if err := emptyParent.RunE(emptyParent, nil); err != nil {
		t.Fatalf("kind RunE help failed: %v", err)
	}

	h := newCycle243Harness(t)
	for _, tc := range []struct {
		format string
		flag   string
	}{
		{string(cli.FormatTable), ""},
		{string(cli.FormatJSON), ""},
		{string(cli.FormatYAML), ""},
		{string(cli.FormatTable), "filterable"},
		{string(cli.FormatJSON), "sortable"},
		{string(cli.FormatYAML), "groupable"},
		{string(cli.FormatTable), "specialized-only"},
	} {
		parent := NewInternalKindCmdForKind("object_spec")
		if err := parent.PersistentPreRunE(parent, nil); err != nil {
			t.Fatalf("parent PersistentPreRunE failed: %v", err)
		}
		fCmd := parent.Commands()[0]
		h.wireCommandWithFormat(fCmd, tc.format)
		if tc.format != string(cli.FormatTable) {
			setFlagValue(t, fCmd, "format", tc.format)
		}
		if tc.flag != "" {
			setFlagValue(t, fCmd, tc.flag, "true")
		}
		if err := runInternalKindFields(fCmd, nil); err != nil {
			t.Fatalf("runInternalKindFields(format=%s, flag=%s) failed: %v", tc.format, tc.flag, err)
		}
	}

	// Filter fallback returning AllFields + internalKindCompletion smoke test.
	logger := logging.GetLoggerFromContext(context.Background())
	kf := &objects.KindFields{
		Kind: "goal",
		AllFields: []objects.FieldInfo{
			{Name: "id", Type: "string", Traits: []string{"readable"}, Required: true, Description: "ID"},
		},
	}
	if all := filterFields(kf, false, false, false, false, logger); len(all) != 1 {
		t.Fatalf("expected AllFields fallback, got %v", all)
	}
	suggestions, directive := internalKindCompletion(nil, nil, "go")
	if directive == cobra.ShellCompDirectiveError {
		t.Fatalf("unexpected completion error: %v", suggestions)
	}
}

func TestCoverageElevation_ListOutputCoordinationAndHelpers(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "Goal 1", objects.FieldKeyStatus: "active", objects.FieldKeyMetadata: map[string]any{"built_in": true}},
				{objects.FieldKeyID: "G-2", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "Goal 2"},
			},
		},
		countErr: errors.New("count unavailable"),
	}
	cmd, proc := newProcessorForStub(t, root, stub, cli.FormatTable)

	// calculatePerKindLimit branches.
	if got := calculatePerKindLimit(&internalQueryContext{MaxPageSize: 25}); got != 25 {
		t.Fatalf("expected 25, got %d", got)
	}
	if got := calculatePerKindLimit(&internalQueryContext{DefaultPageSize: 15}); got != 15 {
		t.Fatalf("expected 15, got %d", got)
	}
	if got := calculatePerKindLimit(&internalQueryContext{}); got != 10 {
		t.Fatalf("expected default 10, got %d", got)
	}

	// shouldIncludeObjectWithFallback and filterResultByVisibility.
	pubObj := map[string]any{objects.FieldKeyID: "P-1", objects.FieldKeyKind: "goal"}
	biObj := map[string]any{objects.FieldKeyID: "B-1", objects.FieldKeyKind: "goal", objects.FieldKeyMetadata: map[string]any{"built_in": true}}
	intObj := map[string]any{objects.FieldKeyID: "I-1", objects.FieldKeyKind: "goal", objects.FieldKeyMetadata: map[string]any{"internal": true}}
	if !shouldIncludeObjectWithFallback(pubObj, false, false, false, nil) {
		t.Fatal("nil defaultFn must return true")
	}
	res := &storage.QueryResult{Objects: []map[string]any{pubObj, biObj, intObj}, Meta: map[string]any{}}
	filterResultByVisibility(res, false, false, true)
	if len(res.Objects) != 3 {
		t.Fatalf("allObjects should keep 3, got %d", len(res.Objects))
	}
	filterResultByVisibility(res, true, false, false)
	if len(res.Objects) != 1 || res.Objects[0][objects.FieldKeyID] != "B-1" {
		t.Fatalf("builtInOnly expected B-1, got %+v", res.Objects)
	}
	res2 := &storage.QueryResult{Objects: []map[string]any{pubObj, biObj, intObj}, Meta: map[string]any{}}
	filterResultByVisibility(res2, false, true, false)
	if len(res2.Objects) != 1 || res2.Objects[0][objects.FieldKeyID] != "I-1" {
		t.Fatalf("internalOnly expected I-1, got %+v", res2.Objects)
	}

	// addKindResults countErr fallback + truncation with effectiveLimit <= 0.
	counts := map[string]int{}
	trunc := map[string]bool{}
	combined := addKindResults(proc, stub, proc.SecurityContext(), proc.StorageContext(), "goal", false, false, true, nil, counts, trunc, 0)
	if len(combined) != 2 || counts["goal"] != 2 {
		t.Fatalf("addKindResults fallback failed: len=%d counts=%v", len(combined), counts)
	}
	stub.countErr = nil
	stub.countVal = 99
	truncRes := addKindResults(proc, stub, proc.SecurityContext(), proc.StorageContext(), "goal", false, false, true, nil, counts, trunc, 1)
	if !trunc["goal"] || len(truncRes) == 0 {
		t.Fatal("expected truncation flag for goal when totalCount > effectiveLimit")
	}

	// outputAllInternalTable + internalListFilterDescription + buildGroupedResult.
	if internalListFilterDescription(true, false, false) != internalSourceBuiltIn {
		t.Fatal("built-in filter description mismatch")
	}
	if internalListFilterDescription(false, true, false) != internalSourceInternal {
		t.Fatal("internal filter description mismatch")
	}
	if internalListFilterDescription(false, false, true) != "all" {
		t.Fatal("all filter description mismatch")
	}
	if !strings.Contains(internalListFilterDescription(false, false, false), internalSourceBuiltIn) {
		t.Fatal("default filter description mismatch")
	}
	allObjs := append(stub.listRes.Objects, map[string]any{objects.FieldKeyID: "U-1", objects.FieldKeyTitle: "No Kind"})
	outputAllInternalTable(cmd, allObjs, map[string]int{"goal": 5, "unknown": 1}, map[string]bool{"goal": true}, false, false, true)
	grouped := buildGroupedResult(allObjs, "", false)
	if len(grouped.Groups["unknown"]) != 1 {
		t.Fatalf("expected unknown kind group, got %+v", grouped.Groups)
	}
}

func TestCoverageElevation_ListTableColumnsIDsOnlyAndCoordinator(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	outCmd := NewInternalListCmd()
	buf := wireCommandWithStub(t, outCmd, root, &elevatedStubStorage{}, cli.FormatTable)
	setFlagValue(t, outCmd, "columns", " ,badcol,empty:,id:0,:5,id:12,title_name:24")

	fields, widths, headers := parseInternalColumnsSpec(" ,badcol,empty:,id:0,:5,id:12,title_name:24")
	if len(fields) != 2 || widths[0] != 12 || headers[1] != "Title name" {
		t.Fatalf("unexpected parseInternalColumnsSpec: %v %v %v", fields, widths, headers)
	}

	groupedRes := &storage.QueryResult{
		Objects: []map[string]any{{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "T1"}},
		Groups: map[string][]map[string]any{
			"active": {{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "T1"}},
		},
		Meta: map[string]any{"total_groups": 1, "total_count": 1},
	}
	outputList(outCmd, groupedRes, cli.FormatTable, "goal", false)
	if !strings.Contains(buf.String(), "Grouped results for goal") {
		t.Fatalf("expected grouped table output, got %q", buf.String())
	}

	ungroupedRes := &storage.QueryResult{
		Objects: []map[string]any{{objects.FieldKeyID: "G-1", objects.FieldKeyKind: "goal", objects.FieldKeyTitle: "T1"}},
		Meta:    map[string]any{"total_count": 1},
	}
	outputList(outCmd, ungroupedRes, cli.FormatTable, "goal", false)
	outputList(outCmd, groupedRes, cli.FormatTable, "goal", true)
	outputList(outCmd, ungroupedRes, cli.FormatJSON, "goal", true)

	// outputListIDsOnly failingWriter triggers coordinator output error path.
	failCmd := NewInternalListCmd()
	failCmd.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), failingWriter{}))
	failCLICtx := cli.ContextForProjectRoot(root)
	failCLICtx.Format = cli.FormatJSON
	cli.SetContext(failCmd, failCLICtx)
	outputListIDsOnly(failCmd, ungroupedRes, cli.FormatJSON, "goal")

	// Direct coordinator emission with kind, count, and error populated.
	emitInternalListEventViaCoordinator(context.Background(), root, nil, "op-1", "list_kind", internalListStatusError, "goal", 2, errors.New("emit boom"), internalProfileSystem)
	emitInternalListErrorViaCoordinator(context.Background(), root, nil, "list_kind", "msg", errors.New("err boom"), internalProfileSystem)

	// resolveVisibilityGroupPart direct boundaries.
	if got := resolveVisibilityGroupPart(map[string]any{}, internalKindLifecycle, nil); got != internalSourceInternal {
		t.Fatalf("expected internal for lifecycle, got %q", got)
	}
	if got := resolveVisibilityGroupPart(map[string]any{}, "", nil); got != "(none)" {
		t.Fatalf("expected (none) for empty kind, got %q", got)
	}
}

func TestCoverageElevation_ProcessNextIDAndYAMLDocBoundaries(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	if err := runInternalProcess(nilCtxCmd(), nil); err == nil {
		t.Fatal("expected error when process has no CLI context")
	}

	// outputTable covering success, error, ObjectID, and Description fields.
	procCmd := NewInternalProcessCmd()
	buf := wireCommandWithStub(t, procCmd, root, &elevatedStubStorage{}, cli.FormatTable)
	procRes := &processing.ProcessingResult{
		SuccessCount: 1,
		FailureCount: 1,
		Operations: []processing.OperationResult{
			{Index: 0, Type: "create", Status: "success", ObjectID: "GOAL-1", Description: "created goal"},
			{Index: 1, Type: "delete", Status: "failed", Error: "denied"},
		},
	}
	if err := outputTable(procCmd, procRes); err != nil {
		t.Fatalf("outputTable failed: %v", err)
	}
	if !strings.Contains(buf.String(), "(ID: GOAL-1)") || !strings.Contains(buf.String(), "failed (denied)") {
		t.Fatalf("unexpected outputTable output: %q", buf.String())
	}

	// runInternalProcess dry-run with a valid reference file in JSON and table formats.
	refPath := filepath.Join(root, "ops.yaml")
	writeTestYAMLFile(t, refPath, "format: data\nobjects:\n  - kind: goal\n    id: GOAL-10\n    title: Process Goal\n")
	setFlagValue(t, procCmd, "file", refPath)
	setFlagValue(t, procCmd, "dry-run", "true")
	if err := runInternalProcess(procCmd, nil); err != nil {
		t.Fatalf("runInternalProcess table dry-run failed: %v", err)
	}
	wireCommandWithStub(t, procCmd, root, &elevatedStubStorage{}, cli.FormatJSON)
	if err := runInternalProcess(procCmd, nil); err != nil {
		t.Fatalf("runInternalProcess json dry-run failed: %v", err)
	}

	// NextSequentialID edge cases.
	pat := regexp.MustCompile(`^IMP-(\d+)$`)
	objs := []map[string]any{
		{},
		{objects.FieldKeyID: "OTHER-9"},
		{objects.FieldKeyID: "IMP-004"},
		{objects.FieldKeyID: "IMP-002"},
	}
	if got := NextSequentialID(objs, pat, "IMP-%03d"); got != "IMP-005" {
		t.Fatalf("expected IMP-005, got %q", got)
	}

	// loadYAMLDoc & cloneYAMLDoc edge cases (missing, invalid, empty, nested maps/slices, nil).
	if _, err := loadYAMLDoc(filepath.Join(root, "does-not-exist.yaml")); err == nil {
		t.Fatal("expected error loading nonexistent YAML")
	}
	emptyPath := filepath.Join(root, "empty.yaml")
	writeTestYAMLFile(t, emptyPath, "")
	if doc, err := loadYAMLDoc(emptyPath); err != nil || doc == nil {
		t.Fatalf("expected non-nil empty map for empty YAML, got %v %v", doc, err)
	}
	if cloned := cloneYAMLDoc(nil); cloned == nil || len(cloned) != 0 {
		t.Fatalf("cloneYAMLDoc(nil) failed: %v", cloned)
	}
	if clonedSlice := cloneYAMLDocSlice(nil); clonedSlice != nil {
		t.Fatalf("cloneYAMLDocSlice(nil) expected nil, got %v", clonedSlice)
	}
	nested := map[string]any{
		"m": map[string]any{"k": "v"},
		"s": []any{map[string]any{"a": 1}, []any{"x"}, "plain"},
	}
	cp := cloneYAMLDoc(nested)
	cp["m"].(map[string]any)["k"] = "changed"
	if nested["m"].(map[string]any)["k"] != "v" {
		t.Fatal("cloneYAMLDoc did not deep-copy nested map")
	}
}

func TestCoverageElevation_CLIExampleGeneratorBoundaries(t *testing.T) {
	builder, err := NewExampleBuilder()
	if err != nil {
		t.Fatalf("NewExampleBuilder failed: %v", err)
	}
	gen := builder.
		WithFieldGenerator("custom_field", func(name string, _ map[string]any, _ string) (any, error) {
			return "gen-" + name, nil
		}).
		WithFieldGenerators(map[string]FieldValueGenerator{
			"err_field": func(string, map[string]any, string) (any, error) {
				return nil, errors.New("gen error")
			},
		}).
		WithFieldOverride("override_field", "overridden").
		WithFieldOverrides(map[string]any{"second_override": 42}).
		WithOptionalFields(true).
		ExcludeField("updated_by").
		ExcludeFields("created_by", "archived_by").
		Build()

	if v, err := gen.GenerateExampleValue("override_field", nil, "goal"); err != nil || v != "overridden" {
		t.Fatalf("override failed: %v %v", v, err)
	}
	if v, err := gen.GenerateExampleValue("custom_field", nil, "goal"); err != nil || v != "gen-custom_field" {
		t.Fatalf("custom generator failed: %v %v", v, err)
	}

	cases := []struct {
		name string
		def  map[string]any
		kind string
	}{
		{"status_enum", map[string]any{"type": "string", "validation": map[string]any{"enum": []any{"open"}}}, "goal"},
		{"comp_id", map[string]any{"type": "string", "validation": map[string]any{"pattern": "^COMP-\\d+$"}}, "component"},
		{"bli_id", map[string]any{"type": "string", "validation": map[string]any{"pattern": "^BLI-\\d+$"}}, "backlog_item"},
		{"gen_id", map[string]any{"type": "string", "validation": map[string]any{"pattern": "^[A-Z]+-\\d+$"}}, "goal"},
		{"gen_id_short", map[string]any{"type": "string", "validation": map[string]any{"pattern": "^[A-Z]+-\\d+$"}}, "go"},
		{"title", map[string]any{"type": "string"}, "goal"},
		{"description", map[string]any{"type": "string"}, "goal"},
		{"status", map[string]any{"type": "string"}, "goal"},
		{"other_str", map[string]any{"type": "string"}, "goal"},
		{"tags", map[string]any{"type": "list"}, "goal"},
		{"count", map[string]any{"type": "integer"}, "goal"},
		{"flag", map[string]any{"type": "boolean"}, "goal"},
		{"meta", map[string]any{"type": "object"}, "goal"},
		{"unknown", map[string]any{"type": "mystery"}, "goal"},
	}
	for _, tc := range cases {
		if _, err := gen.GenerateExampleValue(tc.name, tc.def, tc.kind); err != nil {
			t.Fatalf("GenerateExampleValue(%s) failed: %v", tc.name, err)
		}
	}

	if _, err := gen.GenerateExampleObject("nonexistent_kind_xyz", ""); err == nil {
		t.Fatal("expected error for unknown kind in GenerateExampleObject")
	}
	if _, err := gen.GenerateYAMLExample("nonexistent_kind_xyz", ""); err == nil {
		t.Fatal("expected error for unknown kind in GenerateYAMLExample")
	}
	if _, err := gen.GenerateCLICommandExamples("nonexistent_kind_xyz"); err == nil {
		t.Fatal("expected error for unknown kind in GenerateCLICommandExamples")
	}

	// Default generator + missing template directory error paths.
	defaultGen, err := NewCLIExampleGenerator()
	if err != nil {
		t.Fatalf("NewCLIExampleGenerator failed: %v", err)
	}
	if _, err := defaultGen.GenerateGraphCLICommandExamples("goal"); err != nil {
		t.Fatalf("GenerateGraphCLICommandExamples failed: %v", err)
	}
	if _, err := defaultGen.GenerateGraphBootstrapScriptExample("goal", 2); err != nil {
		t.Fatalf("GenerateGraphBootstrapScriptExample failed: %v", err)
	}
	if _, err := defaultGen.GenerateBootstrapScriptExample("goal", 2); err != nil {
		t.Fatalf("GenerateBootstrapScriptExample failed: %v", err)
	}

	missingTmplBuilder, err := NewExampleBuilder()
	if err != nil {
		t.Fatalf("NewExampleBuilder(missing tmpl) failed: %v", err)
	}
	missingGen := missingTmplBuilder.WithTemplatesDir(filepath.Join(t.TempDir(), "no-templates")).Build()
	if _, err := missingGen.GenerateBootstrapScriptExample("goal", 1); err == nil {
		t.Fatal("expected missing template error")
	}
	if got := findGoModRoot(t.TempDir()); got != "" {
		t.Fatalf("expected empty go.mod root for isolated temp dir, got %q", got)
	}
}

func TestCoverageElevation_AdditionalFlagAndErrorPaths(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{
		readByID:      map[string]map[string]any{"GOAL-1": {objects.FieldKeyID: "GOAL-1"}},
		bulkDeleteErr: errors.New("bulk delete fail"),
	}
	_, proc := newProcessorForStub(t, root, stub, cli.FormatJSON)

	// bulk.go & bulk_helpers.go missing flags / error paths.
	buMissing := NewInternalBulkUpdateCmd()
	wireCommandWithStub(t, buMissing, root, stub, cli.FormatJSON)
	if err := runInternalBulkUpdate(buMissing, nil); err == nil {
		t.Fatal("expected missing --file error on bulk update")
	}
	noDryCreate := &cobra.Command{Use: "create"}
	noDryCreate.Flags().String("file", "", "")
	wireCommandWithStub(t, noDryCreate, root, stub, cli.FormatJSON)
	cFile := filepath.Join(root, "c.yaml")
	writeTestYAMLFile(t, cFile, "- title: X\n")
	setFlagValue(t, noDryCreate, "file", cFile)
	if err := runInternalBulkCreate(noDryCreate, []string{"goal"}); err != nil {
		t.Fatalf("bulk create without dry-run flag failed: %v", err)
	}
	noDryUpd := &cobra.Command{Use: "update"}
	noDryUpd.Flags().String("file", "", "")
	wireCommandWithStub(t, noDryUpd, root, stub, cli.FormatJSON)
	uFile := filepath.Join(root, "u.yaml")
	writeTestYAMLFile(t, uFile, "- id: GOAL-1\n  updates:\n    title: Y\n")
	setFlagValue(t, noDryUpd, "file", uFile)
	if err := runInternalBulkUpdate(noDryUpd, nil); err != nil {
		t.Fatalf("bulk update without dry-run flag failed: %v", err)
	}

	bdErrCmd := NewInternalBulkDeleteCmd()
	wireCommandWithStub(t, bdErrCmd, root, stub, cli.FormatJSON)
	setFlagValue(t, bdErrCmd, "ids", "GOAL-1")
	setFlagValue(t, bdErrCmd, "cascade", "true")
	if err := runInternalBulkDelete(bdErrCmd, nil); err == nil {
		t.Fatal("expected bulk delete error")
	}
	if err := flushBulkMutationResult(proc, nil, "delete"); err != nil {
		t.Fatalf("flushBulkMutationResult(nil) failed: %v", err)
	}
	if _, err := parseBulkDeleteFlags(NewInternalBulkDeleteCmd(), proc); err == nil {
		t.Fatal("expected parseBulkDeleteFlags missing IDs error")
	}
	badBagDel := &cobra.Command{Use: "delete"}
	badBagDel.Flags().String("ids", "GOAL-1", "")
	badBagDel.Flags().String("file", "", "")
	if _, err := parseBulkDeleteFlags(badBagDel, proc); err == nil {
		t.Fatal("expected parseBulkDeleteFlags missing bool flags error")
	}
	if inferred := uniqueKindsFromObjectIDs([]string{"unknown-123", "bli-456"}); len(inferred) == 0 {
		t.Log("inferred kinds empty for non-canonical prefixes")
	}
}

func TestCoverageElevation_CreateDeleteProcessUpdateAndRootFields(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{
		readByID: map[string]map[string]any{"GOAL-1": {objects.FieldKeyID: "GOAL-1"}},
	}
	_, proc := newProcessorForStub(t, root, stub, cli.FormatJSON)

	// create.go kind mismatch + missing dry-run flag.
	crMismatch := NewInternalCreateCmd()
	wireCommandWithStub(t, crMismatch, root, stub, cli.FormatJSON)
	setFlagValue(t, crMismatch, "data", "kind: decision\ntitle: wrong\n")
	if err := runInternalCreate(crMismatch, []string{"goal"}); err == nil {
		t.Fatal("expected kind mismatch error on create")
	}
	noDryCr := &cobra.Command{Use: "create"}
	noDryCr.Flags().String("file", "", "")
	noDryCr.Flags().String("data", "title: Ok\n", "")
	wireCommandWithStub(t, noDryCr, root, stub, cli.FormatJSON)
	if err := runInternalCreate(noDryCr, []string{"goal"}); err != nil {
		t.Fatalf("create without dry-run flag failed: %v", err)
	}

	// delete.go missing flags fallback branches.
	noFlagDel := &cobra.Command{Use: "delete"}
	wireCommandWithStub(t, noFlagDel, root, stub, cli.FormatJSON)
	if err := runInternalDelete(noFlagDel, []string{"GOAL-1"}); err == nil {
		t.Fatal("expected fail-closed error when delete lacks cascade/unlink flags")
	}
	noDryDel := &cobra.Command{Use: "delete"}
	noDryDel.Flags().Bool("cascade", true, "")
	noDryDel.Flags().Bool("unlink-references", false, "")
	wireCommandWithStub(t, noDryDel, root, stub, cli.FormatJSON)
	if err := runInternalDelete(noDryDel, []string{"GOAL-1"}); err != nil {
		t.Fatalf("delete without dry-run flag failed: %v", err)
	}

	// update_helpers.go auto-status errors across file/data/field + empty updates.
	updDataFile := filepath.Join(root, "upd_auto.yaml")
	writeTestYAMLFile(t, updDataFile, "title: A\n")
	for _, flagKV := range [][2]string{
		{"file", updDataFile},
		{"data", "title: B\n"},
		{"field", "title=C"},
	} {
		uCmd := NewInternalUpdateCmd()
		wireCommandWithStub(t, uCmd, root, stub, cli.FormatJSON)
		setFlagValue(t, uCmd, flagKV[0], flagKV[1])
		setFlagValue(t, uCmd, "auto-status", "true")
		if _, err := buildAllUpdates(uCmd, proc, map[string]any{objects.FieldKeyID: "X-1"}); err == nil {
			t.Fatalf("expected auto-status error for %s", flagKV[0])
		}
	}
	uEmpty := NewInternalUpdateCmd()
	wireCommandWithStub(t, uEmpty, root, stub, cli.FormatJSON)
	setFlagValue(t, uEmpty, "auto-status", "false")
	if _, err := buildAllUpdates(uEmpty, proc, map[string]any{objects.FieldKeyID: "X-1"}); err == nil {
		t.Fatal("expected empty updates error")
	}

	// process.go missing dry-run flag + unsupported format processing error.
	noDryProc := &cobra.Command{Use: "process"}
	noDryProc.Flags().String("file", updDataFile, "")
	wireCommandWithStub(t, noDryProc, root, stub, cli.FormatJSON)
	if err := runInternalProcess(noDryProc, nil); err == nil {
		t.Fatal("expected missing dry-run flag error on process")
	}
	badRef := filepath.Join(root, "bad_ref.yaml")
	writeTestYAMLFile(t, badRef, "format: unsupported_format_xyz\n")
	procCmd := NewInternalProcessCmd()
	wireCommandWithStub(t, procCmd, root, stub, cli.FormatJSON)
	setFlagValue(t, procCmd, "file", badRef)
	if err := runInternalProcess(procCmd, nil); err == nil {
		t.Fatal("expected process reference file error")
	}

	// root_fields.go missing flags error + next_id_helpers.go non-numeric capture.
	if err := runInternalRootFields(&cobra.Command{}, nil); err == nil {
		t.Fatal("expected ParseFieldsFlags error on root fields")
	}
	alphaPat := regexp.MustCompile(`^IMP-([0-9a-z]+)$`)
	if got := NextSequentialID([]map[string]any{{objects.FieldKeyID: "IMP-abc"}}, alphaPat, "IMP-%03d"); got != "IMP-001" {
		t.Fatalf("expected IMP-001 for non-numeric capture, got %q", got)
	}
}

func TestCoverageElevation_PreRunListErrorsAndSpecLoaderBoundaries(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{listErr: errors.New("list fail"), countErr: errors.New("count fail")}
	_, proc := newProcessorForStub(t, root, stub, cli.FormatJSON)

	// internal.go requireAdminRole nil cmdCtx + nil cliCtx; PreRun kind validation error; flag completion error.
	if err := requireAdminRole(nilCtxCmd(), nil); err == nil {
		t.Fatal("expected error from requireAdminRole with nil cliCtx")
	}
	badCreate := NewInternalCreateCmd()
	cli.SetContext(badCreate, cli.ContextForProjectRoot(root))
	if err := runInternalPersistentPreRunE(badCreate, []string{"totally_invalid_kind_xyz"}); err == nil {
		t.Fatal("expected pre-run kind validation error")
	}
	registerInternalFlagCompletions(&cobra.Command{}, flagCompletionEntry{name: "nonexistent_flag", fn: internalCompleteGroupBy})

	// kind.go missing processor + missing flags + convertFieldsToMaps with traits.
	p1 := NewInternalKindCmdForKind("object_spec")
	if err := p1.PersistentPreRunE(p1, nil); err != nil {
		t.Fatalf("p1 PersistentPreRunE: %v", err)
	}
	fNil := p1.Commands()[0]
	cli.SetContext(fNil, nil)
	if err := runInternalKindFields(fNil, nil); err == nil {
		t.Fatal("expected missing processor error on kind fields")
	}
	p2 := NewInternalKindCmdForKind("object_spec")
	bareFields := &cobra.Command{Use: "fields"}
	p2.AddCommand(bareFields)
	if err := p2.PersistentPreRunE(p2, nil); err != nil {
		t.Fatalf("p2 PersistentPreRunE: %v", err)
	}
	wireCommandWithStub(t, bareFields, root, stub, cli.FormatJSON)
	if err := runInternalKindFields(bareFields, nil); err == nil {
		t.Fatal("expected missing flags error on kind fields")
	}
	mapsOut := convertFieldsToMaps([]objects.FieldInfo{{Name: "f1", Type: "string", Traits: []string{"readable"}, Required: true, Description: "desc"}})
	if len(mapsOut) != 1 || mapsOut[0]["required"] != true {
		t.Fatalf("unexpected convertFieldsToMaps output: %+v", mapsOut)
	}

	// get.go nilCtx, list.go nilCtx + canonical pre-run + single-kind Run error, list_helpers & list_output.
	if err := runInternalGet(nilCtxCmd(), []string{"GOAL-1"}); err == nil {
		t.Fatal("expected nilCtx error on runInternalGet")
	}
	if err := runInternalList(nilCtxCmd(), nil); err == nil {
		t.Fatal("expected nilCtx error on runInternalList")
	}
	if _, err := parseInternalListFlags(&cobra.Command{}, proc); err == nil {
		t.Fatal("expected parseInternalListFlags missing flags error")
	}
	if isInternalObject(map[string]any{objects.FieldKeyKind: "unknown_kind_xyz_999"}) {
		t.Fatal("unknown kind must not be internal")
	}
	failOut := NewInternalListCmd()
	failOut.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), failingWriter{}))
	writeBestEffortListOutput(failOut, []byte("hello"))

	// Single-kind runInternalList error path (clipkg.Run write error via failingWriter).
	h := newCycle243Harness(t)
	errListCmd := NewInternalListCmd()
	errListCtx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), failingWriter{})
	errListCmd.SetContext(cli.WithStorageProvider(errListCtx, h.storage))
	errListCLICtx := cli.ContextForProjectRoot(h.root)
	errListCLICtx.Profile = ""
	cli.SetContext(errListCmd, errListCLICtx)
	ensureCmdAnnotations(errListCmd)
	errListCmd.Annotations[AnnotationKindCanonical] = "goal"
	setFlagValue(t, errListCmd, "count", "true")
	if err := runInternalList(errListCmd, []string{"goal"}); err == nil {
		t.Fatal("expected single-kind runInternalList error with failingWriter")
	}
}

func TestCoverageElevation_BlockedDirAndSpecScanBoundaries(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	stub := &elevatedStubStorage{listErr: errors.New("list fail"), countErr: errors.New("count fail")}
	failOut, proc := newProcessorForStub(t, root, stub, cli.FormatJSON)

	// parseInternalListFlags with harness list flags present but missing --built-in.
	partialListCmd := &cobra.Command{Use: "list"}
	clipkg.AddListFlags(partialListCmd)
	if _, err := parseInternalListFlags(partialListCmd, proc); err == nil {
		t.Fatal("expected parseInternalListFlags error when --built-in is missing")
	}

	// ENOTDIR stat/storage failure on blockedRoot (root-safe across OSes).
	blockedRoot := t.TempDir()
	writeTestYAMLFile(t, filepath.Join(blockedRoot, ".zqk"), "not a directory")
	blockedList := NewInternalListCmd()
	wireCommandWithStub(t, blockedList, blockedRoot, stub, cli.FormatJSON)
	cli.GetContext(blockedList).Profile = ""
	if err := runInternalList(blockedList, nil); err == nil {
		t.Fatal("expected storage init error on runInternalList with blocked .zqk")
	}
	blockedGet := NewInternalGetCmd()
	wireCommandWithStub(t, blockedGet, blockedRoot, stub, cli.FormatJSON)
	if err := runInternalGet(blockedGet, []string{"GOAL-1"}); err == nil {
		t.Fatal("expected storage init error on runInternalGet with blocked .zqk")
	}
	blockedCnt := NewInternalCountCmd()
	wireCommandWithStub(t, blockedCnt, blockedRoot, stub, cli.FormatJSON)
	if err := runInternalCount(blockedCnt, nil); err == nil {
		t.Fatal("expected storage init error on runInternalCount with blocked .zqk")
	}
	if _, err := scanLifecycleDirectory(filepath.Join(blockedRoot, ".zqk", "specs", "lifecycles"), false, false, true); err == nil {
		t.Fatal("expected ENOTDIR error from scanLifecycleDirectory")
	}
	if err := listLifecycleDefinitions(failOut, proc, stub, blockedRoot, false, false, true, "", false); err == nil {
		t.Fatal("expected ENOTDIR error from listLifecycleDefinitions")
	}
	if _, err := ScanObjectSpecsFromFiles(blockedRoot); err == nil {
		t.Fatal("expected ENOTDIR error from ScanObjectSpecsFromFiles")
	}
	if err := listObjectSpecs(failOut, proc, stub, blockedRoot, false, false, true, "", false); err == nil {
		t.Fatal("expected ENOTDIR error from listObjectSpecs")
	}
	// AppleDouble file skipped by ScanObjectSpecsFromFiles.
	adRoot := t.TempDir()
	writeTestYAMLFile(t, filepath.Join(adRoot, ".zqk", "specs", "objects", "._ignored.yaml"), "ontology: ignored\n")
	if res, err := ScanObjectSpecsFromFiles(adRoot); err != nil || len(res.Objects) != 0 {
		t.Fatalf("expected AppleDouble skipped, got res=%+v err=%v", res, err)
	}
}

func TestCoverageElevation_CountAndExampleGenDeepBranches(t *testing.T) {
	root := isolatedBoundaryRoot(t)
	errStub := &elevatedStubStorage{listErr: errors.New("list fail"), countErr: errors.New("count fail")}
	cmd, proc := newProcessorForStub(t, root, errStub, cli.FormatJSON)
	secCtx := proc.SecurityContext()
	stCtx := proc.StorageContext()

	// count.go invalid kind, parseCountFlags missing flags, countKind list error, countAllKinds AllObjects + canceled ctx.
	badKindCnt := NewInternalCountCmd()
	wireCommandWithStub(t, badKindCnt, root, errStub, cli.FormatJSON)
	if err := runInternalCount(badKindCnt, []string{"totally_invalid_kind_xyz"}); err == nil {
		t.Fatal("expected invalid kind error on runInternalCount")
	}
	if _, err := parseCountFlags(&cobra.Command{}, proc); err == nil {
		t.Fatal("expected parseCountFlags missing flags error")
	}
	if _, err := countKind(proc, errStub, secCtx, stCtx, "goal", &CountFlags{}, true); err == nil {
		t.Fatal("expected countKind list error")
	}
	if err := countAllKinds(cmd, proc, errStub, secCtx, stCtx, &CountFlags{AllObjects: true}); err != nil {
		t.Fatalf("countAllKinds AllObjects failed: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cCmd := NewInternalCountCmd()
	cCmd.SetContext(cli.WithStorageProvider(canceledCtx, errStub))
	cli.SetContext(cCmd, cli.ContextForProjectRoot(root))
	cProc, err := newInternalProcessor(cCmd)
	if err != nil {
		t.Fatalf("newInternalProcessor(canceled): %v", err)
	}
	if err := countAllKinds(cCmd, cProc, errStub, secCtx, stCtx, &CountFlags{AllObjects: true}); err == nil {
		t.Fatal("expected canceled error from countAllKinds")
	}
	manyKinds := make([]string, 32)
	for i := range manyKinds {
		manyKinds[i] = "goal"
	}
	if err := countMultipleKinds(cCmd, cProc, errStub, secCtx, stCtx, manyKinds, &CountFlags{AllObjects: true}); err == nil {
		t.Fatal("expected canceled error from countMultipleKinds")
	}

	// cli_example_generator.go: fallback template lookup via isolated root, domain extraction, cache hit, error skips.
	writeTestYAMLFile(t, filepath.Join(root, ".zqk", "specs", "objects", "goal.yaml"), "domain: exampledom\n")
	writeTestYAMLFile(t, filepath.Join(root, ".zqk", "specs", "objects", "bad_domain.yaml"), ":::\t[bad")
	b, err := NewExampleBuilder()
	if err != nil {
		t.Fatalf("NewExampleBuilder in isolated root failed: %v", err)
	}
	g := b.WithFieldGenerator("title", func(string, map[string]any, string) (any, error) {
		return nil, errors.New("skip title")
	}).Build()
	obj, err := g.GenerateExampleObject("goal", "")
	if err != nil || obj[objects.FieldKeyDomain] != "exampledom" {
		t.Fatalf("expected extracted domain exampledom, got obj=%v err=%v", obj, err)
	}
	if _, err := g.extractDomainFromSpec("bad_domain"); err == nil {
		t.Fatal("expected bad_domain YAML error")
	}
	if _, err := g.GenerateCLICommandExamples("goal"); err != nil {
		t.Fatalf("GenerateCLICommandExamples failed: %v", err)
	}
	if _, err := g.GenerateCLICommandExamples("goal"); err != nil {
		t.Fatalf("GenerateCLICommandExamples cached hit failed: %v", err)
	}
	if _, err := g.GenerateBootstrapScriptExample("nonexistent_kind_xyz", 1); err == nil {
		t.Fatal("expected error for unknown kind in GenerateBootstrapScriptExample")
	}
	bNoTmpl, err := NewExampleBuilder()
	if err != nil {
		t.Fatalf("NewExampleBuilder(noTmpl) failed: %v", err)
	}
	noTmpl := bNoTmpl.WithTemplatesDir(filepath.Join(root, "empty-tmpls")).Build()
	if ex, err := noTmpl.GenerateCLICommandExamples("goal"); err != nil || len(ex) != 0 {
		t.Fatalf("expected graceful empty examples for missing templates, got %v %v", ex, err)
	}
	// Custom template without trailing newline hits section separator append.
	customTmplDir := filepath.Join(root, "custom-tmpls")
	writeTestYAMLFile(t, filepath.Join(customTmplDir, "list.tmpl"), "{cli} object list {kind}")
	bCustom, err := NewExampleBuilder()
	if err != nil {
		t.Fatalf("NewExampleBuilder(custom) failed: %v", err)
	}
	customGen := bCustom.WithTemplatesDir(customTmplDir).Build()
	if ex, err := customGen.GenerateCLICommandExamples("goal"); err != nil || len(ex) < 2 {
		t.Fatalf("expected custom template output with separator, got %v %v", ex, err)
	}
}

func TestCoverageElevation_VisibilitySpecInheritance(t *testing.T) {
	specRoot := t.TempDir()
	writeTestYAMLFile(t, filepath.Join(specRoot, ".zqk", "specs", "objects", "no_vis.yaml"), "ontology: no_vis\n")
	writeTestYAMLFile(t, filepath.Join(specRoot, ".zqk", "specs", "objects", "parent_vis.yaml"), "ontology: parent_vis\nvisibility: internal\n")
	writeTestYAMLFile(t, filepath.Join(specRoot, ".zqk", "specs", "objects", "child_vis.yaml"), "ontology: child_vis\nextends: parent_vis\n")
	writeTestYAMLFile(t, filepath.Join(specRoot, ".zqk", "specs", "objects", "parent_empty.yaml"), "ontology: parent_empty\n")
	writeTestYAMLFile(t, filepath.Join(specRoot, ".zqk", "specs", "objects", "child_empty.yaml"), "ontology: child_empty\nextends: parent_empty\n")

	loader := objects.NewSpecLoader(specRoot)
	if got := resolveVisibilityGroupPart(map[string]any{}, "no_vis", loader); got != "(none)" {
		t.Fatalf("expected (none) for no_vis, got %q", got)
	}
	if got := resolveVisibilityGroupPart(map[string]any{}, "child_vis", loader); got != internalSourceInternal {
		t.Fatalf("expected internal for child_vis, got %q", got)
	}
	if got := resolveVisibilityGroupPart(map[string]any{}, "child_empty", loader); got != "(none)" {
		t.Fatalf("expected (none) for child_empty, got %q", got)
	}
}
