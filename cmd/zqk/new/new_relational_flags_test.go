package newcmd

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/objectidcache"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testenvroot"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupRelationalFlagsTestEnv(t *testing.T) string {
	t.Helper()
	testRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)
	repoRoot := zqkenv.ProjectRoot().Get()
	if repoRoot == "" {
		if root, err := findModuleRoot(); err == nil {
			repoRoot = root
		}
	}
	if err := testenvroot.BootstrapRoot(testRoot, repoRoot); err != nil {
		t.Fatalf("BootstrapRoot: %v", err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Cleanup(func() {
		waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = objectidcache.WaitProjectCacheBackgroundWork(waitCtx, testRoot)
		cancel()
		if c, ok := coordination.GetCoordinator().(*coordination.Coordinator); ok && c != nil {
			_ = c.Drain(5 * time.Second)
		}
		if teardownErr := storage.RunProjectTestTeardown(storage.TempProjectTeardown(testRoot, nil)); teardownErr != nil {
			t.Logf("teardown error: %v", teardownErr)
		}
		if c, ok := coordination.GetCoordinator().(*coordination.Coordinator); ok && c != nil {
			_ = c.Drain(5 * time.Second)
		}
		storage.ScrubProjectRootForTempCleanup(testRoot, 30, 25*time.Millisecond)
	})
	return testRoot
}

func readLatestDraft(t *testing.T, testRoot, kind string) map[string]any {
	t.Helper()
	draftFiles, err := storage.ListObjectDraftPlaneIDs(testRoot, kind)
	if err != nil || len(draftFiles) == 0 {
		t.Fatalf("expected drafted %s on draft plane, got err=%v count=%d", kind, err, len(draftFiles))
	}
	lastID := draftFiles[len(draftFiles)-1]
	data, err := fileutil.ReadFile(storage.ObjectDraftPlanePath(testRoot, kind, lastID))
	if err != nil {
		t.Fatalf("failed to read drafted %s (%s): %v", kind, lastID, err)
	}
	var obj map[string]any
	if err := yaml.Unmarshal(data, &obj); err != nil {
		t.Fatalf("unmarshal drafted %s: %v", kind, err)
	}
	return obj
}

func toStringSlice(val any) []string {
	if val == nil {
		return nil
	}
	switch v := val.(type) {
	case []string:
		return v
	case []any:
		var result []string
		for _, it := range v {
			if s, ok := it.(string); ok {
				result = append(result, s)
			}
		}
		return result
	default:
		return nil
	}
}

func seedDraftTarget(t *testing.T, testRoot, kind, id string) {
	t.Helper()
	seedTargetObject(t, testRoot, kind, id, false)
}

func seedCASTarget(t *testing.T, testRoot, kind, id string) {
	t.Helper()
	seedTargetObject(t, testRoot, kind, id, true)
}

func seedTargetObject(t *testing.T, testRoot, kind, id string, promote bool) {
	t.Helper()
	sp, err := storage.NewFileObjectStorage(testRoot)
	if err != nil {
		t.Fatalf("create storage for seed %s: %v", id, err)
	}
	data := map[string]any{
		objects.FieldKeyKind:          kind,
		objects.FieldKeyID:            id,
		objects.FieldKeyTitle:         "Seeded " + id,
		objects.FieldKeyDescription:   "Seeded target object for relational flag test",
		objects.FieldKeyNamespaceID:   "zqk:kernel",
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	if kind == objects.KindCriteria {
		data["category"] = "functional"
	}
	ctx := context.Background()
	if promote {
		data[objects.FieldKeyStatus] = "active"
		ctx = pkgctx.WithPromoteOnCreate(ctx)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	if err := sp.Create(ctx, secCtx, data); err != nil {
		t.Fatalf("seed target %s: %v", id, err)
	}
}

func TestNew_RelationalFlags_RejectsDanglingGoal_GH2809(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)
	_ = testRoot

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"question", "--title", "probe", "--goal", "GOL-DOES-NOT-EXIST"})
	err := cmd.Execute()
	if err == nil {
		t.Fatalf("expected error for dangling --goal GOL-DOES-NOT-EXIST, got nil")
	}
	if !strings.Contains(err.Error(), "failed to resolve target ID GOL-DOES-NOT-EXIST") {
		t.Fatalf("expected ref-add-parity resolution error, got: %v", err)
	}
}

