package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

type g04StubValidator struct {
	result *validation.ValidationResult
	err    error
}

func (v *g04StubValidator) Validate(_ context.Context, _ map[string]any, _ string, _ *validation.ValidationOptions) (*validation.ValidationResult, error) {
	return v.result, v.err
}
func (v *g04StubValidator) Name() string                  { return "g04_stub" }
func (v *g04StubValidator) SupportsFeature(_ string) bool { return false }

func TestPlan361G04_ValidatorsAndInvariants(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cliCtx := cli.ContextForProjectAndProfile(tmpDir, "system")

	// POL-DEBUG-001 with validator error.
	debugObj := &parser.ParsedObject{ID: "POL-DEBUG-001", Kind: objects.KindPolicy}
	errValidator := &g04StubValidator{err: errors.New("boom")}
	if iss := checkInstanceValidationWithValidatorAndData(cliCtx, nil, debugObj, objects.KindPolicy, errValidator, map[string]any{}, nil); len(iss) != 1 || !strings.Contains(iss[0].Message, "boom") {
		t.Fatalf("expected validator error issue, got %+v", iss)
	}

	// POL-DEBUG-001 with validation errors and HybridObjectStorage.
	hybrid := storage.NewHybridObjectStorage(&g04ScopeStorageStub{}, nil)
	resValidator := &g04StubValidator{
		result: &validation.ValidationResult{
			Errors: []validation.ValidationError{{Field: "title", Message: "is required", Rule: "required"}},
		},
	}
	objMap := map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyTitle:  "id: fake",
	}
	if iss := checkInstanceValidationWithValidatorAndData(cliCtx, nil, debugObj, objects.KindPolicy, resValidator, objMap, hybrid); len(iss) < 2 {
		t.Fatalf("expected validation + raw YAML title issues, got %+v", iss)
	}

	// Check wrappers: checkRegistration, checkLifecycle, checkLifecycleWithLoader, checkPolicy.
	_ = checkRegistration(debugObj, objects.KindPolicy)
	_ = checkLifecycle(debugObj, objects.KindPolicy)
	_ = checkLifecycleWithLoader(debugObj, objects.KindPolicy, nil)
	if polIss := checkPolicy(debugObj, objects.KindPolicy); len(polIss) != 0 {
		t.Fatalf("expected empty checkPolicy, got %+v", polIss)
	}

	// checkPlaceholderSkillInstructions: active placeholder vs archived placeholder.
	skillMap := map[string]any{objects.FieldKeyInstructions: "TODO: Add instructions here."}
	if iss := checkPlaceholderSkillInstructions("ASK-1", objects.KindAgentSkill, objects.ObjectStatusActive, skillMap); iss == nil {
		t.Fatal("expected placeholder skill issue for active skill")
	}
	if iss := checkPlaceholderSkillInstructions("ASK-1", objects.KindAgentSkill, objects.ObjectStatusArchived, skillMap); iss != nil {
		t.Fatalf("expected nil for archived skill, got %+v", iss)
	}

	// checkPriorityPlanAllBLIsTerminal: all BLIs complete -> Tier 1 issue.
	opts := validation.DefaultValidationOptions()
	opts.DependentsLookup = func(id string) []string {
		if id == "PRI-DONE" {
			return []string{"BLI-1"}
		}
		if id == "REQ-DONE" {
			return []string{"TST-1"}
		}
		return nil
	}
	opts.ObjectLookup = func(id string) (map[string]any, error) {
		switch id {
		case "BLI-1":
			return map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusComplete}, nil
		case "CRIT-1":
			return map[string]any{objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: objects.ObjectStatusValidated}, nil
		case "TST-1":
			return map[string]any{objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyStatus: objects.ObjectStatusComplete}, nil
		}
		return nil, errors.New("missing")
	}
	if iss := checkPriorityPlanAllBLIsTerminal("PRI-DONE", objects.KindPriorityPlan, objects.ObjectStatusInProgress, opts); iss == nil || iss.Tier != 1 {
		t.Fatalf("expected Tier 1 terminal BLI issue, got %+v", iss)
	}
	reqIss := checkRequirementInvariants("REQ-DONE", objects.KindRequirement, objects.ObjectStatusActive, map[string]any{
		objects.FieldKeyCriteriaRefs: []any{"CRIT-1"},
	}, opts)
	if len(reqIss) != 2 {
		t.Fatalf("expected 2 requirement invariant issues (complete + missing doc), got %+v", reqIss)
	}

	// Open BLI, non-BLI, and missing dependent in checkPriorityPlanAllBLIsTerminal.
}

