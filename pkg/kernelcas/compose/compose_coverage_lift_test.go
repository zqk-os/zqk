package compose

import (
	"context"
	"errors"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pipeline"
)

func TestCompositionKeyAndIntentsCoverage(t *testing.T) {
	key := CompositionKey{
		ObjectKind:   objects.KindBacklogItem,
		PipelineKind: KindUpdate,
		Intent:       IntentUpdateFields,
	}
	if got := key.Title(); got != "kernel.cas_object_update :: backlog_item" {
		t.Fatalf("unexpected Title: %q", got)
	}

	parsed, ok := ParseCompositionKey(key.String())
	if !ok || parsed != key {
		t.Fatalf("ParseCompositionKey roundtrip failed: ok=%v parsed=%+v", ok, parsed)
	}
	for _, bad := range []string{"", "a|b", "a|b|c|d", "|b|c", "a||c", "a|b|"} {
		if _, ok := ParseCompositionKey(bad); ok {
			t.Fatalf("expected ParseCompositionKey(%q) to fail", bad)
		}
	}

	for _, pk := range AllPipelineKinds() {
		if IntentsForPipelineKind(pk) == "" {
			t.Fatalf("expected non-empty intent for %q", pk)
		}
	}
	if got := IntentsForPipelineKind("unknown.kind"); got != "" {
		t.Fatalf("expected empty intent for unknown kind, got %q", got)
	}
}

func TestRegistryOperationsAndNilGuards(t *testing.T) {
	var nilReg *Registry
	nilReg.Put(&Definition{Key: CompositionKey{ObjectKind: "x", PipelineKind: KindCreate, Intent: IntentCreate}})
	if _, ok := nilReg.Get(CompositionKey{ObjectKind: "x", PipelineKind: KindCreate, Intent: IntentCreate}); ok {
		t.Fatal("expected nil registry Get to return false")
	}
	if nilReg.Len() != 0 || len(nilReg.All()) != 0 || nilReg.CoverageCount("x") != 0 {
		t.Fatal("expected nil registry Len/All/CoverageCount to be zero")
	}

	reg := NewRegistry()
	reg.Put(nil)
	if reg.Len() != 0 {
		t.Fatalf("expected Put(nil) to be ignored, got Len=%d", reg.Len())
	}

	d1 := &Definition{Key: CompositionKey{ObjectKind: "goal", PipelineKind: KindCreate, Intent: IntentCreate}}
	d2 := &Definition{Key: CompositionKey{ObjectKind: "goal", PipelineKind: KindUpdate, Intent: IntentUpdateFields}}
	d3 := &Definition{Key: CompositionKey{ObjectKind: "milestone", PipelineKind: KindCreate, Intent: IntentCreate}}
	reg.Put(d1)
	reg.Put(d2)
	reg.Put(d3)

	if reg.Len() != 3 {
		t.Fatalf("expected Len=3, got %d", reg.Len())
	}
	if all := reg.All(); len(all) != 3 {
		t.Fatalf("expected All() len 3, got %d", len(all))
	}
	if got := reg.CoverageCount("goal"); got != 2 {
		t.Fatalf("expected CoverageCount(goal)=2, got %d", got)
	}
	if got := reg.CoverageCount("missing"); got != 0 {
		t.Fatalf("expected CoverageCount(missing)=0, got %d", got)
	}
}