func TestNew_RelationalFlags_BacklogItemWithReq(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)
	seedDraftTarget(t, testRoot, objects.KindRequirement, "REQ-001")
	seedDraftTarget(t, testRoot, objects.KindRequirement, "REQ-002")

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"backlog_item", "--title", "Feature Work", "--req", "REQ-001,REQ-002"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new backlog_item failed: %v", err)
	}

	obj := readLatestDraft(t, testRoot, objects.KindBacklogItem)
	reqRefs := toStringSlice(obj[objects.FieldKeyRequirementRefs])
	if !slices.Contains(reqRefs, "REQ-001") || !slices.Contains(reqRefs, "REQ-002") {
		t.Fatalf("expected requirement_refs to contain REQ-001 and REQ-002, got %v", reqRefs)
	}
}

func TestNew_RelationalFlags_RequirementWithGoal(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)
	seedDraftTarget(t, testRoot, objects.KindGoal, "GOAL-ROOT-001")

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"requirement", "--title", "Core Architecture Spec", "--goal", "GOAL-ROOT-001"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new requirement failed: %v", err)
	}

	obj := readLatestDraft(t, testRoot, objects.KindRequirement)
	goalRefs := toStringSlice(obj[objects.FieldKeyGoalRefs])
	if !slices.Contains(goalRefs, "GOAL-ROOT-001") {
		t.Fatalf("expected goal_refs to contain GOAL-ROOT-001, got %v", goalRefs)
	}
}

func TestNew_RelationalFlags_TestCaseWithCriteriaAndBli(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)
	seedDraftTarget(t, testRoot, objects.KindCriteria, "CRIT-001")
	seedDraftTarget(t, testRoot, objects.KindBacklogItem, "BLI-001")

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"test_case", "--title", "Integration Verification Test", "--criteria", "CRIT-001", "--bli", "BLI-001"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new test_case failed: %v", err)
	}

	obj := readLatestDraft(t, testRoot, objects.KindTestCase)
	critRefs := toStringSlice(obj[objects.FieldKeyCriteriaRefs])
	if !slices.Contains(critRefs, "CRIT-001") {
		t.Fatalf("expected criteria_refs to contain CRIT-001, got %v", critRefs)
	}
	bliRefs := toStringSlice(obj[objects.FieldKeyBacklogItemRefs])
	if !slices.Contains(bliRefs, "BLI-001") {
		t.Fatalf("expected backlog_item_refs to contain BLI-001, got %v", bliRefs)
	}
}

func TestNew_RelationalFlags_NewObjectSubcommand(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)
	seedDraftTarget(t, testRoot, objects.KindPriorityPlan, "PRI-001")
	seedDraftTarget(t, testRoot, objects.KindRequirement, "REQ-100")
	seedDraftTarget(t, testRoot, objects.KindGoal, "GOAL-100")
	seedDraftTarget(t, testRoot, objects.KindCriteria, "CRIT-100")

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{
		"object", "backlog_item",
		"--title", "Draft BLI via new object",
		"--plan", "PRI-001",
		"--req", "REQ-100",
		"--goal", "GOAL-100",
		"--criteria", "CRIT-100",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new object backlog_item failed: %v", err)
	}

	obj := readLatestDraft(t, testRoot, objects.KindBacklogItem)
	if planRef, _ := obj[objects.FieldKeyPriorityPlanRef].(string); planRef != "PRI-001" {
		t.Fatalf("expected priority_plan_ref 'PRI-001', got %q", planRef)
	}
	reqRefs := toStringSlice(obj[objects.FieldKeyRequirementRefs])
	if !slices.Contains(reqRefs, "REQ-100") {
		t.Fatalf("expected requirement_refs to contain REQ-100, got %v", reqRefs)
	}
	goalRefs := toStringSlice(obj[objects.FieldKeyGoalRefs])
	if !slices.Contains(goalRefs, "GOAL-100") {
		t.Fatalf("expected goal_refs to contain GOAL-100, got %v", goalRefs)
	}
	critRefs := toStringSlice(obj[objects.FieldKeyCriteriaRefs])
	if !slices.Contains(critRefs, "CRIT-100") {
		t.Fatalf("expected criteria_refs to contain CRIT-100, got %v", critRefs)
	}
}

