package object

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

type objectWave2MoveStub struct {
	objectWave2StubStorage
	moveFn func(ctx context.Context, secCtx *storage.SecurityContext, id, newKind string, updateRefs bool) error
}

func (s *objectWave2MoveStub) Move(ctx context.Context, secCtx *storage.SecurityContext, id, newKind string, updateRefs bool) error {
	if s.moveFn != nil {
		return s.moveFn(ctx, secCtx, id, newKind, updateRefs)
	}
	return nil
}

func newWave2DeepLifecycleTarget(id, kind, currentStatus string, lc *objects.Lifecycle, obj map[string]any) *loadedLifecycleTarget {
	statuses := make([]string, 0, len(lc.Statuses))
	sorted := make([]statusWithPercent, 0, len(lc.Statuses))
	curIdx := -1
	for i, st := range lc.Statuses {
		statuses = append(statuses, st.Value)
		if st.Value == currentStatus {
			curIdx = i
		}
		sorted = append(sorted, statusWithPercent{
			value:   st.Value,
			percent: objects.LifecycleProgressPercent(st.Value, lc.PercentComplete),
		})
	}
	return &loadedLifecycleTarget{
		id:             id,
		kind:           kind,
		current:        obj,
		currentStatus:  currentStatus,
		currentIdx:     curIdx,
		lifecycle:      lc,
		statuses:       statuses,
		sortedStatuses: sorted,
	}
}

func newWave2DeepTransitionCtx(t *testing.T) *transitionContext {
	t.Helper()
	lcLoader := objects.GetGlobalLifecycleLoader()
	specLoader := objects.GetGlobalSpecLoader()
	val := validation.NewGoValidatorWithLoaders(specLoader, lcLoader)
	return &transitionContext{
		ctx:          context.Background(),
		secCtx:       pkgctx.NewSystemSecurityContext(),
		env:          &objectTransitionEnv{specLoader: specLoader, lifecycleLoader: lcLoader, validator: val},
		flushTracker: newFlushKindTracker(4),
	}
}

func TestWave2ObjectList_DynamicSynonymAndPriorityPlanSort(t *testing.T) {
	ctx := context.Background()
	val, err := resolveDynamicSynonym("status", "active", ctx, &objectWave2StubStorage{})
	if err != nil || val != "active" {
		t.Fatalf("passthrough resolveDynamicSynonym = (%q, %v)", val, err)
	}

	// in_progress plan wins immediately
	inProgStub := &objectWave2StubStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *wave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Filters[pplanFieldStatus] == objectStatusInProgress {
				return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "PLAN-IP-1"}}}, nil
			}
			return &storage.QueryResult{}, nil
		},
	}
	got, err := resolveDynamicSynonym(pplanFieldPriorityRef, " current ", ctx, inProgStub)
	if err != nil || got != "PLAN-IP-1" {
		t.Fatalf("in_progress plan resolve = (%q, %v)", got, err)
	}

	// fallback to active plans sorted by active_order (int & float64) then plan_date desc
	activeStub := &objectWave2StubStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *wave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Filters[pplanFieldStatus] == objectStatusInProgress {
				return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: ""}}}, nil
			}
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: ""},
				{objects.FieldKeyID: "PLAN-NOORDER-OLD", objects.FieldKeyPlanDate: "2026-01-01"},
				{objects.FieldKeyID: "PLAN-NOORDER-NEW", objects.FieldKeyPlanDate: "2026-02-01"},
				{objects.FieldKeyID: "PLAN-ORD2", objects.FieldKeyActiveOrder: float64(2), objects.FieldKeyPlanDate: "2026-03-01"},
				{objects.FieldKeyID: "PLAN-ORD1-OLD", objects.FieldKeyActiveOrder: 1, objects.FieldKeyPlanDate: "2026-01-05"},
				{objects.FieldKeyID: "PLAN-ORD1-NEW", objects.FieldKeyActiveOrder: 1, objects.FieldKeyPlanDate: "2026-04-01"},
			}}, nil
		},
	}
	got, err = resolveDynamicSynonym(pplanFieldPriorityRef, "current", ctx, activeStub)
	if err != nil || got != "PLAN-ORD1-NEW" {
		t.Fatalf("active plan fallback resolve = (%q, %v)", got, err)
	}

	// error and empty active plans
	errStub := &objectWave2StubStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *wave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("list boom")
		},
	}
	if _, err := resolveDynamicSynonym(pplanFieldPriorityRef, "current", ctx, errStub); err == nil {
		t.Fatal("expected error when active query fails")
	}
	if _, err := resolveDynamicSynonym(pplanFieldPriorityRef, "current", ctx, &objectWave2StubStorage{}); err == nil {
		t.Fatal("expected error when no active plans exist")
	}
}