func TestDecideAndApplyDecideRuleBranches(t *testing.T) {
	ctx := context.Background()

	// Unwarmed empty registry allows non-critical / missing definitions (both with and without reason).
	emptyReg := NewRegistry()
	out := Decide(ctx, emptyReg, KindUpdate, MutationInput{Kind: "custom_noncritical_kind", Intent: IntentUpdateFields})
	if out.Plan != PlanCasSync || !out.LifecycleOK {
		t.Fatalf("expected PlanCasSync for unwarmed empty registry, got %+v", out)
	}
	outReason := Decide(ctx, emptyReg, KindUpdate, MutationInput{Kind: "custom_noncritical_kind", Intent: IntentUpdateFields, Reason: "urgent-fix"})
	if outReason.Plan != PlanBreakGlass || outReason.BreakGlass != "urgent-fix" {
		t.Fatalf("expected PlanBreakGlass with reason on missing def, got %+v", outReason)
	}

	// Warm non-empty registry fails closed for critical kinds missing a definition.
	warmReg := NewRegistry()
	warmReg.Put(&Definition{Key: CompositionKey{ObjectKind: "other", PipelineKind: KindCreate, Intent: IntentCreate}})
	refusedMissing := Decide(ctx, warmReg, "kernel.unregistered_pipeline", MutationInput{Kind: objects.KindBacklogItem, Intent: "UnknownIntent"})
	if refusedMissing.Plan != PlanRefuse || !strings.Contains(refusedMissing.RefuseReason, "fail closed") {
		t.Fatalf("expected fail-closed refuse for missing critical def, got %+v", refusedMissing)
	}

	// Explicit DECIDE rules: erase critical (refuse, AllowCoreObjectDelete, elevated, reason), erase non-critical,
	// reconcile index, blob gc, break glass, allow cas sync, lifecycle preconditions, unknown op.
	reg := NewRegistry()
	putRules := func(kind, pk, intent string, rules ...Rule) {
		reg.Put(&Definition{
			Key: CompositionKey{ObjectKind: kind, PipelineKind: pk, Intent: intent},
			Stages: []Stage{
				{Name: pipeline.StageIngest, Role: "fixed"},
				{Name: pipeline.StageDecide, Role: "composed", Rules: rules},
			},
		})
	}

	putRules(objects.KindBacklogItem, KindErase, IntentEraseLogical, Rule{ID: "e", Op: OpEraseCriticalPolicy})
	putRules("noncritical_note", KindErase, IntentEraseLogical, Rule{ID: "e", Op: OpEraseCriticalPolicy})
	putRules("noncritical_note", KindReconcileIndex, IntentReconcileIndex, Rule{ID: "r", Op: OpReconcileIndexOnly})
	putRules("noncritical_note", KindBlobGC, IntentGcBlob, Rule{ID: "g", Op: OpBlobGC})
	putRules("noncritical_note", KindUpdate, IntentUpdateFields,
		Rule{ID: "bg", Op: OpBreakGlassIfReason},
		Rule{ID: "cs", Op: OpAllowCasSync},
		Rule{ID: "lc", Op: OpLifecyclePreconditions},
		Rule{ID: "noop", Op: "unknown_op"},
	)

	// Critical erase without reason or privilege -> refuse
	o := Decide(ctx, reg, KindErase, MutationInput{Kind: objects.KindBacklogItem, Intent: IntentEraseLogical})
	if o.Plan != PlanRefuse || o.ErasePolicy != ErasePolicyRefuse {
		t.Fatalf("expected refuse on critical erase without reason, got %+v", o)
	}
	// Critical erase with AllowCoreObjectDelete -> break_glass
	ctxAllow := pkgctx.WithAllowCoreObjectDelete(ctx)
	o = Decide(ctxAllow, reg, KindErase, MutationInput{Kind: objects.KindBacklogItem, Intent: IntentEraseLogical})
	if o.Plan != PlanBreakGlass || o.BreakGlass != "AllowCoreObjectDelete" || !o.UnlinkPlanned {
		t.Fatalf("expected AllowCoreObjectDelete break_glass, got %+v", o)
	}
	// Critical erase with elevated delete privilege -> break_glass
	ctxElev := pkgctx.WithSecurityContext(ctx, &pkgctx.SecurityContext{Permissions: []string{"delete:core"}})
	o = Decide(ctxElev, reg, KindErase, MutationInput{Kind: objects.KindBacklogItem, Intent: IntentEraseLogical})
	if o.Plan != PlanBreakGlass || o.BreakGlass != "elevated_delete_privilege" {
		t.Fatalf("expected elevated_delete_privilege break_glass, got %+v", o)
	}
	// Critical erase with explicit reason -> reason wins
	o = Decide(ctxElev, reg, KindErase, MutationInput{Kind: objects.KindBacklogItem, Intent: IntentEraseLogical, Reason: "cleanup-ticket-42"})
	if o.Plan != PlanBreakGlass || o.BreakGlass != "cleanup-ticket-42" {
		t.Fatalf("expected explicit reason break_glass, got %+v", o)
	}
	// Non-critical erase -> PlanEraseUnlink
	o = Decide(ctx, reg, KindErase, MutationInput{Kind: "noncritical_note", Intent: IntentEraseLogical})
	if o.Plan != PlanEraseUnlink || o.ErasePolicy != ErasePolicyAllow || !o.UnlinkPlanned {
		t.Fatalf("expected PlanEraseUnlink for non-critical erase, got %+v", o)
	}
	// Reconcile index -> PlanReindexOnly
	o = Decide(ctx, reg, KindReconcileIndex, MutationInput{Kind: "noncritical_note", Intent: IntentReconcileIndex})
	if o.Plan != PlanReindexOnly || o.ErasePolicy != ErasePolicyRefuse {
		t.Fatalf("expected PlanReindexOnly, got %+v", o)
	}
	// Blob GC -> PlanBlobGC
	o = Decide(ctx, reg, KindBlobGC, MutationInput{Kind: "noncritical_note", Intent: IntentGcBlob})
	if o.Plan != PlanBlobGC {
		t.Fatalf("expected PlanBlobGC, got %+v", o)
	}
	// Update with and without reason
	o = Decide(ctx, reg, KindUpdate, MutationInput{Kind: "noncritical_note", Intent: IntentUpdateFields})
	if o.Plan != PlanCasSync {
		t.Fatalf("expected PlanCasSync, got %+v", o)
	}
	o = Decide(ctx, reg, KindUpdate, MutationInput{Kind: "noncritical_note", Intent: IntentUpdateFields, Reason: "emergency"})
	if o.Plan != PlanBreakGlass || o.BreakGlass != "emergency" {
		t.Fatalf("expected PlanBreakGlass, got %+v", o)
	}
	// Nil registry falls back to Default()
	_ = Decide(ctx, nil, KindUpdate, MutationInput{Kind: "noncritical_note", Intent: IntentUpdateFields})
}