func TestNew_RelationalFlags_InheritFromPriorityPlan(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)

	// Seed a priority_plan in storage
	planID := "PRI-TEST-INHERIT-001"
	seedPlan := map[string]any{
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyID:             planID,
		objects.FieldKeyTitle:          "Test Priority Plan",
		objects.FieldKeyDescription:    "Valid priority plan description for testing inheritance",
		objects.FieldKeyStatus:         "in_progress",
		objects.FieldKeyWorkstreamRefs: []string{"WS-INHERIT-001"},
		objects.FieldKeyGoalRefs:       []string{"GOAL-INHERIT-001"},
		objects.FieldKeyNamespaceID:    "zqk:kernel",
		objects.FieldKeySchemaVersion:  "2.0.0",
	}

	sp, err := storage.NewFileObjectStorage(testRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := pkgctx.WithPromoteOnCreate(context.Background())
	if err := sp.Create(ctx, secCtx, seedPlan); err != nil {
		t.Fatalf("seed priority plan: %v", err)
	}

	var buf bytes.Buffer
	cmdCtx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(cmdCtx)
	cmd.SetArgs([]string{"backlog_item", "--title", "Child BLI", "--plan", planID})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new backlog_item failed: %v", err)
	}

	obj := readLatestDraft(t, testRoot, objects.KindBacklogItem)
	if planRef, _ := obj[objects.FieldKeyPriorityPlanRef].(string); planRef != planID {
		t.Fatalf("expected priority_plan_ref %q, got %q", planID, planRef)
	}
	wsRefs := toStringSlice(obj[objects.FieldKeyWorkstreamRefs])
	if !slices.Contains(wsRefs, "WS-INHERIT-001") {
		t.Fatalf("expected inherited workstream_refs to contain WS-INHERIT-001, got %v", wsRefs)
	}
	goalRefs := toStringSlice(obj[objects.FieldKeyGoalRefs])
	if !slices.Contains(goalRefs, "GOAL-INHERIT-001") {
		t.Fatalf("expected inherited goal_refs to contain GOAL-INHERIT-001, got %v", goalRefs)
	}
}

func TestNew_RelationalFlags_InvariantsForbiddenFieldsFiltered(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	// Goal must reject unsupported --plan and --criteria flags loudly (#1346)
	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"goal", "--title", "Timeless Strategic Compass", "--plan", "PRI-001", "--criteria", "CRIT-001"})
	if err := cmd.Execute(); err == nil {
		t.Fatalf("expected error passing --plan/--criteria to goal, got nil")
	}

	// Requirement must reject unsupported --plan flag loudly (#1346)
	buf.Reset()
	cmd = NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"requirement", "--title", "Timeless Feature Contract", "--plan", "PRI-001"})
	if err := cmd.Execute(); err == nil {
		t.Fatalf("expected error passing --plan to requirement, got nil")
	}

	// Ensure neither rejected call created an orphan draft
	if drafts, _ := storage.ListObjectDraftPlaneIDs(testRoot, objects.KindGoal); len(drafts) != 0 {
		t.Fatalf("expected no goal draft on rejected flags, got %v", drafts)
	}
	if drafts, _ := storage.ListObjectDraftPlaneIDs(testRoot, objects.KindRequirement); len(drafts) != 0 {
		t.Fatalf("expected no requirement draft on rejected flags, got %v", drafts)
	}
}

const (
	relFlagsTestReqID  = "REQ-RELFLAGS-001"
	relFlagsTestGoalID = "GOAL-RELFLAGS-001"
)

// Negative boundary & inverse link: criteria refuse requirement_refs
// (requirements own criteria_refs), so `zqk new criteria --req <REQ>` must NOT
// persist requirement_refs onto the criteria draft, and instead must append
// the minted criteria ID into the target requirement's criteria_refs (#1346).
func TestNewCriteria_ReqFlagDoesNotPersistForbiddenRequirementRefs(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)

	sp, err := storage.NewFileObjectStorage(testRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	seedReq := map[string]any{
		objects.FieldKeyKind:        objects.KindRequirement,
		objects.FieldKeyID:          relFlagsTestReqID,
		objects.FieldKeyTitle:       "Parent Requirement For Criteria",
		objects.FieldKeyDescription: "Substantive requirement description for testing inverse criteria linking.",
		objects.FieldKeyStatus:      objects.ObjectStatusConceptual,
	}
	if err := sp.Create(context.Background(), secCtx, seedReq); err != nil {
		t.Fatalf("seed requirement: %v", err)
	}
	seedDraftTarget(t, testRoot, objects.KindGoal, relFlagsTestGoalID)

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{objects.KindCriteria, "--title", "Forbidden Ref Crit", "--description", "Substantive criteria description for requirement link", "--req", relFlagsTestReqID, "--goal", relFlagsTestGoalID})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new criteria failed: %v", err)
	}

	obj := readLatestDraft(t, testRoot, objects.KindCriteria)
	critID, _ := obj[objects.FieldKeyID].(string)
	if refs, has := obj[objects.FieldKeyRequirementRefs]; has {
		t.Fatalf("criteria must not declare requirement_refs, got %v", refs)
	}
	if goalRefs := toStringSlice(obj[objects.FieldKeyGoalRefs]); !slices.Contains(goalRefs, relFlagsTestGoalID) {
		t.Fatalf("expected criteria goal_refs to contain %s, got %v", relFlagsTestGoalID, goalRefs)
	}

	updatedReq, err := sp.Read(context.Background(), secCtx, relFlagsTestReqID)
	if err != nil {
		t.Fatalf("read updated requirement: %v", err)
	}
	if critRefs := toStringSlice(updatedReq[objects.FieldKeyCriteriaRefs]); !slices.Contains(critRefs, critID) {
		t.Fatalf("expected requirement %s criteria_refs to contain %s, got %v", relFlagsTestReqID, critID, critRefs)
	}
}

