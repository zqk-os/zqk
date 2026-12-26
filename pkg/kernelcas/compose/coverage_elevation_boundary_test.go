package compose

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDefaultRegistryLazyCompileAndFailClosedPaths(t *testing.T) {
	defer ResetDefaultForTest()
	ResetDefaultForTest()

	ctx := context.Background()

	// Invalid/mismatched intent returns (nil, false, nil) without polluting defaultRegistry.
	if def, ok, err := ensureDefaultDefinition(objects.KindBacklogItem, KindUpdate, ""); err != nil || ok || def != nil {
		t.Fatalf("expected (nil, false, nil) for empty intent, got (%v, %v, %v)", def, ok, err)
	}
	if def, ok, err := ensureDefaultDefinition(objects.KindBacklogItem, KindUpdate, IntentCreate); err != nil || ok || def != nil {
		t.Fatalf("expected (nil, false, nil) for mismatched intent, got (%v, %v, %v)", def, ok, err)
	}

	// First Decide on nil registry lazily compiles via ensureDefaultDefinition; second hits fast cache.
	out := Decide(ctx, nil, KindUpdate, MutationInput{Kind: objects.KindBacklogItem, Intent: IntentUpdateFields})
	if out.Plan != PlanCasSync || !out.LifecycleOK {
		t.Fatalf("expected lazy PlanCasSync on default registry, got %+v", out)
	}
	if def, ok, err := ensureDefaultDefinition(objects.KindBacklogItem, KindUpdate, IntentUpdateFields); err != nil || !ok || def == nil {
		t.Fatalf("expected fast cache hit on ensureDefaultDefinition, got (%v, %v, %v)", def, ok, err)
	}

	// ValidateObjectIntent with nil registry uses Default(), and with custom empty registry compiles & caches.
	customReg := NewRegistry()
	if errs := ValidateObjectIntent(ctx, nil, objects.KindGoal, KindUpdate, IntentUpdateFields, map[string]any{"status": "exploring", "description": strings.Repeat("a", 25)}, nil); len(errs) != 0 {
		t.Fatalf("unexpected validation errors on default registry: %+v", errs)
	}
	if errs := ValidateObjectIntent(ctx, customReg, objects.KindGoal, KindUpdate, IntentUpdateFields, map[string]any{"status": "exploring", "description": strings.Repeat("a", 25)}, nil); len(errs) != 0 {
		t.Fatalf("unexpected validation errors on custom registry: %+v", errs)
	}
	if customReg.Len() == 0 {
		t.Fatal("expected ValidateObjectIntent to populate custom registry")
	}

	// Simulate warm error -> ensureDefaultDefinition, Decide, ValidateObjectIntent, WarmDefaultRegistry all fail closed.
	ResetDefaultForTest()
	defaultCompilerMu.Lock()
	defaultWarmed = true
	defaultWarmErr = errors.New("simulated warm failure")
	defaultCompilerMu.Unlock()

	if err := WarmDefaultRegistry(""); err == nil || !strings.Contains(err.Error(), "simulated warm failure") {
		t.Fatalf("expected cached warm error, got %v", err)
	}
	if _, _, err := ensureDefaultDefinition(objects.KindBacklogItem, KindUpdate, IntentUpdateFields); err == nil {
		t.Fatal("expected ensureDefaultDefinition to propagate defaultWarmErr")
	}
	failDecide := Decide(ctx, nil, KindUpdate, MutationInput{Kind: objects.KindBacklogItem, Intent: IntentUpdateFields})
	if failDecide.Plan != PlanRefuse || !strings.Contains(failDecide.RefuseReason, "WarmDefaultRegistry failed") {
		t.Fatalf("expected fail-closed Decide on warm error, got %+v", failDecide)
	}
	failVal := ValidateObjectIntent(ctx, nil, objects.KindBacklogItem, KindUpdate, IntentUpdateFields, map[string]any{}, nil)
	if len(failVal) != 1 || failVal[0].Field != "registry" {
		t.Fatalf("expected registry validation error on warm failure, got %+v", failVal)
	}
}