func TestPlan361G04_ValidatorsEdgeBranches(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cliCtx := cli.ContextForProjectAndProfile(tmpDir, "system")
	opts := validation.DefaultValidationOptions()
	opts.DependentsLookup = func(id string) []string {
		switch id {
		case "PRI-OPEN":
			return []string{"MISSING-1", "GOAL-1", "BLI-OPEN"}
		case "CRIT-BOUND-TST":
			return []string{"TST-1"}
		case "CRIT-BOUND-LOOKUP":
			return []string{"CUSTOM-TST"}
		case "REQ-WITH-DOC":
			return []string{"BLI-OPEN", "TST-OPEN"}
		}
		return nil
	}
	opts.ObjectLookup = func(id string) (map[string]any, error) {
		switch id {
		case "GOAL-1":
			return map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: objects.ObjectStatusActive}, nil
		case "BLI-OPEN":
			return map[string]any{objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusPlanned}, nil
		case "CUSTOM-TST":
			return map[string]any{objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyStatus: objects.ObjectStatusActive}, nil
		case "TST-OPEN":
			return map[string]any{objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyStatus: objects.ObjectStatusPlanned}, nil
		case "CRIT-DOC":
			return map[string]any{objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: "met", objects.FieldKeyTitle: "documentation"}, nil
		case "CRIT-UNMET":
			return map[string]any{objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyStatus: objects.ObjectStatusProposed}, nil
		}
		return nil, errors.New("not found")
	}
	if iss := checkPriorityPlanAllBLIsTerminal("PRI-OPEN", objects.KindPriorityPlan, objects.ObjectStatusInProgress, opts); iss != nil {
		t.Fatalf("expected nil for plan with open BLI, got %+v", iss)
	}
	if iss := checkCriteriaTestCaseBinding("CRIT-NONTEST", objects.KindCriteria, objects.ObjectStatusActive, map[string]any{objects.FieldKeyCategory: "perf"}, opts); iss != nil {
		t.Fatalf("expected nil for non-test criterion, got %+v", iss)
	}
	if iss := checkCriteriaTestCaseBinding("CRIT-BOUND-TST", objects.KindCriteria, objects.ObjectStatusActive, map[string]any{objects.FieldKeyCategory: "test"}, opts); iss != nil {
		t.Fatalf("expected nil for TST-bound criterion, got %+v", iss)
	}
	if iss := checkCriteriaTestCaseBinding("CRIT-BOUND-LOOKUP", objects.KindCriteria, objects.ObjectStatusActive, map[string]any{objects.FieldKeyCategory: "test"}, opts); iss != nil {
		t.Fatalf("expected nil for lookup-bound criterion, got %+v", iss)
	}
	if reqDoc := checkRequirementInvariants("REQ-WITH-DOC", objects.KindRequirement, objects.ObjectStatusActive, map[string]any{
		objects.FieldKeyCriteriaRefs: []any{"CRIT-MISSING", "CRIT-DOC", "CRIT-UNMET"},
	}, opts); len(reqDoc) != 0 {
		t.Fatalf("expected 0 issues for req with doc + unmet/open tests, got %+v", reqDoc)
	}
	if reqOpenTst := checkRequirementInvariants("REQ-WITH-DOC", objects.KindRequirement, objects.ObjectStatusActive, map[string]any{
		objects.FieldKeyCriteriaRefs: []any{"CRIT-DOC"},
	}, opts); len(reqOpenTst) != 0 {
		t.Fatalf("expected 0 issues when TST-OPEN is planned, got %+v", reqOpenTst)
	}
	if refIss := checkReferencesWithCache(cliCtx, &parser.ParsedObject{ID: "GOAL-NIL", Properties: map[string]any{"goal_refs": nil}}, objects.KindGoal, NewObjectIDCache(), nil); len(refIss) != 0 {
		t.Fatalf("expected 0 issues for nil ref field, got %+v", refIss)
	}
}