func TestEvalPredicateDSLAndHelpersCoverage(t *testing.T) {
	ctx := context.Background()

	// Empty expression & fallback "predicate" key & status mismatch & invalid syntax
	if errs := evalPredicateDSL(ctx, "backlog_item", map[string]any{}, nil, map[string]any{}); len(errs) != 0 {
		t.Fatalf("expected no errs for empty expr, got %+v", errs)
	}
	if errs := evalPredicateDSL(ctx, "backlog_item", map[string]any{"status": "exploring"}, nil, map[string]any{
		"predicate": "field_nonempty:title",
		"statuses":  []string{"planned"},
	}); len(errs) != 0 {
		t.Fatalf("expected status mismatch to skip predicate, got %+v", errs)
	}
	if errs := evalPredicateDSL(ctx, "backlog_item", map[string]any{"status": "planned"}, nil, map[string]any{
		"expression": "(((invalid syntax",
	}); len(errs) != 0 {
		t.Fatalf("expected invalid syntax to fail-open nil, got %+v", errs)
	}

	// field_nonempty with colon prefix, nil, whitespace, empty slice, populated
	if ve := evalPredFieldNonEmpty(map[string]any{}, "obj:title", ""); ve == nil {
		t.Fatal("expected error for missing field")
	}
	if ve := evalPredFieldNonEmpty(map[string]any{"title": "   "}, "title", "custom"); ve == nil || ve.Message != "custom" {
		t.Fatalf("expected custom error for whitespace string, got %+v", ve)
	}
	if ve := evalPredFieldNonEmpty(map[string]any{"tags": []string{}}, "tags", ""); ve == nil {
		t.Fatal("expected error for empty slice")
	}
	if ve := evalPredFieldNonEmpty(map[string]any{"tags": []string{"a"}}, "tags", ""); ve != nil {
		t.Fatalf("expected nil for populated slice, got %+v", ve)
	}

	// field_cleared with non-empty string, slice, map, and cleared values
	if ve := evalPredFieldCleared(map[string]any{"note": "hello"}, "obj:note", ""); ve == nil {
		t.Fatal("expected error for non-empty string in field_cleared")
	}
	if ve := evalPredFieldCleared(map[string]any{"tags": []string{"x"}}, "tags", "must clear"); ve == nil || ve.Message != "must clear" {
		t.Fatalf("expected error for non-empty slice in field_cleared, got %+v", ve)
	}
	if ve := evalPredFieldCleared(map[string]any{"meta": map[string]any{"k": "v"}}, "meta", ""); ve == nil {
		t.Fatal("expected error for non-empty map in field_cleared")
	}
	if ve := evalPredFieldCleared(map[string]any{"note": "   "}, "note", ""); ve != nil {
		t.Fatalf("expected nil for cleared whitespace string, got %+v", ve)
	}

	// shovel_ready via evalPredicateDSL and direct helper
	if ve := evalPredShovelReady(map[string]any{"id": "BLI-1"}, ""); ve == nil || ve.Field != FieldCRIShovelReady {
		t.Fatalf("expected shovel_ready error for incomplete object, got %+v", ve)
	}
	if ve := evalPredShovelReady(map[string]any{"id": "BLI-1"}, "override shovel"); ve == nil || ve.Message != "override shovel" {
		t.Fatalf("expected override message, got %+v", ve)
	}
	if errs := evalPredicateDSL(ctx, "backlog_item", map[string]any{"status": "in_progress"}, nil, map[string]any{
		"expression": "shovel_ready",
		"statuses":   []string{"in_progress"},
	}); len(errs) == 0 {
		t.Fatal("expected shovel_ready DSL error")
	}

	// field_matches: no colon, missing field, invalid regex, non-matching, matching, and via DSL
	if ve := evalPredFieldMatches(map[string]any{"code": "abc"}, "nocolon", ""); ve != nil {
		t.Fatalf("expected nil for missing colon arg, got %+v", ve)
	}
	if ve := evalPredFieldMatches(map[string]any{}, "code:^[A-Z]+$", ""); ve == nil {
		t.Fatal("expected error for missing field in field_matches")
	}
	if ve := evalPredFieldMatches(map[string]any{"code": "abc"}, "code:[invalid", ""); ve == nil {
		t.Fatal("expected error for invalid regex in field_matches")
	}
	if ve := evalPredFieldMatches(map[string]any{"code": "abc"}, "code:^[0-9]+$", "digits only"); ve == nil || ve.Message != "digits only" {
		t.Fatalf("expected custom error for non-matching regex, got %+v", ve)
	}
	if ve := evalPredFieldMatches(map[string]any{"code": "123"}, "code:^[0-9]+$", ""); ve != nil {
		t.Fatalf("expected nil for matching regex, got %+v", ve)
	}
	if errs := evalPredicateDSL(ctx, "backlog_item", map[string]any{"code": "abc"}, nil, map[string]any{
		"expression": "field_matches:code:^[0-9]+$",
	}); len(errs) == 0 {
		t.Fatal("expected field_matches DSL error")
	}
}

