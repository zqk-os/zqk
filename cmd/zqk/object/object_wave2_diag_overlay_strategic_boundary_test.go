package object

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objectget"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestWave2ObjectPromoteFullPathDiag_BFSNeighborsAndFormatting(t *testing.T) {
	lc := &objects.Lifecycle{
		Statuses: []objects.Status{
			{Value: "draft"},
			{Value: "proposed"},
			{Value: "active"},
			{Value: "completed", Terminal: true, WorkDone: true, Satisfied: true},
			{Value: "archived", Terminal: true, Archive: true},
			{Value: "cancelled", Terminal: true},
		},
		Transitions: []objects.Transition{
			{From: "draft", To: "draft"},
			{From: "draft", To: "proposed"},
			{From: "draft", To: "cancelled"},
			{From: "proposed", To: "active"},
			{From: "proposed", To: "draft"},
			{From: "active", To: "completed"},
			{From: "completed", To: "archived"},
		},
		PercentComplete: objects.PercentCompleteConfig{
			DefaultByStatus: map[string]any{"draft": 0, "proposed": 25, "active": 50, "completed": 100, "archived": 100, "cancelled": 0},
		},
	}

	if got := shortestForwardPromotePath(nil, "draft", "active", 5); got != nil {
		t.Fatalf("expected nil for nil lifecycle, got %v", got)
	}
	if got := shortestForwardPromotePath(lc, "draft", "draft", 5); got != nil {
		t.Fatalf("expected nil for identical endpoints, got %v", got)
	}
	if got := shortestForwardPromotePath(lc, "draft", "completed", 1); got != nil {
		t.Fatalf("expected nil when maxHops too small, got %v", got)
	}
	path := shortestForwardPromotePath(lc, "draft", "completed", 6)
	if strings.Join(path, "->") != "draft->proposed->active->completed" {
		t.Fatalf("unexpected shortest path: %v", path)
	}
	archPath := shortestForwardPromotePath(lc, "draft", "archived", 6)
	if len(archPath) < 2 || archPath[len(archPath)-1] != "archived" {
		t.Fatalf("expected explicit archive target path, got %v", archPath)
	}

	// Fallback when Transitions is empty uses Statuses
	noTransLC := &objects.Lifecycle{
		Statuses: []objects.Status{{Value: "draft"}, {Value: "active"}, {Value: ""}},
	}
	if cands := rawPromoteNeighborCandidates(noTransLC, "draft"); len(cands) != 2 {
		t.Fatalf("expected 2 fallback candidates, got %v", cands)
	}
	if cands := rawPromoteNeighborCandidates(lc, "unknown"); len(cands) != 0 {
		t.Fatalf("expected empty candidates for unknown status with explicit transitions, got %v", cands)
	}
}

func TestWave2ObjectPromoteFullPathDiag_RemainingFailuresAndProbes(t *testing.T) {
	path := []string{"draft", "proposed", "active", "completed"}
	// collectRemainingPathFailures + appendRemainingPathFailures
	rejections := map[string]string{"proposed": "missing desc", "blank": "   "}
	if !hasStatusRejection(rejections, "PROPOSED") || hasStatusRejection(rejections, "active") {
		t.Fatal("unexpected hasStatusRejection behavior")
	}
	if got := collectRemainingPathFailures([]string{"a", "b"}, rejections, nil); got != nil {
		t.Fatalf("expected nil for short path/nil validator, got %v", got)
	}
	fails := collectRemainingPathFailures(path, rejections, func(prev, next string) (string, bool) {
		if next == "active" {
			return "missing desc", true // deduped against seeded rejection
		}
		return "needs auditor signoff", true
	})
	if len(fails) != 1 || fails[0].Status != "completed" {
		t.Fatalf("unexpected remaining path failures: %+v", fails)
	}
	var sb strings.Builder
	appendRemainingPathFailures(&sb, promoteStuckDiag{})
	appendRemainingPathFailures(&sb, promoteStuckDiag{TargetStatus: "completed", TargetPath: path, RemainingPathFailures: fails})
	appendRemainingPathFailures(&sb, promoteStuckDiag{TargetStatus: "completed", RemainingPathFailures: fails})
	if !strings.Contains(sb.String(), "needs auditor signoff") {
		t.Fatalf("expected formatted failure output, got %q", sb.String())
	}
	if p, f := probeRemainingPathBlockers(nil, nil, nil, "active", nil); p != nil || f != nil {
		t.Fatal("expected nil from probeRemainingPathBlockers on nil inputs")
	}
	if f := probeRemainingPathBlockersDryRun(context.Background(), nil, nil, nil, nil, "draft", "active", nil, nil); f != nil {
		t.Fatal("expected nil from probeRemainingPathBlockersDryRun on nil inputs")
	}
}