func TestLookupPlanStatusAndNewCompilerDiskFallbackOutsideModule(t *testing.T) {
	origWD, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origWD); chErr != nil {
			t.Errorf("restore cwd: %v", chErr)
		}
	})

	tmpRoot := t.TempDir()
	plansDir := filepath.Join(tmpRoot, paths.ProcessDir, "priority_plans")
	if err := fileutil.EnsureDir(filepath.Join(plansDir, "nested-dir")); err != nil {
		t.Fatalf("EnsureDir nested: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(plansDir, "00_corrupt.yaml"), []byte(":::not-yaml\n\t["), 0o600); err != nil {
		t.Fatalf("WriteFile corrupt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(plansDir, "01_plan.yaml"), []byte("id: PRI-DISK-1\nstatus: active\n"), 0o600); err != nil {
		t.Fatalf("WriteFile plan: %v", err)
	}

	if err := fileutil.Chdir(tmpRoot); err != nil {
		t.Fatalf("Chdir: %v", err)
	}

	// NewCompiler("") outside a Go module falls back to wd.
	comp := NewCompiler("")
	if comp == nil || comp.root == "" {
		t.Fatalf("expected non-empty root from NewCompiler outside module, got %+v", comp)
	}

	// Disk fallback finds PRI-DISK-1 while skipping subdir and malformed YAML.
	if st := lookupPlanStatus("PRI-DISK-1", nil); st != "active" {
		t.Fatalf("expected disk fallback status 'active', got %q", st)
	}
	if st := lookupPlanStatus("PRI-DOES-NOT-EXIST", nil); st != "" {
		t.Fatalf("expected empty status for missing plan, got %q", st)
	}
}

func TestEvaluatorEdgeBranchesAndISO8601DateParsing(t *testing.T) {
	ctx := context.Background()

	// evalPredShovelReady returning nil on a complete shovel-ready object.
	readyObj := map[string]any{
		"id":               "BLI-READY-1",
		"status":           objects.ObjectStatusInProgress,
		"requirement_refs": []string{"REQ-1"},
		"criteria_refs":    []string{"CRIT-1"},
		"estimated_effort": "2h",
		"persona_ref":      "PER-1",
		"stakeholders":     []string{"PER-1"},
	}
	if ve := evalPredShovelReady(readyObj, ""); ve != nil {
		t.Fatalf("expected nil from evalPredShovelReady for ready object, got %+v", ve)
	}

	// evalRefuseUnknownFields returns nil when spec cannot be loaded.
	if errs := evalRefuseUnknownFields("nonexistent_kind_plan308", map[string]any{"foo": "bar"}, nil); len(errs) != 0 {
		t.Fatalf("expected nil for unknown kind spec, got %+v", errs)
	}

	// evalRefuseTwoCycle returns nil when peer does not point back.
	acyclicLookup := func(id string) (map[string]any, error) {
		return map[string]any{"id": id, "deps": []string{"A-9"}}, nil
	}
	if errs := evalRefuseTwoCycle(map[string]any{"id": "A-1", "deps": []string{"A-2"}}, acyclicLookup, map[string]any{"field": "deps"}); len(errs) != 0 {
		t.Fatalf("expected nil for acyclic two-cycle check, got %+v", errs)
	}

	// evalRefuseChildStatus skips empty IDs and uses default message_fmt when omitted.
	childLookup := func(id string) (map[string]any, error) {
		return map[string]any{"id": id, "status": "blocked"}, nil
	}
	childErrs := evalRefuseChildStatus(
		map[string]any{"status": "complete", "criteria_refs": []string{"", "CRIT-1"}},
		childLookup,
		map[string]any{
			"when_parent_status":  []string{"complete"},
			"child_field":         "criteria_refs",
			"refuse_child_status": []string{"blocked"},
		},
	)
	if len(childErrs) != 1 || !strings.Contains(childErrs[0].Message, "forbidden status") {
		t.Fatalf("expected default child status error, got %+v", childErrs)
	}

	// evalRefuseExecutionFacingMembership with empty kind and unresolved plan status.
	missingLookup := func(string) (map[string]any, error) { return nil, errors.New("missing") }
	if errs := evalRefuseExecutionFacingMembership(ctx, "", map[string]any{
		"status":            "exploring",
		"priority_plan_ref": "PRI-UNRESOLVED-999",
	}, missingLookup, map[string]any{}); len(errs) != 0 {
		t.Fatalf("expected nil when plan status unresolved, got %+v", errs)
	}

	// evalRequireRefAny skip_terminal on terminal status.
	if errs := evalRequireRefAny(ctx, objects.KindBacklogItem, map[string]any{"status": objects.ObjectStatusComplete}, map[string]any{
		"fields":        []any{"goal_refs"},
		"skip_terminal": true,
	}); len(errs) != 0 {
		t.Fatalf("expected skip_terminal to allow complete item without refs, got %+v", errs)
	}
}

func TestRequireFieldShovelReadyAndTraitOverlayBoundaries(t *testing.T) {
	ctx := context.Background()

	// evalRequireField default message when omitted.
	if errs := evalRequireField(ctx, objects.KindGoal, map[string]any{"status": "active"}, map[string]any{"field": "description"}); len(errs) != 1 || errs[0].Message != "description must be set" {
		t.Fatalf("expected default evalRequireField message, got %+v", errs)
	}

	// evalRequireFieldWhenStatus with fields slice and empty field key falls back to fields[0].
	if errs := evalRequireFieldWhenStatus(map[string]any{"status": "planned"}, map[string]any{
		"fields":   []any{"target_date", "deadline"},
		"statuses": []string{"planned"},
		"message":  "date required",
	}); len(errs) != 1 || errs[0].Field != "target_date" {
		t.Fatalf("expected fallback field target_date, got %+v", errs)
	}

	// isValidISO8601Date covering time.Time (valid/zero), blank string, invalid type.
	if !isValidISO8601Date(time.Now().UTC()) {
		t.Fatal("expected non-zero time.Time to be valid")
	}
	if isValidISO8601Date(time.Time{}) || isValidISO8601Date("   ") || isValidISO8601Date(12345) {
		t.Fatal("expected zero time, blank string, and int to fail isValidISO8601Date")
	}

	// evalShovelReadyWhenStatus default message when omitted.
	if errs := evalShovelReadyWhenStatus(map[string]any{"status": "in_progress"}, map[string]any{
		"statuses": []string{"in_progress"},
	}); len(errs) != 1 || !strings.Contains(errs[0].Message, "fields are missing") {
		t.Fatalf("expected default shovel-ready message, got %+v", errs)
	}

	// traitOverlayRulesWithLoaders: missing lifecycle returns empty; roleless statuses + priority_aware emit rules.
	tmp := t.TempDir()
	specDir := filepath.Join(tmp, "specs")
	lcDir := filepath.Join(tmp, "lifecycles")
	if err := fileutil.EnsureDir(specDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(lcDir); err != nil {
		t.Fatal(err)
	}
	specYAML := "kind: custom_trait_obj\ntraits:\n  - effort_aware\n  - priority_aware\nfields:\n  id:\n    type: string\n"
	if err := fileutil.WriteFile(filepath.Join(specDir, "custom_trait_obj.yaml"), []byte(specYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	specLoader := objects.NewSpecLoader(specDir)
	lcLoader := objects.NewLifecycleLoader(lcDir)

	if rules := traitOverlayRulesWithLoaders("custom_trait_obj", IntentTransition, specLoader, lcLoader); len(rules) != 0 {
		t.Fatalf("expected no rules when lifecycle missing, got %+v", rules)
	}

	lcYAML := "object_type: custom_trait_obj\nstatuses:\n  - value: planned\n  - value: in_progress\n  - value: testing\n  - value: complete\n    work_done: true\n"
	if err := fileutil.WriteFile(filepath.Join(lcDir, "custom_trait_obj_lifecycle.yaml"), []byte(lcYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	rules := traitOverlayRulesWithLoaders("custom_trait_obj", IntentTransition, specLoader, lcLoader)
	if len(rules) != 2 {
		t.Fatalf("expected 2 trait overlay rules (effort_aware + priority_aware), got %+v", rules)
	}
}