func TestWave2ObjectList_QuietProfileGroupLimitsAndCoordinationErrors(t *testing.T) {
	cmd, cmdOut := newWave2OutputCmd(t, "json")
	if cmdOut == nil {
		t.Fatal("expected output buffer")
	}
	filters := map[string]any{}
	applyQuietProfileFilters(cmd, filters)
	if _, ok := filters[objects.FieldKeyStatus]; ok {
		t.Fatal("expected no status filter without quiet profile")
	}
	cli.SetContext(cmd, cli.ContextForProjectAndProfile(t.TempDir(), objectProfileQuiet))
	applyQuietProfileFilters(cmd, filters)
	if _, ok := filters[objects.FieldKeyStatus]; !ok {
		t.Fatal("expected quiet profile status exclusion filter")
	}
	explicit := map[string]any{objects.FieldKeyStatus: "draft"}
	applyQuietProfileFilters(cmd, explicit)
	if explicit[objects.FieldKeyStatus] != "draft" {
		t.Fatal("expected explicit status filter preserved")
	}

	grouped := map[string][]map[string]any{
		"a": {{"id": "1"}, {"id": "2"}, {"id": "3"}},
		"b": {{"id": "4"}, {"id": "5"}},
	}
	limited := applyGroupLimits(grouped, 2, 3)
	total := 0
	for _, objs := range limited {
		if len(objs) > 2 {
			t.Fatalf("group exceeded groupLimit 2: %d", len(objs))
		}
		total += len(objs)
	}
	if total != 3 {
		t.Fatalf("applyGroupLimits total = %d, want 3", total)
	}

	// Coordinator error emitters run without panic even on temp root
	root := t.TempDir()
	stub := &objectWave2StubStorage{}
	emitObjectListErrorViaCoordinator(context.Background(), root, stub, "op", "msg", "goal", errors.New("boom"), "system")
	emitObjectListOutputErrorViaCoordinator(context.Background(), root, stub, "json", errors.New("out boom"), "system")
}

func TestWave2ObjectBulkCreate_ForceUpsertRetryAndDryRun(t *testing.T) {
	updated := map[string]int{}
	existing := map[string]bool{"G-EXIST": true, "G-DUP": true, "G-ERR": true}
	stub := &objectWave2StubStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if existing[id] {
				return map[string]any{objects.FieldKeyID: id}, nil
			}
			return nil, storage.ErrObjectNotFound
		},
		updateFn: func(_ context.Context, _ *storage.SecurityContext, id string, _ map[string]any) error {
			updated[id]++
			if id == "G-ERR" {
				return errors.New("update failed")
			}
			return nil
		},
	}
	cmd, out, proc := newWave2ProcessorWithStub(t, stub)

	// writeBulkCreateDryRun
	objs := []map[string]any{
		{objects.FieldKeyID: "G-EXIST", objects.FieldKeyKind: objects.KindGoal},
		{objects.FieldKeyID: "G-ERR", objects.FieldKeyKind: objects.KindGoal},
		{objects.FieldKeyID: "G-NEW", objects.FieldKeyKind: objects.KindGoal},
		{objects.FieldKeyKind: objects.KindGoal},
	}
	if err := writeBulkCreateDryRun(cmd, proc, objs); err != nil || !strings.Contains(out.String(), "Would create 4 objects") {
		t.Fatalf("writeBulkCreateDryRun: err=%v out=%q", err, out.String())
	}

	// applyForceUpsertBeforeBulkCreate
	remaining := applyForceUpsertBeforeBulkCreate(proc, objs)
	if len(remaining) != 2 || updated["G-EXIST"] != 1 || updated["G-ERR"] != 1 {
		t.Fatalf("applyForceUpsertBeforeBulkCreate: remaining=%d updated=%v", len(remaining), updated)
	}

	// bulkErrorMessage + retryBulkCreateErrorsWithForce
	if bulkErrorMessage(storage.BulkOperationError{Error: errors.New("e1"), Message: "m1"}) != "e1" ||
		bulkErrorMessage(storage.BulkOperationError{Message: "m2"}) != "m2" {
		t.Fatal("unexpected bulkErrorMessage")
	}
	retryObjs := []map[string]any{
		{objects.FieldKeyID: "G-DUP", objects.FieldKeyKind: objects.KindGoal},
		{objects.FieldKeyID: "", objects.FieldKeyKind: objects.KindGoal},
		{objects.FieldKeyID: "G-GHOST", objects.FieldKeyKind: objects.KindGoal},
	}
	res := &storage.BulkResult{
		FailureCount: 5,
		Errors: []storage.BulkOperationError{
			{Index: 0, Error: errors.New("object already exists")},
			{Index: 1, Message: "duplicate id"},
			{Index: 2, Message: "already exists"},
			{Index: 99, Message: "already exists"},
			{Index: 0, Message: "validation failure"},
		},
	}
	retryBulkCreateErrorsWithForce(proc, retryObjs, res)
	if res.SuccessCount != 2 || res.FailureCount != 3 || len(res.Errors) != 4 {
		t.Fatalf("unexpected retry result: success=%d fail=%d errs=%d", res.SuccessCount, res.FailureCount, len(res.Errors))
	}
}