// Operational proof (#1346): `zqk new criteria --bli <BLI-id>` links the newly
// minted criteria ID into the target BLI's criteria_refs instead of silently ignoring --bli.
func TestNewCriteria_BliFlagLinksCriteriaToBacklogItem(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)

	sp, err := storage.NewFileObjectStorage(testRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	bliID := "BLI-RELFLAGS-CRIT-001"
	seedBLI := map[string]any{
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyID:          bliID,
		objects.FieldKeyTitle:       "Target BLI For Criteria Linking",
		objects.FieldKeyDescription: "Substantive backlog item description for testing criteria --bli link.",
		objects.FieldKeyStatus:      objects.ObjectStatusConceptual,
	}
	if err := sp.Create(context.Background(), secCtx, seedBLI); err != nil {
		t.Fatalf("seed backlog_item: %v", err)
	}

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{
		objects.KindCriteria,
		"--title", "BLI Linked Criteria",
		"--description", "Criteria linked inversely to target backlog item via --bli flag.",
		"--bli", bliID,
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new criteria --bli failed: %v", err)
	}

	critObj := readLatestDraft(t, testRoot, objects.KindCriteria)
	critID, _ := critObj[objects.FieldKeyID].(string)
	if critID == "" {
		t.Fatal("expected non-empty minted criteria ID")
	}

	updatedBLI, err := sp.Read(context.Background(), secCtx, bliID)
	if err != nil {
		t.Fatalf("read updated BLI: %v", err)
	}
	critRefs := toStringSlice(updatedBLI[objects.FieldKeyCriteriaRefs])
	if !slices.Contains(critRefs, critID) {
		t.Fatalf("expected BLI %s criteria_refs to contain %s, got %v", bliID, critID, critRefs)
	}
}

// Negative boundary (#1346): passing any unsupported link flag for a kind fails
// loudly with a clear validation error instead of silently succeeding as a no-op.
func TestNew_UnsupportedLinkFlagReturnsValidationError(t *testing.T) {
	_ = setupRelationalFlagsTestEnv(t)

	cases := []struct {
		name     string
		args     []string
		wantFlag string
	}{
		{
			name:     "goal with --plan",
			args:     []string{objects.KindGoal, "--title", "Goal With Plan", "--plan", "PRI-001"},
			wantFlag: "--plan",
		},
		{
			name:     "goal with --criteria",
			args:     []string{objects.KindGoal, "--title", "Goal With Crit", "--criteria", "CRIT-001"},
			wantFlag: "--criteria",
		},
		{
			name:     "requirement with --plan",
			args:     []string{objects.KindRequirement, "--title", "Req With Plan", "--plan", "PRI-001"},
			wantFlag: "--plan",
		},
		{
			name:     "priority_plan with --bli",
			args:     []string{objects.KindPriorityPlan, "--title", "Plan With BLI", "--bli", "BLI-001"},
			wantFlag: "--bli",
		},
		{
			name:     "criteria with --plan",
			args:     []string{objects.KindCriteria, "--title", "Crit With Plan", "--plan", "PRI-001"},
			wantFlag: "--plan",
		},
		{
			name:     "workstream with --bli",
			args:     []string{objects.KindWorkstream, "--title", "WS With BLI", "--bli", "BLI-001"},
			wantFlag: "--bli",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
			cmd := NewNewCmd()
			cmd.SetContext(ctx)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
			if !slices.Contains([]bool{true}, len(err.Error()) > 0) || !containsAll(err.Error(), tc.wantFlag, "not supported for kind") {
				t.Fatalf("expected error mentioning %s and 'not supported for kind', got: %v", tc.wantFlag, err)
			}
		})
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if len(sub) > 0 && !containsSubstring(s, sub) {
			return false
		}
	}
	return true
}