func TestWave2ObjectReferenceOverlay_RecursiveCapsAndErrors(t *testing.T) {
	if extractReferenceIDs("") != nil || extractReferenceIDs(123) != nil {
		t.Fatal("expected nil for empty/non-ref values")
	}
	if got := extractReferenceIDs([]string{"A"}); len(got) != 1 || got[0] != "A" {
		t.Fatalf("unexpected []string extract: %v", got)
	}
	if got := extractReferenceIDs([]any{"A", "", 42, "B"}); len(got) != 2 {
		t.Fatalf("unexpected []any extract: %v", got)
	}

	stub := &objectWave2StubStorage{
		bulkGetFn: func(_ context.Context, _ *storage.SecurityContext, ids []string) (*storage.BulkResult, error) {
			res := make([]map[string]any, 0, len(ids))
			for _, id := range ids {
				switch id {
				case "GOAL-1":
					res = append(res, map[string]any{
						objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal,
						objects.FieldKeyTitle: "Goal 1", objects.FieldKeyStatus: "active",
						"parent_ref": "MIS-1", "ignored_field": "x",
					})
				case "MIS-1":
					res = append(res, map[string]any{
						objects.FieldKeyID: "MIS-1", objects.FieldKeyKind: objects.KindMission,
						objects.FieldKeyTitle: "Mission 1", objects.FieldKeyStatus: "active",
					})
				case "NOID":
					res = append(res, map[string]any{objects.FieldKeyTitle: "missing id"})
				}
			}
			return &storage.BulkResult{Results: res}, nil
		},
	}
	_, _, proc := newWave2ProcessorWithStub(t, stub)

	// Disabled no-op
	disabledObj := map[string]any{"goal_ref": "GOAL-1"}
	applyReferenceResolverOverlay(proc, disabledObj, objectget.ReferenceResolverOverlayConfig{Disabled: true})
	if disabledObj["reference_resolver_overlay_applied"] != nil {
		t.Fatal("expected disabled overlay to be no-op")
	}

	// Recursive resolution with depth=2 + missing ref + NOID
	obj := map[string]any{"goal_refs": []any{"GOAL-1", "MISSING", "NOID"}, "other_ref": "GOAL-1"}
	applyReferenceResolverOverlay(proc, obj, objectget.ReferenceResolverOverlayConfig{
		MaxDepth: 2, MaxTotalUniqueIDs: 10, MaxTotalResolvedEntry: 10,
	})
	if obj["reference_resolver_overlay_applied"] != true || obj["resolved_goal_refs"] == nil {
		t.Fatalf("expected overlay applied, got %v", obj)
	}

	// Caps: ResolveFieldKeys filter, MaxTotalUniqueIDs=1, MaxTotalResolvedEntry=1, >100 unique IDs
	many := make([]string, 105)
	for i := range many {
		many[i] = fmt.Sprintf("GOAL-%d", i)
	}
	cappedObj := map[string]any{"goal_refs": many, "skip_ref": "GOAL-1"}
	applyReferenceResolverOverlay(proc, cappedObj, objectget.ReferenceResolverOverlayConfig{
		MaxDepth: 1, MaxTotalUniqueIDs: 1, MaxTotalResolvedEntry: 1, ResolveFieldKeys: []string{"goal_refs"},
	})
	if cappedObj["reference_resolver_overlay_capped"] != true || cappedObj["resolved_skip_ref"] != nil {
		t.Fatalf("expected capped filtered overlay, got %v", cappedObj)
	}

	// BulkGet error path is best-effort
	stub.bulkGetFn = func(context.Context, *storage.SecurityContext, []string) (*storage.BulkResult, error) {
		return nil, errors.New("bulkget failed")
	}
	errObj := map[string]any{"goal_ref": "GOAL-ERR"}
	applyReferenceResolverOverlay(proc, errObj, objectget.ReferenceResolverOverlayConfig{MaxDepth: 1})
	if errObj["reference_resolver_overlay_error"] == nil {
		t.Fatalf("expected overlay error field on BulkGet failure, got %v", errObj)
	}
}