func TestPlan361G04_DuplicateIDsAndOptionsClosures(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	goalsDir := filepath.Join(tmpDir, paths.ProcessDir, "goals")
	if err := fileutil.MkdirAll(goalsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goals: %v", err)
	}
	now := time.Now().UTC()
	oldPath := filepath.Join(goalsDir, "old.yaml")
	newPath := filepath.Join(goalsDir, "new.yaml")
	body := []byte("id: GOAL-DUP\nkind: goal\ntitle: Dup\n")
	if err := fileutil.WriteFile(oldPath, body, paths.FilePerm644); err != nil {
		t.Fatalf("write old.yaml: %v", err)
	}
	if err := fileutil.WriteFile(newPath, body, paths.FilePerm644); err != nil {
		t.Fatalf("write new.yaml: %v", err)
	}
	if err := fileutil.Chtimes(oldPath, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatalf("chtimes old.yaml: %v", err)
	}
	if err := fileutil.Chtimes(newPath, now, now); err != nil {
		t.Fatalf("chtimes new.yaml: %v", err)
	}

	cache := NewObjectIDCache()
	if err := cache.BuildCache(context.Background(), tmpDir, true); err != nil {
		t.Fatalf("BuildCache: %v", err)
	}

	_ = checkDuplicateIDs(nil, "GOAL-DUP", objects.KindGoal, oldPath, cache)
	if issNil := checkDuplicateIDs(nil, "", objects.KindGoal, newPath, nil); len(issNil) != 0 {
		t.Fatalf("expected no duplicate ID issue for nil cache, got %+v", issNil)
	}

	_, opts := buildInstanceValidationOptions(nil, tmpDir, objects.ObjectStatusActive, nil) //nolint:staticcheck // intentionally testing nil context handling
	if opts.IsDraftPlaneOnly("GOAL-DUP") {
		t.Fatal("expected false IsDraftPlaneOnly for empty root")
	}
	if opts.IsCASBacked(objects.KindGoal, "GOAL-DUP") {
		t.Fatal("expected false IsCASBacked for empty root")
	}
}