func TestWave2ObjectGet_MilestoneRawFallbackDotPathAndStagedDrafts(t *testing.T) {
	// Milestone raw fallback via BulkGet (success, cap >50, error) + []any resolved
	bulkErr := false
	stub := &objectWave2StubStorage{
		bulkGetFn: func(_ context.Context, _ *storage.SecurityContext, ids []string) (*storage.BulkResult, error) {
			if bulkErr {
				return nil, errors.New("bulk get fail")
			}
			res := &storage.BulkResult{}
			for _, id := range ids {
				switch id {
				case "C-1":
					res.Results = append(res.Results, map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: "complete"})
				case "C-2":
					res.Results = append(res.Results, map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: "originated"})
				}
			}
			return res, nil
		},
	}
	cmd, _, proc := newWave2ProcessorWithStub(t, stub)

	ms := map[string]any{objects.FieldKeyKind: objects.KindMilestone, objects.FieldKeyCriteriaRefs: []any{"C-1", "C-2"}}
	applyMilestoneCriteriaOverlay(proc, ms)
	if ms["milestone_percent_complete_via_criteria_refs"] != 50.0 || ms["milestone_complete_via_criteria_refs"] != false {
		t.Fatalf("unexpected milestone raw fallback: %v", ms)
	}
	if got := extractStatusesFromRawRefs(proc, ms, []any{}); got != nil {
		t.Fatalf("expected nil for empty refs, got %v", got)
	}
	many := make([]any, 55)
	for i := range many {
		many[i] = "C-1"
	}
	if got := extractStatusesFromRawRefs(proc, ms, many); len(got) != 50 {
		t.Fatalf("expected capped 50 statuses, got %d", len(got))
	}
	bulkErr = true
	if got := extractStatusesFromRawRefs(proc, ms, []any{"C-1", "C-2"}); len(got) != 2 || got[0] != "" {
		t.Fatalf("expected empty statuses on BulkGet error, got %v", got)
	}

	// Dot-path & hybrid field projection
	nested := map[string]any{
		objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyID:   "G-1",
		"meta":               map[string]any{"note": "hello", "count": 7, "sub": map[string]any{"k": "v"}},
	}
	if got := resolveGetDotPathProjection(nested, "meta.note"); got["content"] != "hello" {
		t.Fatalf("dot string projection = %v", got)
	}
	if got := resolveGetDotPathProjection(nested, "meta.count"); got["value"] != 7 {
		t.Fatalf("dot scalar projection = %v", got)
	}
	if got := resolveGetDotPathProjection(nested, "meta.sub"); got["k"] != "v" {
		t.Fatalf("dot map projection = %v", got)
	}
	if got := resolveGetDotPathProjection(nested, "meta.note.deep"); got[objects.FieldKeyID] != "G-1" {
		t.Fatalf("dot non-map fallback = %v", got)
	}
	if got := resolveGetDotPathProjection(nested, "meta.missing"); got[objects.FieldKeyID] != "G-1" {
		t.Fatalf("dot missing fallback = %v", got)
	}
	if err := cmd.Flags().Set("fields", "meta.note"); err != nil {
		t.Fatalf("set fields: %v", err)
	}
	if proj, err := applyGetFieldProjection(cmd, nested); err != nil || proj["content"] != "hello" {
		t.Fatalf("applyGetFieldProjection dot = (%v, %v)", proj, err)
	}
}