func TestWave2ObjectRefCrossPlaneHint_AllBranches(t *testing.T) {
	if missingDraftRequiredFields("", map[string]any{}) != nil || missingDraftRequiredFields(objects.KindGoal, nil) != nil {
		t.Fatal("expected nil missing fields for empty kind/nil obj")
	}
	if !isSystemManagedRequiredField(objects.FieldKeyID) || isSystemManagedRequiredField(objects.FieldKeyDescription) {
		t.Fatal("unexpected isSystemManagedRequiredField")
	}
	if hasMachineSpecDefault(map[string]any{}) || hasMachineSpecDefault(map[string]any{"default": "TBD"}) || !hasMachineSpecDefault(map[string]any{"default": "medium"}) {
		t.Fatal("unexpected hasMachineSpecDefault")
	}

	// Spec-driven missing fields
	spec := &objects.Spec{
		ResolvedFields: map[string]any{
			objects.FieldKeyID:          map[string]any{"validation": map[string]any{"required": true}},
			"bad_shape":                 "not-a-map",
			"no_rules":                  map[string]any{"type": "string"},
			"has_default":               map[string]any{"default": "high", "validation": map[string]any{"required": true}},
			objects.FieldKeyDescription: map[string]any{"validation": map[string]any{"required": true}},
		},
	}
	if m := missingRequiredFieldsFromSpec(spec, map[string]any{}); len(m) != 1 || m[0] != objects.FieldKeyDescription {
		t.Fatalf("unexpected spec missing fields: %v", m)
	}

	// Fallback missing fields for all kind groups + unknown
	if m := missingRequiredFieldsFallback(objects.KindQuestion, map[string]any{}); len(m) != 2 {
		t.Fatalf("expected 2 missing question fields, got %v", m)
	}
	if m := missingRequiredFieldsFallback(objects.KindTechnicalDebt, map[string]any{}); len(m) != 4 {
		t.Fatalf("expected 4 missing technical_debt fields, got %v", m)
	}
	if m := missingRequiredFieldsFallback(objects.KindGoal, map[string]any{}); len(m) != 1 {
		t.Fatalf("expected 1 missing goal field, got %v", m)
	}
	if m := missingRequiredFieldsFallback("custom_unknown", map[string]any{}); m != nil {
		t.Fatalf("expected nil for unknown kind, got %v", m)
	}

	// Placeholders, update cmd, and formatCrossPlaneRefError (missing vs ready)
	fields := []string{objects.FieldKeyDescription, objects.FieldKeyQuestionText, objects.FieldKeyDebtType, objects.FieldKeyImpactAssessment, objects.FieldKeyTargetResolutionDate, "other"}
	cmdStr := buildDraftRequiredFieldsUpdateCmd("QUE-1", fields)
	if !strings.Contains(cmdStr, crossPlanePlaceholderTargetDate) || !strings.Contains(cmdStr, crossPlanePlaceholderDefault) {
		t.Fatalf("unexpected update cmd: %q", cmdStr)
	}
	if err := formatCrossPlaneRefError("GOAL-1", objects.KindGoal, "QUE-1", objects.KindQuestion, map[string]any{}); err == nil || !strings.Contains(err.Error(), "missing required field") {
		t.Fatalf("expected missing required fields error, got %v", err)
	}
	readyErr := formatCrossPlaneRefError("GOAL-1", objects.KindGoal, "UNK-1", "unknown_kind", map[string]any{})
	if readyErr == nil || !strings.Contains(readyErr.Error(), "Promote UNK-1 to CAS first") {
		t.Fatalf("expected ready promote hint error, got %v", readyErr)
	}
}