func TestPlan361G04_InstanceValidationHelpers(t *testing.T) {
	t.Parallel()

	if sp := storageProviderForInstanceValidation(""); sp != nil {
		t.Fatalf("expected nil storageProvider for empty root, got %v", sp)
	}
	if sp := storageProviderForInstanceValidation(t.TempDir()); sp == nil {
		t.Fatal("expected non-nil test storageProvider for temp dir")
	}
	if m := parseObjectMapForValidation(nil); len(m) != 0 {
		t.Fatalf("expected empty map for nil obj, got %v", m)
	}
	if s := getCurrentStateFromObject(map[string]any{}); s != "" {
		t.Fatalf("expected empty state, got %q", s)
	}

	// wave7IsValidationErrorAutoFixable branches.
	if !wave7IsValidationErrorAutoFixable(1, validation.ValidationError{Rule: "required", Message: "title is required"}, nil) {
		t.Fatal("expected tier 1 required to be autofixable")
	}
	if wave7IsValidationErrorAutoFixable(1, validation.ValidationError{Rule: "pattern", Message: "bad"}, nil) {
		t.Fatal("expected tier 1 pattern not autofixable")
	}
	if wave7IsValidationErrorAutoFixable(3, validation.ValidationError{Rule: "pattern"}, nil) {
		t.Fatal("expected tier 3 not autofixable")
	}
	if !wave7IsValidationErrorAutoFixable(2, validation.ValidationError{Rule: "enum", Field: objects.FieldKeyModelTier}, map[string]any{objects.FieldKeyModelTier: "tier_3_light"}) {
		t.Fatal("expected model_tier enum to be autofixable when canAutoFixModelTier allows")
	}
	if !wave7MessageIndicatesAutoFixable("invalid type, expected string got int") {
		t.Fatal("expected invalid type message to be autofixable")
	}
	if !wave7MessageIndicatesAutoFixable("items requires at least 1") {
		t.Fatal("expected items requires at least to be autofixable")
	}

	// wave7ConvertValidationWarnings skips display_length and handles wall-clock clamp + semantic_type.
	warnings := []validation.ValidationWarning{
		{Field: "title", Rule: "display_length", Message: "long"},
		{Field: "name", Rule: "semantic_type", Message: "check"},
		{Field: "", Rule: validation.RuleActualEffortWallClockClamp, Message: `actual_effort clamped to wall-clock span: "1d" -> "1h"`},
	}
	wIssues := wave7ConvertValidationWarnings(warnings, GetAutoFixRuleLoader(), "BLI-1", objects.KindBacklogItem, map[string]any{
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyCompletedAt: "2026-01-01T00:00:00Z",
	}, "", nil)
	if len(wIssues) != 2 || !wIssues[0].AutoFixable || !wIssues[1].AutoFixable {
		t.Fatalf("expected 2 autofixable warning issues, got %+v", wIssues)
	}
	if !isWallClockClampIssue(wIssues[1]) {
		t.Fatal("expected isWallClockClampIssue true")
	}
	if parseWallClockClampTarget("no arrow here") != "" {
		t.Fatal("expected empty clamp target")
	}
	if wallClockClampSafeToAutoFix(nil) {
		t.Fatal("expected false for nil objMap")
	}

	// generateFixCommand edge cases.
	if cmd := generateFixCommand("BLI-1", objects.KindPolicy, "actual_effort", "clamped to wall-clock span", validation.RuleActualEffortWallClockClamp, nil); cmd != "" {
		t.Fatalf("expected empty fix cmd for non-effort_aware kind, got %q", cmd)
	}
	if cmd := generateFixCommand("BLI-1", objects.KindBacklogItem, "status", "missing", objects.KindLifecycle, nil); cmd != "" {
		t.Fatalf("expected empty fix cmd without Precondition not met, got %q", cmd)
	}
	if cmd := generateFixCommand("BLI-1", objects.KindBacklogItem, "status", "Precondition not met: unknown", objects.KindLifecycle, nil); cmd != "" {
		t.Fatalf("expected empty fix cmd for unknown lifecycle pattern, got %q", cmd)
	}
	if hint := buildQueryHint(objects.KindPriorityPlan, "eng", []string{"a"}, "planned", "title"); !strings.Contains(hint, "status=active") {
		t.Fatalf("expected status=active in priority_plan query hint, got %q", hint)
	}
}