func TestWave2ObjectGet_StagedDraftFallbackAndStripKindArg(t *testing.T) {
	if readStagedDraftCampaignFallback("", "CAMP-1") != nil {
		t.Fatal("empty root must return nil")
	}
	root := t.TempDir()
	if readStagedDraftCampaignFallback(root, "CAMP-1") != nil {
		t.Fatal("missing file must return nil")
	}
	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	stagedPath := filepath.Join(stateDir, "staged_drafts.json")
	if err := fileutil.WriteFile(stagedPath, []byte("{bad"), 0600); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if readStagedDraftCampaignFallback(root, "CAMP-1") != nil {
		t.Fatal("bad json must return nil")
	}
	if err := fileutil.WriteFile(stagedPath, []byte(`{"other":{}}`), 0600); err != nil {
		t.Fatalf("write no campaigns: %v", err)
	}
	if readStagedDraftCampaignFallback(root, "CAMP-1") != nil {
		t.Fatal("missing campaigns key must return nil")
	}
	if err := fileutil.WriteFile(stagedPath, []byte(`{"campaigns":{"CAMP-1":{"id":"CAMP-1","title":"Launch"}}}`), 0600); err != nil {
		t.Fatalf("write staged draft: %v", err)
	}
	got := readStagedDraftCampaignFallback(root, "CAMP-1")
	if got == nil || got["title"] != "Launch" {
		t.Fatalf("staged draft fallback = %v", got)
	}

	// stripOptionalGetKindArg branches
	if s := stripOptionalGetKindArg(root, "goal", []string{"goal", "G-1"}); len(s) != 2 {
		t.Fatalf("kindFlag set should keep args: %v", s)
	}
	if s := stripOptionalGetKindArg(root, "", []string{"G-1"}); len(s) != 1 {
		t.Fatalf("single arg should stay: %v", s)
	}
	if s := stripOptionalGetKindArg(root, "", []string{"goal", "G-1"}); len(s) != 1 || s[0] != "G-1" {
		t.Fatalf("leading kind should strip: %v", s)
	}
	if s := stripOptionalGetKindArg(root, "", []string{"G-1", "goal"}); len(s) != 1 || s[0] != "G-1" {
		t.Fatalf("trailing kind should strip: %v", s)
	}
	if s := stripOptionalGetKindArg(root, "", []string{"notakind", "G-1"}); len(s) != 2 {
		t.Fatalf("unknown leading token should stay: %v", s)
	}
}

func TestWave2ObjectDemoteDryRun_AndTerminalValidation(t *testing.T) {
	lcLoader := objects.GetGlobalLifecycleLoader()
	lc, err := lcLoader.LoadLifecycle(objects.KindGoal)
	if err != nil {
		t.Fatalf("load goal lifecycle: %v", err)
	}
	objs := map[string]map[string]any{
		"G-ACT":  {objects.FieldKeyID: "G-ACT", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "active", "title": "Goal Active", "description": "Valid description"},
		"G-COMP": {objects.FieldKeyID: "G-COMP", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "complete", "title": "Goal Complete", "description": "Valid description"},
		"G-BAD":  {objects.FieldKeyID: "G-BAD", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "nonexistent_status", "title": "Bad"},
		"G-ORIG": {objects.FieldKeyID: "G-ORIG", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "originated", "title": "Orig"},
	}
	stub := &objectWave2StubStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if o, ok := objs[id]; ok {
				return o, nil
			}
			return nil, storage.ErrObjectNotFound
		},
	}
	_, _, proc := newWave2ProcessorWithStub(t, stub)
	tc := newWave2DeepTransitionCtx(t)
	tc.args = []string{"G-MISSING", "G-BAD", "G-ORIG", "G-ACT", "G-COMP"}

	repAuto := buildDemoteDryRunReport(tc, proc, "", "")
	if repAuto.TotalObjects != 5 || repAuto.BlockedCount < 2 {
		t.Fatalf("unexpected auto demote report: %+v", repAuto)
	}
	repExplicit := buildDemoteDryRunReport(tc, proc, "active", "reopen for audit")
	if repExplicit.AlreadyAtTargetCount != 1 {
		t.Fatalf("expected G-ACT already_at_target=1, got %+v", repExplicit)
	}
	repNoReason := buildDemoteDryRunReport(tc, proc, "active", "")
	if repNoReason.BlockedCount == 0 {
		t.Fatalf("expected terminal demote without reason blocked: %+v", repNoReason)
	}
	repInvalid := buildDemoteDryRunReport(tc, proc, "bogus_status", "")
	if repInvalid.BlockedCount < 4 {
		t.Fatalf("expected bogus target blocked: %+v", repInvalid)
	}

	// Render text/JSON/YAML
	for _, fmtName := range []string{"json", "yaml", "table"} {
		cmd, out := newWave2OutputCmd(t, fmtName)
		if err := writeDemoteDryRunReport(cmd, repExplicit); err != nil || out.Len() == 0 {
			t.Fatalf("writeDemoteDryRunReport(%s): err=%v len=%d", fmtName, err, out.Len())
		}
	}

	// Direct terminal validation edge cases + formatInvalidDemoteTargetError
	if e := formatInvalidDemoteTargetError("G-1", "goal", "originated", "draft", nil); !strings.Contains(e.Error(), "no valid downward") {
		t.Fatalf("unexpected empty validTargets err: %v", e)
	}
	tComp := newWave2DeepLifecycleTarget("G-COMP", objects.KindGoal, "complete", lc, objs["G-COMP"])
	if _, err := validateAuditedTerminalDemote(tComp, "", ""); err == nil {
		t.Fatal("expected error for empty toStatus")
	}
	if _, err := validateAuditedTerminalDemote(tComp, "bogus", "why"); err == nil {
		t.Fatal("expected error for invalid toStatus")
	}
	if _, err := validateAuditedTerminalDemote(tComp, "active", "   "); err == nil {
		t.Fatal("expected error for blank reason")
	}
	if res, err := validateAuditedTerminalDemote(tComp, "active", "reopen"); err != nil || res != "active" {
		t.Fatalf("expected valid terminal demote, got (%q, %v)", res, err)
	}
}