func TestWave2ObjectStrategicActivation_HelpersAndCascade(t *testing.T) {
	ctx := context.Background()
	stub := &objectWave2StubStorage{
		listFn: func(_ context.Context, _ *storage.SecurityContext, _ *storage.StorageContext, f storage.ListFilter) (*storage.QueryResult, error) {
			if f.Kind == "err_kind" {
				return nil, errors.New("list boom")
			}
			if f.Kind == "nil_kind" {
				return nil, nil
			}
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "VIS-1", objects.FieldKeyStatus: "active"}}}, nil
		},
	}
	_, _, proc := newWave2ProcessorWithStub(t, stub)
	secCtx := proc.SecurityContext()

	if _, err := listStrategicByKind(ctx, secCtx, stub, "err_kind"); err == nil {
		t.Fatal("expected list error")
	}
	if objs, err := listStrategicByKind(ctx, secCtx, stub, "nil_kind"); err != nil || objs != nil {
		t.Fatalf("expected nil list result, got %v %v", objs, err)
	}
	if objs, err := listStrategicByKind(ctx, secCtx, stub, objects.KindVision); err != nil || len(objs) != 1 {
		t.Fatalf("expected 1 vision, got %v %v", objs, err)
	}

	// stringRefList + linkedStrategicChildren + active vision conflict guard
	vision := map[string]any{objects.FieldKeyID: "VIS-1", objects.FieldKeyMissionRefs: []string{"MIS-1", " "}, objects.FieldKeyGoalRefs: []any{"GOAL-1", nil}}
	children := linkedStrategicChildren(vision,
		[]map[string]any{{objects.FieldKeyID: "MIS-1", objects.FieldKeyKind: objects.KindMission, objects.FieldKeyStatus: "draft"}},
		[]map[string]any{
			{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "active"},
			{objects.FieldKeyID: "GOAL-2", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "proposed", objects.FieldKeyVisionRef: "VIS-1"},
		},
	)
	if len(children) != 3 || stringRefList(vision, "missing") != nil || stringRefList(map[string]any{"x": 9}, "x") != nil {
		t.Fatalf("unexpected linked children: %v", children)
	}
	others := otherActiveVisions([]map[string]any{
		{objects.FieldKeyID: "VIS-1", objects.FieldKeyStatus: "active"},
		{objects.FieldKeyID: "VIS-2", objects.FieldKeyStatus: "active"},
	}, "VIS-1")
	if refuseVisionActivationWithoutSwitch("VIS-1", nil) != nil || refuseVisionActivationWithoutSwitch("VIS-1", others) == nil {
		t.Fatal("unexpected refuseVisionActivationWithoutSwitch result")
	}
}

func TestWave2ObjectStrategicActivation_ApplyCascadeAndLoad(t *testing.T) {
	ctx := context.Background()
	var failUpdate bool
	stub := &objectWave2StubStorage{
		updateFn: func(context.Context, *storage.SecurityContext, string, map[string]any) error {
			if failUpdate {
				return errors.New("update boom")
			}
			return nil
		},
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			switch id {
			case "VIS-1":
				return map[string]any{objects.FieldKeyID: "VIS-1", objects.FieldKeyKind: objects.KindVision, objects.FieldKeyStatus: "draft"}, nil
			case "BLI-1":
				return map[string]any{objects.FieldKeyID: "BLI-1", objects.FieldKeyKind: objects.KindBacklogItem}, nil
			default:
				return nil, storage.ErrObjectNotFound
			}
		},
	}
	_, _, proc := newWave2ProcessorWithStub(t, stub)
	secCtx := proc.SecurityContext()
	children := []map[string]any{
		{objects.FieldKeyID: "MIS-1", objects.FieldKeyKind: objects.KindMission, objects.FieldKeyStatus: "draft"},
		{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "active"},
		{objects.FieldKeyID: "GOAL-2", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "proposed"},
	}
	// applyStrategicStatus + cascadeStrategicStatus (activate, deactivate, error) + loadStrategicObject
	if m, err := applyStrategicStatus(ctx, secCtx, proc, "VIS-1", objects.KindVision, "active", "active", "r"); err != nil || m.Reason != "already_at_target" {
		t.Fatalf("unexpected noop mutation: %+v %v", m, err)
	}
	if muts, err := cascadeStrategicStatus(ctx, secCtx, proc, children, true, "act"); err != nil || len(muts) != 2 {
		t.Fatalf("expected 2 activated children, got %+v %v", muts, err)
	}
	if muts, err := cascadeStrategicStatus(ctx, secCtx, proc, children, false, "deact"); err != nil || len(muts) != 1 {
		t.Fatalf("expected 1 deactivated child, got %+v %v", muts, err)
	}
	failUpdate = true
	if _, err := cascadeStrategicStatus(ctx, secCtx, proc, children, true, "act"); err == nil {
		t.Fatal("expected update error from cascadeStrategicStatus")
	}
	if _, _, err := loadStrategicObject(proc, "BLI-1"); err == nil {
		t.Fatal("expected non-strategic kind rejection")
	}
	if _, _, err := loadStrategicObject(proc, "MISSING-1"); err == nil {
		t.Fatal("expected read error")
	}
	if id, obj, err := loadStrategicObject(proc, "VIS-1"); err != nil || id != "VIS-1" || obj == nil {
		t.Fatalf("expected VIS-1 loaded, got id=%q obj=%v err=%v", id, obj, err)
	}
}