func TestPlan361G04_ReferencesHelpers(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	cliCtx := cli.ContextForProjectRoot(tmpDir)
	cliCtx.Profile = "system"

	if !shouldSkipReferenceField(objects.KindGoal, "commit_refs") || !shouldSkipReferenceField(objects.KindGoal, objects.FieldKeyBranchRef) || !shouldSkipReferenceField(objects.KindChangeJournalEntry, "object_ref") {
		t.Fatal("expected skipped reference fields to return true")
	}
	if shouldSkipReferenceField(objects.KindGoal, "milestone_refs") {
		t.Fatal("expected milestone_refs not skipped")
	}
	if !isReferencePlaceholder("TBD") || !isReferencePlaceholder("  ") || isReferencePlaceholder("GOAL-1") {
		t.Fatal("unexpected isReferencePlaceholder result")
	}
	if ids := extractReferenceIDs([]any{"GOAL-1", ""}); len(ids) != 1 || ids[0] != "GOAL-1" {
		t.Fatalf("unexpected extractReferenceIDs([]any): %v", ids)
	}
	if ids := extractReferenceIDs([]string{"GOAL-2"}); len(ids) != 1 || ids[0] != "GOAL-2" {
		t.Fatalf("unexpected extractReferenceIDs([]string): %v", ids)
	}

	if k, id := parseReferenceID("account:alice"); k != objects.KindAccount || id != "alice" {
		t.Fatalf("unexpected account parse: %q %q", k, id)
	}
	if k, id := parseReferenceID("domain:organizational:department:DEP-1"); k != "department" || id != "DEP-1" {
		t.Fatalf("unexpected org parse: %q %q", k, id)
	}
	if k, id := parseReferenceID("goal:GOAL-1"); k != objects.KindGoal || id != "GOAL-1" {
		t.Fatalf("unexpected colon parse: %q %q", k, id)
	}
	if getCacheKeyForReference("account:bob", "bob") != "account:bob" {
		t.Fatal("expected legacy account:bob cache key")
	}

	// document_refs repo path validation.
	docFile := filepath.Join(tmpDir, "docs", "readme.md")
	if err := fileutil.MkdirAll(filepath.Dir(docFile), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	if err := fileutil.WriteFile(docFile, []byte("# doc\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write doc: %v", err)
	}
	if iss := validateDocumentPathRef("", "docs/readme.md", objects.FieldKeyDocumentRefs); len(iss) != 0 {
		t.Fatalf("expected nil for empty projectRoot, got %+v", iss)
	}
	if iss := validateDocumentPathRef(tmpDir, "../escape.md", objects.FieldKeyDocumentRefs); len(iss) != 1 || iss[0].Tier != 2 {
		t.Fatalf("expected Tier 2 for traversal path, got %+v", iss)
	}
	if iss := validateDocumentPathRef(tmpDir, "docs/missing.md", objects.FieldKeyDocumentRefs); len(iss) != 1 || iss[0].Tier != 1 {
		t.Fatalf("expected Tier 1 for missing doc path, got %+v", iss)
	}

	// processReferenceField with document_refs + useCache=false filesystem fallback.
	refCtx := initializeReferenceCheckContext(cliCtx, &parser.ParsedObject{
		ID: "GOAL-1",
		Properties: map[string]any{
			objects.FieldKeyDocumentRefs: []string{"docs/readme.md", "TBD", "docs/readme.md"},
			"milestone_refs":             []string{"MIL-MISSING"},
		},
	}, objects.KindGoal, nil)
	if iss := processReferenceField(refCtx, objects.FieldKeyDocumentRefs, refCtx.RefFields[objects.FieldKeyDocumentRefs], nil, false); len(iss) != 0 {
		t.Fatalf("expected valid document_refs, got %+v", iss)
	}
	if iss := processReferenceField(refCtx, "milestone_refs", refCtx.RefFields["milestone_refs"], nil, false); len(iss) != 1 || iss[0].Tier != 1 {
		t.Fatalf("expected Tier 1 filesystem miss, got %+v", iss)
	}

	// findObjectFile direct and walk fallback.
	goalDir := datacell.CellCASPrimaryDir(tmpDir, objects.KindGoal)
	nestedGoal := filepath.Join(goalDir, "nested", "GOAL-FIND.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(nestedGoal), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested goal: %v", err)
	}
	if err := fileutil.WriteFile(nestedGoal, []byte("id: GOAL-FIND\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write nested goal: %v", err)
	}
	if found := findObjectFile(tmpDir, "GOAL-FIND", objects.KindGoal); found != nestedGoal {
		t.Fatalf("findObjectFile = %q, want %q", found, nestedGoal)
	}
	if found := findObjectFile("", "GOAL-FIND", objects.KindGoal); found != "" {
		t.Fatalf("expected empty for empty root, got %q", found)
	}
	if caspkg.CachePathNeedsCASResolve("") {
		t.Log("empty path does not need CAS resolve")
	}
}