func TestWave2ObjectCreate_ScenarioDefaultsRepairDraftAndHelpers(t *testing.T) {
	stub := &objectWave2StubStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			switch id {
			case "SCEN-OK":
				return map[string]any{
					"objects": map[string]any{
						"policies":  []any{map[string]any{"title": "From Scen", "existing": "ignored"}},
						"scenarios": []any{map[string]any{"title": "Scen Title"}},
					},
				}, nil
			case "SCEN-NOMAP":
				return map[string]any{"objects": "bad"}, nil
			case "SCEN-EMPTY":
				return map[string]any{"objects": map[string]any{"goals": []any{}}}, nil
			case "SCEN-BADITEM":
				return map[string]any{"objects": map[string]any{"goals": []any{"not-a-map"}}}, nil
			default:
				return nil, storage.ErrObjectNotFound
			}
		},
	}
	cmd, out, proc := newWave2ProcessorWithStub(t, stub)
	objData := map[string]any{"existing": "keep"}
	loadInteractiveScenarioDefaults(cmd, "policy", "SCEN-OK", objData, proc)
	if objData["title"] != "From Scen" || objData["existing"] != "keep" {
		t.Fatalf("unexpected policy scenario defaults: %v", objData)
	}
	scenData := map[string]any{}
	loadInteractiveScenarioDefaults(cmd, "scenario", "SCEN-OK", scenData, proc)
	if scenData["title"] != "Scen Title" {
		t.Fatalf("unexpected scenario defaults: %v", scenData)
	}
	for _, sid := range []string{"SCEN-MISSING", "SCEN-NOMAP", "SCEN-EMPTY", "SCEN-BADITEM"} {
		loadInteractiveScenarioDefaults(cmd, "goal", sid, map[string]any{}, proc)
	}
	editFile := filepath.Join(t.TempDir(), "edit.yaml")
	if args := buildInteractiveEditorShellArgs("", editFile); len(args) != 4 || !strings.HasPrefix(args[1], "vi ") {
		t.Fatalf("unexpected default editor args: %v", args)
	}
	if args := buildInteractiveEditorShellArgs("nano", editFile); !strings.HasPrefix(args[1], "nano ") {
		t.Fatalf("unexpected custom editor args: %v", args)
	}

	// handleKindSynonym + emitCreateRepairDraft (JSON + text)
	syn := map[string]any{objects.FieldKeyKind: objects.KindGoal}
	if err := ensureKindMatches(syn, objects.KindSynonym, proc); err != nil || syn[objects.FieldKeyTargetKind] != objects.KindGoal || syn[objects.FieldKeyKind] != objects.KindSynonym {
		t.Fatalf("ensureKindMatches synonym: err=%v syn=%v", err, syn)
	}
	if err := emitCreateRepairDraft(cmd, proc, map[string]any{"title": "T"}, objects.KindGoal, "G/1:2", errors.New("flush"), errors.New("read")); err == nil {
		t.Fatal("expected error from emitCreateRepairDraft")
	}
	txtCmd, txtOut := newWave2OutputCmd(t, "table")
	if err := emitCreateRepairDraft(txtCmd, proc, map[string]any{"title": "T"}, objects.KindGoal, "", nil, errors.New("read")); err == nil || txtOut.Len() == 0 {
		t.Fatalf("expected error & output from table emitCreateRepairDraft: out=%q", txtOut.String())
	}
	if out.Len() == 0 {
		t.Fatal("expected repair draft output")
	}
}