func TestOverlayRuleEvaluatorsCoverage(t *testing.T) {
	ctx := context.Background()

	// evalOverlayRule nil config & default unknown op
	if errs := evalOverlayRule(ctx, "goal", map[string]any{}, nil, Rule{ID: "u", Op: "unknown_op", Config: nil}); len(errs) != 0 {
		t.Fatalf("expected nil for unknown op, got %+v", errs)
	}

	// evalRefuseFieldPresent: empty field, absent, present with default & custom message
	if errs := evalRefuseFieldPresent(map[string]any{"a": 1}, map[string]any{}); len(errs) != 0 {
		t.Fatal("expected nil for empty field")
	}
	if errs := evalRefuseFieldPresent(map[string]any{"a": 1}, map[string]any{"field": "b"}); len(errs) != 0 {
		t.Fatal("expected nil for absent field")
	}
	if errs := evalRefuseFieldPresent(map[string]any{"a": 1}, map[string]any{"field": "a"}); len(errs) != 1 || !strings.Contains(errs[0].Message, "must not be present") {
		t.Fatalf("expected default present error, got %+v", errs)
	}
	if errs := evalRefuseFieldPresent(map[string]any{"a": 1}, map[string]any{"field": "a", "message": "forbidden"}); len(errs) != 1 || errs[0].Message != "forbidden" {
		t.Fatalf("expected custom present error, got %+v", errs)
	}

	// evalRefuseRefPrefix & stringRefs branches
	if got := stringRefs(""); got != nil {
		t.Fatalf("expected nil for empty string, got %+v", got)
	}
	if got := stringRefs("PRI-1"); len(got) != 1 || got[0] != "PRI-1" {
		t.Fatalf("unexpected stringRefs(string): %+v", got)
	}
	if got := stringRefs([]any{"A", 123, "B"}); len(got) != 2 {
		t.Fatalf("unexpected stringRefs([]any): %+v", got)
	}
	if got := stringRefs(42); got != nil {
		t.Fatalf("expected nil for int stringRefs, got %+v", got)
	}
	if errs := evalRefuseRefPrefix(map[string]any{"refs": []string{"BAD-1"}}, map[string]any{}); len(errs) != 0 {
		t.Fatal("expected nil when field/prefix missing")
	}
	if errs := evalRefuseRefPrefix(map[string]any{"refs": []string{"OK-1", "BAD-2"}}, map[string]any{"field": "refs", "prefix": "BAD-"}); len(errs) != 1 {
		t.Fatalf("expected prefix error, got %+v", errs)
	}

	// evalRefuseDuplicateRefs: intra-field and cross-field duplicates + whitespace skipping
	dupObj := map[string]any{
		"title":        "ignored",
		"goal_refs":    []string{"  ", "G-1", "G-1"},
		"dependencies": []string{"G-1"},
	}
	if errs := evalRefuseDuplicateRefs(dupObj, nil); len(errs) != 2 {
		t.Fatalf("expected 2 duplicate ref errors (intra + cross), got %+v", errs)
	}

	// evalRefuseSelfRef: empty field/id & self match with default message
	if errs := evalRefuseSelfRef(map[string]any{"id": "A-1"}, map[string]any{}); len(errs) != 0 {
		t.Fatal("expected nil for empty field")
	}
	if errs := evalRefuseSelfRef(map[string]any{"id": "A-1", "deps": []string{"A-2", "A-1"}}, map[string]any{"field": "deps"}); len(errs) != 1 {
		t.Fatalf("expected self ref error, got %+v", errs)
	}

	// evalRefuseTwoCycle: nil lookup, lookup err, self-skip, 2-cycle detection
	if errs := evalRefuseTwoCycle(map[string]any{"id": "A-1", "deps": []string{"A-2"}}, nil, map[string]any{"field": "deps"}); len(errs) != 0 {
		t.Fatal("expected nil for nil lookup")
	}
	cycleLookup := func(id string) (map[string]any, error) {
		if id == "ERR-1" {
			return nil, errors.New("not found")
		}
		if id == "A-2" {
			return map[string]any{"id": "A-2", "deps": []string{"A-3", "A-1"}}, nil
		}
		return nil, nil
	}
	if errs := evalRefuseTwoCycle(map[string]any{"id": "A-1", "deps": []string{"", "A-1", "ERR-1", "A-2"}}, cycleLookup, map[string]any{"field": "deps"}); len(errs) != 1 || !strings.Contains(errs[0].Message, "2-cycle") {
		t.Fatalf("expected 2-cycle error, got %+v", errs)
	}

	// evalRequireFieldWhenActive: active, include_terminal, %s formatting, populated, inactive
	if errs := evalRequireFieldWhenActive(objects.KindGoal, map[string]any{"status": "exploring"}, map[string]any{"field": "owner"}); len(errs) != 0 {
		t.Fatalf("expected nil for inactive status, got %+v", errs)
	}
	if errs := evalRequireFieldWhenActive(objects.KindGoal, map[string]any{"status": "active"}, map[string]any{"field": "owner", "message": "owner required when %s"}); len(errs) != 1 || !strings.Contains(errs[0].Message, "active") {
		t.Fatalf("expected formatted active error, got %+v", errs)
	}
	if errs := evalRequireFieldWhenActive(objects.KindGoal, map[string]any{"status": "active", "owner": "alice"}, map[string]any{"field": "owner"}); len(errs) != 0 {
		t.Fatalf("expected nil when populated, got %+v", errs)
	}
	if errs := evalRequireFieldWhenActive(objects.KindGoal, map[string]any{"status": "complete"}, map[string]any{"field": "owner", "include_terminal": true, "message": "missing"}); len(errs) != 1 {
		t.Fatalf("expected error for include_terminal on complete, got %+v", errs)
	}

	// evalRefuseExecutionFacingMembership: break-glass, empty plan, allowed status, unchanged ref, active plan refusal
	bgCtx := pkgctx.WithLifecycleBreakGlass(ctx, "audit-reason")
	if errs := evalRefuseExecutionFacingMembership(bgCtx, objects.KindBacklogItem, map[string]any{"status": "exploring", "priority_plan_ref": "PRI-1"}, nil, map[string]any{}); len(errs) != 0 {
		t.Fatalf("expected break-glass bypass, got %+v", errs)
	}
	if errs := evalRefuseExecutionFacingMembership(ctx, "", map[string]any{"status": "exploring"}, nil, map[string]any{}); len(errs) != 0 {
		t.Fatal("expected nil when plan_ref empty")
	}
	if errs := evalRefuseExecutionFacingMembership(ctx, "unknown_custom_kind", map[string]any{"status": "planned", "priority_plan_ref": "PRI-1"}, nil, map[string]any{}); len(errs) != 0 {
		t.Fatal("expected nil for allowed fallback status")
	}
	unchangedLookup := func(id string) (map[string]any, error) {
		if id == "BLI-1" {
			return map[string]any{"id": "BLI-1", "priority_plan_ref": "PRI-ACTIVE"}, nil
		}
		if id == "PRI-ACTIVE" {
			return map[string]any{"id": "PRI-ACTIVE", "status": "in_progress"}, nil
		}
		if id == "PRI-GROOM" {
			return map[string]any{"id": "PRI-GROOM", "status": "grooming"}, nil
		}
		return nil, nil
	}
	if errs := evalRefuseExecutionFacingMembership(ctx, objects.KindBacklogItem, map[string]any{"id": "BLI-1", "status": "exploring", "priority_plan_ref": "PRI-ACTIVE"}, unchangedLookup, map[string]any{}); len(errs) != 0 {
		t.Fatalf("expected unchanged ref on exploring BLI to pass, got %+v", errs)
	}
	if errs := evalRefuseExecutionFacingMembership(ctx, objects.KindBacklogItem, map[string]any{"id": "BLI-NEW", "status": "exploring", "priority_plan_ref": "PRI-GROOM"}, unchangedLookup, map[string]any{}); len(errs) != 0 {
		t.Fatalf("expected grooming plan to allow exploring BLI, got %+v", errs)
	}
	if errs := evalRefuseExecutionFacingMembership(ctx, objects.KindBacklogItem, map[string]any{"id": "BLI-NEW", "status": "exploring", "priority_plan_ref": "PRI-ACTIVE"}, unchangedLookup, map[string]any{}); len(errs) != 1 || errs[0].Rule != "execution_facing_membership" {
		t.Fatalf("expected execution_facing_membership refusal, got %+v", errs)
	}

	// evalValidatePriorityValues: invalid priority and invalid priority_tier with default & custom messages
	if errs := evalValidatePriorityValues(map[string]any{"priority": "bogus", "priority_tier": "P99"}, map[string]any{}); len(errs) != 2 {
		t.Fatalf("expected 2 priority validation errors, got %+v", errs)
	}
	if errs := evalValidatePriorityValues(map[string]any{"priority": "high", "priority_tier": "P1"}, map[string]any{}); len(errs) != 0 {
		t.Fatalf("expected valid priority values to pass, got %+v", errs)
	}

	// evalMinStringLen float64 & hasNonEmpty edge cases
	if errs := evalMinStringLen(map[string]any{"title": "ab"}, map[string]any{"field": "title", "min_len": float64(5), "message": "too short"}); len(errs) != 1 {
		t.Fatalf("expected min_len float64 error, got %+v", errs)
	}
	if hasNonEmpty(map[string]any{"a": nil}, "a") || hasNonEmpty(map[string]any{"a": []any{}}, "a") || hasNonEmpty(map[string]any{"a": []string{}}, "a") {
		t.Fatal("expected nil/empty slices to be empty")
	}
	if !hasNonEmpty(map[string]any{"a": 42}, "a") {
		t.Fatal("expected non-zero int to be non-empty")
	}

	// evalRequireRefAny with default label and heal-glass bypass
	healCtx := pkgctx.WithLifecycleBreakGlass(ctx, "heal-dangling-refs")
	if errs := evalRequireRefAny(healCtx, objects.KindBacklogItem, map[string]any{"status": "planned"}, map[string]any{
		"fields":          []any{"goal_refs"},
		"skip_heal_glass": true,
	}); len(errs) != 0 {
		t.Fatalf("expected heal-glass bypass, got %+v", errs)
	}
	if errs := evalRequireRefAny(ctx, objects.KindBacklogItem, map[string]any{"status": "planned"}, map[string]any{
		"fields":  []any{"goal_refs"},
		"message": "missing ref",
	}); len(errs) != 1 || errs[0].Field != "refs" {
		t.Fatalf("expected default field label 'refs', got %+v", errs)
	}

	// evalRefuseFieldWhenStatus default message
	if errs := evalRefuseFieldWhenStatus(map[string]any{"status": "complete", "blocker": "x"}, map[string]any{
		"field":    "blocker",
		"statuses": []string{"complete"},
	}); len(errs) != 1 || !strings.Contains(errs[0].Message, "must not be set") {
		t.Fatalf("expected default refuse field when status error, got %+v", errs)
	}
}