func TestPlan361G04_AuditBufferPaths(t *testing.T) {
	ResetAuditEventBuffer()
	t.Cleanup(ResetAuditEventBuffer)

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.g04.auditbuf",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(proj.Root); err != nil {
			t.Logf("cleanup strip: %v", err)
		}
	})

	cliCtx := cli.ContextForProjectAndProfile(proj.Root, "system")
	buf := GetAuditEventBuffer(cliCtx)

	// Legacy audit dir fallback in findExistingAuditEvent.
	month := time.Now().UTC().Format("2006-01")
	legacyDir := filepath.Join(paths.ResolvePathFromCacheOrConstant(proj.Root, "process", paths.ProcessDir), "audit", month)
	if err := fileutil.MkdirAll(legacyDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir legacy audit dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(legacyDir, "AUD-LEG.yaml"), []byte("id: AUD-LEG\ntarget_id: GOAL-LEG\nevent_type: hash_mismatch_fix\noccurrence_count: 2\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write legacy audit event: %v", err)
	}
	if ev, p, err := buf.findExistingAuditEvent("GOAL-LEG", "hash_mismatch_fix"); err != nil || ev == nil || p == "" {
		t.Fatalf("expected legacy audit event found, got ev=%v path=%q err=%v", ev, p, err)
	}

	// isObjectKind helper.
	if !isObjectKind(objects.KindBacklogItem) || !isObjectKind(objects.KindGoal) || isObjectKind("not_a_kind") {
		t.Fatal("unexpected isObjectKind result")
	}

	// createCacheAuditEvent early returns for audit_event / cache_update.
	createCacheAuditEvent("cache_update", "GOAL-1", objects.KindGoal, "", "op", "low", "system")
	createCacheAuditEvent("object_update", "AUD-1", objects.KindAuditEvent, "", "op", "low", "system")

	// createHashMismatchFixAuditEvent: missing file error, bulk mode, non-bulk mode.
	obj := &parser.ParsedObject{ID: "GOAL-HASH-1", Kind: objects.KindGoal}
	if err := createHashMismatchFixAuditEvent(cliCtx, obj, filepath.Join(proj.Root, "missing.yaml"), objects.KindGoal, "old"); err == nil {
		t.Fatal("expected error for missing file")
	}
	goalFile := filepath.Join(proj.Root, "GOAL-HASH-1.yaml")
	if err := fileutil.WriteFile(goalFile, []byte("id: GOAL-HASH-1\nkind: goal\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write goal file: %v", err)
	}
	if err := createHashMismatchFixAuditEvent(cliCtx, obj, goalFile, objects.KindGoal, "old"); err != nil {
		t.Fatalf("bulk createHashMismatchFixAuditEvent failed: %v", err)
	}
	if buf.GetBufferCount() != 1 {
		t.Fatalf("expected 1 buffered event, got %d", buf.GetBufferCount())
	}
	if flushed, err := buf.Flush(); err != nil || flushed != 1 {
		t.Fatalf("Flush failed: flushed=%d err=%v", flushed, err)
	}

	ResetAuditEventBuffer()
	if err := createHashMismatchFixAuditEvent(cliCtx, obj, goalFile, objects.KindGoal, "old"); err != nil {
		t.Fatalf("non-bulk createHashMismatchFixAuditEvent failed: %v", err)
	}
}