func TestWave2ObjectInspect_SuggestDSLPolicyLinesAndKindLists(t *testing.T) {
	stub := &objectWave2StubStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *wave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Kind == objects.KindGoal {
				return &storage.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyID: "G-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "active", "title": "Goal One", "priority": "high", "claimed_by": "agent-1"},
				}}, nil
			}
			return nil, errors.New("not initialized")
		},
	}
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	// renderSuggestDSLOutput (JSON + table)
	for _, structured := range []bool{true, false} {
		cmd, out := newWave2OutputCmd(t, "json")
		cmd.Flags().String("suggest-dsl", "status", "")
		if err := renderSuggestDSLOutput(cmd, objects.KindGoal, structured); err != nil || out.Len() == 0 {
			t.Fatalf("renderSuggestDSLOutput(structured=%v): err=%v len=%d", structured, err, out.Len())
		}
	}

	// buildPolicyStudioLines
	lines := buildPolicyStudioLines([]string{"id", "status"}, []RuleEvaluation{
		{RuleID: "R1", Description: "Pass Rule", Passed: true, Expression: "status != ''"},
		{RuleID: "R2", Description: "Fail Rule", Passed: false, Violations: 2, Expression: "priority == 'high'", OffendingIDs: []string{"G-1", "G-2"}},
	})
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Offenders: G-1, G-2") || !strings.Contains(joined, "(2 violations)") {
		t.Fatalf("unexpected policy studio lines:\n%s", joined)
	}

	// inspectAvailableKinds & inspectKindList (structured + table)
	for _, structured := range []bool{true, false} {
		cmd, out := newWave2OutputCmd(t, "json")
		if err := inspectAvailableKinds(cmd, stub, ctx, secCtx, storageCtx, structured); err != nil || out.Len() == 0 {
			t.Fatalf("inspectAvailableKinds(%v): err=%v len=%d", structured, err, out.Len())
		}
		kCmd, kOut := newWave2OutputCmd(t, "json")
		if err := inspectKindList(kCmd, objects.KindGoal, []string{"title"}, []string{"status=active"}, "updated_at", true, stub, ctx, secCtx, storageCtx, structured); err != nil || kOut.Len() == 0 {
			t.Fatalf("inspectKindList(%v): err=%v len=%d", structured, err, kOut.Len())
		}
	}

	// collectCSVFlagValues + getTerminalWidth
	csvCmd := &cobra.Command{Use: "csv"}
	csvCmd.Flags().String("s", "a, b", "")
	csvCmd.Flags().StringArray("a", []string{"c,d"}, "")
	csvCmd.Flags().StringSlice("sl", []string{"e", "f"}, "")
	if len(collectCSVFlagValues(csvCmd, "s")) != 2 || len(collectCSVFlagValues(csvCmd, "a")) != 2 || len(collectCSVFlagValues(csvCmd, "sl")) != 2 {
		t.Fatal("unexpected collectCSVFlagValues")
	}
	if w := getTerminalWidth(); w <= 0 {
		t.Fatalf("expected positive terminal width, got %d", w)
	}
}