func containsSubstring(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexString(s, sub) >= 0)
}

func indexString(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// Operational proof: lineage flags persist on test_case drafts via the
// generic `new object` path, without duplicate refs.
func TestNewObjectTestCase_ReqFlagPersistsRequirementRefs(t *testing.T) {
	testRoot := setupRelationalFlagsTestEnv(t)
	seedDraftTarget(t, testRoot, objects.KindRequirement, relFlagsTestReqID)

	var buf bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)

	cmd := NewNewCmd()
	cmd.SetContext(ctx)
	cmd.SetArgs([]string{"object", objects.KindTestCase, "--title", "Lineage TC", "--req", relFlagsTestReqID})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("new object test_case failed: %v", err)
	}

	obj := readLatestDraft(t, testRoot, objects.KindTestCase)
	reqRefs := toStringSlice(obj[objects.FieldKeyRequirementRefs])
	if len(reqRefs) != 1 || reqRefs[0] != relFlagsTestReqID {
		t.Fatalf("expected requirement_refs=[%s] (no duplicates), got %v", relFlagsTestReqID, reqRefs)
	}
}

// Regression (#2703): `zqk new <kind> --help` only advertises relational link
// flags supported by that kind, while runtime validation errors list the
// supported link flags and point to `object ref add`.
func TestNewKindHelp_HidesUnsupportedRelationalFlags(t *testing.T) {
	cases := []struct {
		kind      string
		wantShown []string
		wantHid   []string
	}{
		{
			kind:      objects.KindWorkstream,
			wantShown: nil,
			wantHid:   []string{"--plan", "--req", "--goal", "--bli", "--criteria"},
		},
		{
			kind:      objects.KindGoal,
			wantShown: nil,
			wantHid:   []string{"--plan", "--req", "--goal", "--bli", "--criteria"},
		},
		{
			kind:      objects.KindRequirement,
			wantShown: []string{"--goal", "--criteria"},
			wantHid:   []string{"--plan", "--req", "--bli"},
		},
		{
			kind:      objects.KindBacklogItem,
			wantShown: []string{"--plan", "--req", "--goal", "--criteria"},
			wantHid:   []string{"--bli"},
		},
		{
			kind:      objects.KindCriteria,
			wantShown: []string{"--req", "--goal", "--bli"},
			wantHid:   []string{"--plan", "--criteria"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			var out bytes.Buffer
			cmd := NewNewCmd()
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{tc.kind, "--help"})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("new %s --help failed: %v", tc.kind, err)
			}
			helpText := out.String()
			for _, f := range tc.wantShown {
				if !containsSubstring(helpText, f+" string") {
					t.Errorf("expected %s --help to show supported flag %s\n%s", tc.kind, f, helpText)
				}
			}
			for _, f := range tc.wantHid {
				if containsSubstring(helpText, f+" string") {
					t.Errorf("expected %s --help to hide unsupported flag %s\n%s", tc.kind, f, helpText)
				}
			}
		})
	}
}

func TestNew_UnsupportedLinkFlagErrorListsSupportedFlags(t *testing.T) {
	_ = setupRelationalFlagsTestEnv(t)

	cases := []struct {
		name     string
		args     []string
		wantSubs []string
	}{
		{
			name:     "requirement with --plan lists supported flags",
			args:     []string{objects.KindRequirement, "--title", "Req", "--plan", "PRI-001"},
			wantSubs: []string{"--plan", "not supported for kind", "--goal, --criteria", "object ref add"},
		},
		{
			name:     "workstream with --goal notes no link flags supported",
			args:     []string{objects.KindWorkstream, "--title", "WS", "--goal", "GOAL-001"},
			wantSubs: []string{"--goal", "not supported for kind", "no relational link flags supported", "object ref add"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
			cmd := NewNewCmd()
			cmd.SetContext(ctx)
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !containsAll(err.Error(), tc.wantSubs...) {
				t.Fatalf("expected error to contain %v, got: %v", tc.wantSubs, err)
			}
		})
	}
}