func TestWave2ObjectPromote_RecoverUndefinedCueAndGuards(t *testing.T) {
	lc, err := objects.GetGlobalLifecycleLoader().LoadLifecycle(objects.KindGoal)
	if err != nil {
		t.Fatalf("load lifecycle: %v", err)
	}
	var updatedStatus string
	stub := &objectWave2StubStorage{
		updateFn: func(_ context.Context, _ *storage.SecurityContext, _ string, updates map[string]any) error {
			updatedStatus, _ = updates[objects.FieldKeyStatus].(string)
			return nil
		},
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *wave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "B-1", objects.FieldKeyPriorityPlanRef: "PLAN-1", objects.FieldKeyStatus: "complete"},
				{objects.FieldKeyID: "B-2", objects.FieldKeyPriorityPlanRef: "PLAN-1", objects.FieldKeyStatus: ""},
				{objects.FieldKeyID: "B-3", objects.FieldKeyPriorityPlanRef: "OTHER", objects.FieldKeyStatus: "active"},
			}}, nil
		},
	}
	cmd, out, proc := newWave2ProcessorWithStub(t, stub)
	tc := newWave2DeepTransitionCtx(t)

	// recoverUndefinedPromoteStatus (success + failure)
	targetOK := newWave2DeepLifecycleTarget("G-REC", objects.KindGoal, "legacy_bad", lc, map[string]any{
		objects.FieldKeyID:     "G-REC",
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyStatus: "legacy_bad",
		"title":                "Recoverable Goal",
		"description":          "Long enough goal description",
	})
	if err := recoverUndefinedPromoteStatus(cmd, proc, tc, targetOK); err != nil || updatedStatus == "" {
		t.Fatalf("recoverUndefinedPromoteStatus ok: err=%v status=%q", err, updatedStatus)
	}
	// stampProvisionalMembraneTimestamps (unstamped with custom secCtx, nil secCtx, already stamped)
	m1 := map[string]any{}
	stampProvisionalMembraneTimestamps(m1, &pkgctx.SecurityContext{AccountID: "ACC-TEST"})
	if m1[objects.FieldKeyCreatedAt] == nil || m1[objects.FieldKeyCreatedBy] == nil {
		t.Fatalf("expected timestamps stamped: %v", m1)
	}
	m2 := map[string]any{objects.FieldKeyCreatedAt: "2026-01-01T00:00:00Z"}
	stampProvisionalMembraneTimestamps(m2, nil)
	if m2[objects.FieldKeyCreatedAt] != "2026-01-01T00:00:00Z" {
		t.Fatal("already stamped object must not be overwritten")
	}

	// priorityPlanPromotePackagingCue + emitPromoteCue + validatePromoteReadbackStatus + checkPromoteExplicitTargetDirection
	if cue := priorityPlanPromotePackagingCue(context.Background(), stub, pkgctx.NewSystemSecurityContext(), "PLAN-1", map[string]any{"title": "My Plan"}, "in_progress"); cue != "" {
		t.Logf("packaging cue: %s", cue)
	}
	RegisterPromoteCueHook("wave2_test_kind", func(_ context.Context, _ storage.ObjectStorageProvider, _ *pkgctx.SecurityContext, id string, _ map[string]any, st string) string {
		return "CUE:" + id + ":" + st
	})
	t.Cleanup(func() { delete(promoteCueHooks, "wave2_test_kind") })
	emitPromoteCue(cmd, context.Background(), stub, pkgctx.NewSystemSecurityContext(), "wave2_test_kind", "W-1", nil, "active")
	if !strings.Contains(out.String(), "CUE:W-1:active") {
		t.Fatalf("expected cue output, got %q", out.String())
	}
	if err := validatePromoteReadbackStatus("G-1", "active", "complete", "active"); err == nil {
		t.Fatal("expected error for unchanged readback")
	}
	if err := checkPromoteExplicitTargetDirection("G-1", objects.KindGoal, lc, "complete", 100, "active"); err == nil || !strings.Contains(err.Error(), "demote") {
		t.Fatalf("expected terminal demote hint, got %v", err)
	}
}

func TestWave2ObjectCountUpdateMoveKindAndWave2Helpers(t *testing.T) {
	stub := &objectWave2MoveStub{
		objectWave2StubStorage: objectWave2StubStorage{
			countFn: func(_ context.Context, _ *storage.SecurityContext, filter storage.ListFilter) (int, error) {
				if filter.Kind == "err_kind" {
					return 0, errors.New("count fail")
				}
				if filter.Kind == objects.KindGoal {
					return 3, nil
				}
				return 0, nil
			},
			listFn: func(_ context.Context, _ *storage.SecurityContext, _ *wave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
				if filter.Kind == objects.KindPriorityPlan {
					return &storage.QueryResult{Objects: []map[string]any{
						{objects.FieldKeyBacklogItemRefs: []any{"BLI-DONE", "BLI-FIRST", "BLI-SECOND"}},
					}}, nil
				}
				if filter.Kind == "list_err" {
					return nil, errors.New("list fail")
				}
				if filter.Kind == "with_meta" {
					return &storage.QueryResult{Meta: map[string]any{"total_count": 9}}, nil
				}
				return &storage.QueryResult{Objects: []map[string]any{{"id": "1"}, {"id": "2"}}}, nil
			},
			readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
				switch id {
				case "BLI-DONE":
					return map[string]any{objects.FieldKeyStatus: "complete"}, nil
				case "BLI-FIRST":
					return map[string]any{objects.FieldKeyStatus: "active"}, nil
				case "G-MOV":
					return map[string]any{objects.FieldKeyID: id, objects.FieldKeyKind: objects.KindGoal}, nil
				default:
					return nil, storage.ErrObjectNotFound
				}
			},
		},
	}
	cmd, out, proc := newWave2ProcessorWithStub(t, &stub.objectWave2StubStorage)
	scope := NamespaceQueryScope{Mode: namespaceScopeModeDefault}
	if err := countMultipleKinds(cmd, proc, []string{objects.KindGoal, "zero_kind", "err_kind"}, nil, false, scope); err != nil || !strings.Contains(out.String(), "goal") {
		t.Fatalf("countMultipleKinds: err=%v out=%q", err, out.String())
	}
	if n, err := countSingleKind(proc, "with_meta", nil, true); err != nil || n != 9 {
		t.Fatalf("countSingleKind meta = (%d, %v)", n, err)
	}
	if n, err := countSingleKind(proc, objects.KindGoal, nil, true); err != nil || n != 2 {
		t.Fatalf("countSingleKind len = (%d, %v)", n, err)
	}
	if _, err := countSingleKind(proc, "list_err", nil, true); err == nil {
		t.Fatal("expected list error")
	}
}

func TestWave2ObjectUpdateKindAndWave2Helpers(t *testing.T) {
	stub := &objectWave2MoveStub{
		objectWave2StubStorage: objectWave2StubStorage{
			listFn: func(_ context.Context, _ *storage.SecurityContext, _ *wave2StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
				if filter.Kind == objects.KindPriorityPlan {
					return &storage.QueryResult{Objects: []map[string]any{
						{objects.FieldKeyBacklogItemRefs: []any{"BLI-DONE", "BLI-FIRST", "BLI-SECOND"}},
					}}, nil
				}
				return &storage.QueryResult{}, nil
			},
			readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
				switch id {
				case "BLI-DONE":
					return map[string]any{objects.FieldKeyStatus: "complete"}, nil
				case "BLI-FIRST":
					return map[string]any{objects.FieldKeyStatus: "active"}, nil
				default:
					return nil, storage.ErrObjectNotFound
				}
			},
		},
	}
	cmd, _, proc := newWave2ProcessorWithStub(t, &stub.objectWave2StubStorage)
	if err := enforcePriorityOrder(context.Background(), pkgctx.NewSystemSecurityContext(), stub, "BLI-SECOND"); err == nil || !strings.Contains(err.Error(), "priority order violation") {
		t.Fatalf("expected priority order violation, got %v", err)
	}
	if err := enforcePriorityOrder(context.Background(), pkgctx.NewSystemSecurityContext(), stub, "BLI-FIRST"); err != nil {
		t.Fatalf("expected BLI-FIRST allowed, got %v", err)
	}
	if err := finalizeSingleObjectUpdate(cmd, proc, "G-MISSING", map[string]any{objects.FieldKeyKind: objects.KindGoal}, map[string]any{"title": "Updated"}); err != nil {
		t.Fatalf("finalizeSingleObjectUpdate json: %v", err)
	}
	if _, err := applySingleUpdateWriteACL(cmd, proc, "G-1", nil, map[string]any{}, false, false); err == nil {
		t.Fatal("expected no updates error")
	}

	// RegisterDynamicKindCommands (without & with "object" arg) + wave2 helpers
	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = []string{"zqk", "help"}
	objCmd := &cobra.Command{Use: "object"}
	objCmd.AddGroup(&cobra.Group{ID: objectHelpGroupKinds, Title: "Kinds"})
	RegisterDynamicKindCommands(objCmd)
	os.Args = []string{"zqk", "object", "goal", "fields"}
	RegisterDynamicKindCommands(objCmd)

	var wb bytes.Buffer
	wave2WriteString(&wb, "ok")
	wave2Fprintf(&wb, ":%d", 1)
	wave2LogBestEffortErr(errors.New("logged"))
	wave2LogBestEffortErr(nil)
	if wb.String() != "ok:1" {
		t.Fatalf("unexpected wave2 buffer: %q", wb.String())
	}
	arrCmd := &cobra.Command{Use: "arr"}
	arrCmd.Flags().StringArray("items", []string{"x", "y"}, "")
	if got := wave2OptionalStringArrayFlag(arrCmd, "items"); len(got) != 2 {
		t.Fatalf("wave2OptionalStringArrayFlag = %v", got)
	}
}
