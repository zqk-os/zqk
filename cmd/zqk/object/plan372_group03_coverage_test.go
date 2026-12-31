package object

import (
	"bytes"
	stdctx "context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objectget"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newPlan372TestEnv(t *testing.T) (string, storage.ObjectStorageProvider, *pkgctx.SecurityContext, stdctx.Context) {
	t.Helper()
	projectRoot, provider, secCtx, cleanup := setupInProcessTestContext(t)
	t.Cleanup(cleanup)
	return projectRoot, provider, secCtx, storage.WithCLIOperation(stdctx.Background())
}

func plan372BLI(id, title string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         title,
		objects.FieldKeyDescription:   "Plan 372 Group 03 test backlog item description",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
}

func TestPlan372Group03_DeactivateVisionCascadeAndErrors(t *testing.T) {
	projectRoot, provider, secCtx, ctx := newPlan372TestEnv(t)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID: "MIS-DEACT-001", objects.FieldKeyKind: objects.KindMission,
		objects.FieldKeyTitle: "Mission Deact", objects.FieldKeyDescription: "Mission description for deactivation test",
		"mission_statement": "Mission statement for deactivation test", objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusActive)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID: "VIS-DEACT-001", objects.FieldKeyKind: objects.KindVision,
		objects.FieldKeyTitle: "Vision Deact", objects.FieldKeyDescription: "Vision description for deactivation test",
		"narrative": "Vision narrative for deactivation test", objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyMissionRefs:   []string{"MIS-DEACT-001"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusActive)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID: "GOAL-DEACT-001", objects.FieldKeyKind: objects.KindGoal,
		objects.FieldKeyTitle: "Goal Deact", objects.FieldKeyDescription: "Goal description for deactivation test",
		objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyVisionRef: "VIS-DEACT-001",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusActive)

	if err := runDeactivate(&cobra.Command{}, nil); err == nil || !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("expected 1-arg error, got %v", err)
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "deactivate", "VIS-MISSING-404"); err == nil {
		t.Fatal("expected missing vision error")
	}
	out, err := executeObjectCommand(t, projectRoot, provider, "deactivate", "VIS-DEACT-001")
	if err != nil || !strings.Contains(out, "VIS-DEACT-001") {
		t.Fatalf("vision deactivate failed: err=%v out=%s", err, out)
	}
	if obj, rErr := provider.Read(ctx, secCtx, "GOAL-DEACT-001"); rErr != nil || obj[objects.FieldKeyStatus] == objects.ObjectStatusActive {
		t.Fatalf("expected cascaded goal deactivation, err=%v status=%v", rErr, obj[objects.FieldKeyStatus])
	}
}

func TestPlan372Group03_ParseDraftPlaneCLIFlags(t *testing.T) {
	allFlags := []string{"dry-run", "all", "kind", "id-prefix", "status", "older-than", "max"}
	buildCmd := func(omit string) *cobra.Command {
		c := &cobra.Command{}
		for _, name := range allFlags {
			if name == omit {
				continue
			}
			switch name {
			case "dry-run", "all":
				c.Flags().Bool(name, false, "")
			case "max":
				c.Flags().Int(name, 0, "")
			default:
				c.Flags().String(name, "", "")
			}
		}
		return c
	}
	for _, omit := range allFlags {
		if _, err := parseDraftPlaneCLIFlags(buildCmd(omit)); err == nil {
			t.Errorf("expected error when flag %q is missing", omit)
		}
	}
	badDur := buildCmd("")
	if err := badDur.Flags().Set("older-than", "not-a-duration"); err != nil {
		t.Fatalf("set older-than: %v", err)
	}
	if _, err := parseDraftPlaneCLIFlags(badDur); err == nil || !strings.Contains(err.Error(), "invalid --older-than") {
		t.Fatalf("expected invalid duration error, got %v", err)
	}
	good := buildCmd("")
	for k, v := range map[string]string{
		"dry-run": "true", "all": "true", "kind": "backlog_item",
		"id-prefix": "BLI-", "status": "draft", "older-than": "2h", "max": "7",
	} {
		if err := good.Flags().Set(k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
	}
	parsed, err := parseDraftPlaneCLIFlags(good)
	if err != nil || !parsed.dryRun || !parsed.matchOpts.All || parsed.matchOpts.OlderThan != 2*time.Hour || parsed.matchOpts.Max != 7 {
		t.Fatalf("unexpected parsed flags: %+v err=%v", parsed, err)
	}
}

func TestPlan372Group03_DraftSweepDryRunAndForceApply(t *testing.T) {
	projectRoot, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	cases := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"invalid_older_than", []string{"draft", "sweep", "--older-than", "bad"}, true},
		{"dry_run_ok", []string{"draft", "sweep", "--dry-run"}, false},
		{"apply_without_all_or_filter", []string{"draft", "sweep", "--dry-run=false", "--force"}, true},
		{"apply_force_all_ok", []string{"draft", "sweep", "--dry-run=false", "--force", "--all"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := executeObjectCommand(t, projectRoot, provider, tc.args...)
			if (err != nil) != tc.wantErr {
				t.Fatalf("%s: err=%v, wantErr=%v", tc.name, err, tc.wantErr)
			}
		})
	}
}

func TestPlan372Group03_DraftPromoteTeleologyAndGates(t *testing.T) {
	projectRoot, provider, _, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	cfgDir := filepath.Join(projectRoot, "config")
	if err := fileutil.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	cfgYAML := "teleology:\n  enabled: true\n  in_scope:\n    - kernel\n  prohibited:\n    - crypto_mining\n  strict_enforcement: true\n"
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "zqk.yaml"), []byte(cfgYAML), 0600); err != nil {
		t.Fatalf("write zqk.yaml: %v", err)
	}
	draftPath := storage.ObjectDraftPlanePath(projectRoot, objects.KindBacklogItem, "BLI-DRIFT-001")
	if err := fileutil.MkdirAll(filepath.Dir(draftPath), 0755); err != nil {
		t.Fatalf("mkdir draftDir: %v", err)
	}
	if err := fileutil.WriteFile(draftPath, []byte("id: BLI-DRIFT-001\nkind: backlog_item\ntitle: crypto_mining bot\ndescription: crypto_mining\nstatus: draft\n"), 0600); err != nil {
		t.Fatalf("write draft: %v", err)
	}
	badYAML := storage.ObjectDraftPlanePath(projectRoot, objects.KindBacklogItem, "BLI-BAD-002")
	if err := fileutil.MkdirAll(filepath.Dir(badYAML), 0755); err != nil {
		t.Fatalf("mkdir badYAML dir: %v", err)
	}
	if err := fileutil.WriteFile(badYAML, []byte(":\n  - [unclosed"), 0600); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	rej := collectDraftTeleologyRejections(projectRoot, []storage.ObjectDraftPlaneCandidate{
		{ID: "BLI-EMPTY", Path: ""},
		{ID: "BLI-MISSING", Path: filepath.Join(filepath.Dir(draftPath), "missing.yaml")},
		{ID: "BLI-BAD-002", Path: badYAML},
		{ID: "BLI-DRIFT-001", Path: draftPath},
	})
	if len(rej) != 1 || rej["BLI-DRIFT-001"] == nil {
		t.Fatalf("expected 1 teleology rejection, got %+v", rej)
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "draft", "promote", "--older-than", "bad"); err == nil {
		t.Fatal("expected invalid older-than error")
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "draft", "promote", "--dry-run=false"); err == nil {
		t.Fatal("expected apply gate error")
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "draft", "promote", "--dry-run=false", "--all"); err == nil {
		t.Fatal("expected teleological refusal error")
	}
}

func TestPlan372Group03_DraftPromoteBatchFallback(t *testing.T) {
	projectRoot, provider, secCtx, ctx := newPlan372TestEnv(t)

	storage.CreateCASVisible(t, provider, ctx, secCtx, plan372BLI("BLI-PR-001", "Already promoted"), "originated")
	cmd := NewDraftPromoteCmd()
	var out bytes.Buffer
	cmdCtx := pkgctx.WithCommandOutputWriter(setTestCLIContext(t, cmd, projectRoot, provider), &out)
	cmd.SetContext(cmdCtx)

	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("new processor: %v", err)
	}
	cands := []map[string]any{
		{objects.FieldKeyID: "BLI-PR-001", objects.FieldKeyKind: objects.KindBacklogItem},
		{objects.FieldKeyID: "BLI-NOEXIST-999", objects.FieldKeyKind: objects.KindBacklogItem},
	}
	promoted, failed := executeDraftPromoteBatches(cmd, proc, nil, []string{"BLI-PR-001", "BLI-NOEXIST-999"}, cands, nil)
	if len(promoted) != 1 || promoted[0] != "BLI-PR-001" || len(failed) != 1 || failed[0].ID != "BLI-NOEXIST-999" {
		t.Fatalf("unexpected batch fallback result: promoted=%v failed=%v", promoted, failed)
	}
	st := newDraftPromoteBatchState(projectRoot, nil, cands, nil)
	if got := st.resolveKind("BLI-INFER-1"); got != objects.KindBacklogItem {
		t.Fatalf("resolveKind inferred %q, want backlog_item", got)
	}
}

func newPlan372Processor(t *testing.T) *cli.Processor {
	t.Helper()
	projectRoot, provider, _, cleanup := setupInProcessTestContext(t)
	t.Cleanup(cleanup)
	cmd := &cobra.Command{}
	cmd.SetContext(setTestCLIContext(t, cmd, projectRoot, provider))
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("new processor: %v", err)
	}
	return proc
}

func TestPlan372Group03_ChildRollupOverlayBoundaries(t *testing.T) {
	applyChildRollupOverlay(nil, nil)
	proc := newPlan372Processor(t)
	applyChildRollupOverlay(proc, map[string]any{objects.FieldKeyKind: objects.KindMilestone})

	milObj := map[string]any{
		objects.FieldKeyID:                             "MIL-EMPTY-001",
		objects.FieldKeyKind:                           objects.KindMilestone,
		"milestone_percent_complete_via_criteria_refs": 42.0,
	}
	applyChildRollupOverlay(proc, milObj)
	if milObj["milestone_percent_complete_via_criteria_refs"] != 42.0 {
		t.Fatalf("expected existing compat field preserved, got %v", milObj["milestone_percent_complete_via_criteria_refs"])
	}
	applyChildRollupOverlay(&cli.Processor{}, milObj)
	planObj := map[string]any{objects.FieldKeyID: "PRI-EMPTY-001", objects.FieldKeyKind: objects.KindPriorityPlan}
	applyChildRollupOverlay(proc, planObj)
	if _, ok := planObj["priority_plan_complete"]; !ok {
		t.Fatalf("expected priority_plan_complete populated, got %v", planObj)
	}
}

func TestPlan372Group03_GetObjectViewHelpers(t *testing.T) {
	if view, hyd, err := resolveGetViewAndHydration(nil); err != nil || view != objectget.ViewDefault || hyd != objectget.HydrationUnspecified {
		t.Fatalf("nil cmd: view=%q hyd=%v err=%v", view, hyd, err)
	}
	badTypeCmd := &cobra.Command{}
	badTypeCmd.Flags().Int("view", 1, "")
	if _, _, err := resolveGetViewAndHydration(badTypeCmd); err == nil {
		t.Fatal("expected flag type error for int --view")
	}
	badHydCmd := &cobra.Command{}
	badHydCmd.Flags().String("view", objectget.ViewMilestoneProgressReport, "")
	badHydCmd.Flags().String("link-hydration", "bogus", "")
	if _, _, err := resolveGetViewAndHydration(badHydCmd); err == nil {
		t.Fatal("expected invalid link-hydration error")
	}
	badViewCmd := &cobra.Command{}
	badViewCmd.Flags().String("view", "unknown_view", "")
	if _, _, err := resolveGetViewAndHydration(badViewCmd); err == nil {
		t.Fatal("expected unknown view error")
	}

	sample := map[string]any{objects.FieldKeyID: "MIL-1", objects.FieldKeyKind: objects.KindMilestone, "extra": "kept"}
	if got := applyObjectViewProjection(objectget.ViewDefault, sample); got["extra"] != "kept" {
		t.Fatalf("default view should return full object, got %v", got)
	}
	if got := applyObjectViewProjection("custom_unknown", sample); got["extra"] != "kept" {
		t.Fatalf("unknown view should return full object, got %v", got)
	}
	if got := applyObjectViewProjection(objectget.ViewMilestoneCompletionReport, sample); got["extra"] != nil {
		t.Fatalf("completion view should project fields, got %v", got)
	}
	if got := applyObjectViewProjection(objectget.ViewMilestoneProgressReport, sample); got["extra"] != nil {
		t.Fatalf("progress view should project fields, got %v", got)
	}
	proc := newPlan372Processor(t)
	applyObjectGetOverlays(proc, sample, objectget.ViewMilestoneCompletionReport, objectget.HydrationUnspecified)
	if _, ok := sample["child_rollup"]; !ok {
		t.Fatalf("expected child_rollup overlay applied, got %v", sample)
	}
}

type moveSuccessProvider struct{ storage.ObjectStorageProvider }

func (m moveSuccessProvider) Move(_ stdctx.Context, _ *pkgctx.SecurityContext, _ string, _ string, _ bool) error {
	return nil
}

func TestPlan372Group03_MoveCommandDryRunApplyAndErrors(t *testing.T) {
	projectRoot, provider, secCtx, ctx := newPlan372TestEnv(t)

	storage.CreateCASVisible(t, provider, ctx, secCtx, plan372BLI("BLI-MOVE-001", "Moveable BLI"), "originated")
	for _, tc := range []struct {
		name    string
		args    []string
		prov    storage.ObjectStorageProvider
		wantErr bool
		want    string
	}{
		{"empty_kind", []string{"move", "BLI-MOVE-001", "--kind", ""}, provider, true, ""},
		{"invalid_kind", []string{"move", "BLI-MOVE-001", "--kind", "bogus_kind"}, provider, true, ""},
		{"apply_missing", []string{"move", "BLI-404", "--kind", "technical_debt"}, provider, true, ""},
		{"apply_ok", []string{"move", "BLI-MOVE-001", "--kind", "technical_debt", "--update-references"}, moveSuccessProvider{provider}, false, "moved successfully"},
	} {
		out, err := executeObjectCommand(t, projectRoot, tc.prov, tc.args...)
		if (err != nil) != tc.wantErr || (tc.want != "" && !strings.Contains(out, tc.want)) {
			t.Fatalf("%s: err=%v wantErr=%v out=%s", tc.name, err, tc.wantErr, out)
		}
	}
	for _, id := range []string{"BLI-404", "BLI-MOVE-001"} {
		cmd := NewMoveCmd()
		cmd.Flags().Bool("dry-run", true, "")
		if err := cmd.Flags().Set("kind", "technical_debt"); err != nil {
			t.Fatalf("set kind: %v", err)
		}
		var out bytes.Buffer
		cmd.SetContext(pkgctx.WithCommandOutputWriter(setTestCLIContext(t, cmd, projectRoot, provider), &out))
		err := runMove(cmd, []string{id})
		if (id == "BLI-404" && err == nil) || (id == "BLI-MOVE-001" && (err != nil || !strings.Contains(out.String(), "Would move object"))) {
			t.Fatalf("dry-run %s: err=%v out=%s", id, err, out.String())
		}
	}
}

func TestPlan372Group03_InspectTUIModalAndEditDelete(t *testing.T) {
	_, provider, secCtx, ctx := newPlan372TestEnv(t)
	storage.CreateCASVisible(t, provider, ctx, secCtx, plan372BLI("BLI-TUI-G03", "Inspect TUI Target"), "originated")

	m := NewInspectTUIModel(ctx, objects.KindBacklogItem, nil, nil, "", true, provider, secCtx, nil)
	m.openPolicyStudioModal(true)
	for _, k := range [][]byte{[]byte("j"), []byte("k"), {27, '[', 'B'}, {27, '[', 'A'}, []byte("t"), []byte("c")} {
		m.HandleInput(k)
	}
	m.moveDSLSuggestionCursor('B')
	m.moveDSLSuggestionCursor('A')
	m.applyDSLSuggestion()
	m.DSLInputBuffer = "status == \"planned\""
	m.commitDSLEditBuffer()
	m.HandleInput([]byte("q"))

	m.SelectedIndex = 0
	m.SecCtx = &pkgctx.SecurityContext{}
	m.executeEditObject()
	m.executeDeleteObject()

	m.SecCtx = pkgctx.NewSecurityContext("ACC-ADMIN", []string{"admin"}, []string{"read:*", "write:*", "delete:*", "delete:core"})
	m.executeEditObject()
	if !strings.Contains(m.StatusMessage, "updated") {
		t.Fatalf("expected updated status, got %q", m.StatusMessage)
	}
	m.Ctx = pkgctx.WithAllowCoreObjectDelete(ctx)
	m.executeDeleteObject()
	if !strings.Contains(m.StatusMessage, "Object deleted from CAS") {
		t.Fatalf("expected deleted status, got %q", m.StatusMessage)
	}
}

func TestPlan372Group03_InspectTUICycleAndActions(t *testing.T) {
	_, provider, secCtx, ctx := newPlan372TestEnv(t)
	storage.CreateCASVisible(t, provider, ctx, secCtx, plan372BLI("BLI-TUI-ACT", "Inspect Action Target"), "originated")

	m := NewInspectTUIModel(ctx, objects.KindBacklogItem, nil, nil, "", true, provider, secCtx, nil)
	for _, p := range []string{"pro", "jedi", "other"} {
		m.SetEditorProfile(p)
	}
	m.CycleEditorProfile()
	m.CycleEditorProfile()
	m.CycleEditorProfile()
	m.CycleKind(true)
	m.CycleKind(false)
	m.CycleFilter()
	m.CycleSort()

	m.FilterPill = "all"
	m.RefreshObjects()
	m.SelectedIndex = 0
	m.executeClaimToggle()
	m.executeStatusTransition()
	items := m.prepareActionItems()
	if len(items) == 0 {
		t.Fatal("expected action items")
	}
	m.ActionIndex = 0
	m.executeCurrentAction()
}

func TestPlan372Group03_InspectTUINavigationAndActions(t *testing.T) {
	_, provider, secCtx, ctx := newPlan372TestEnv(t)
	storage.CreateCASVisible(t, provider, ctx, secCtx, plan372BLI("BLI-TUI-NAV1", "Nav One"), "originated")
	storage.CreateCASVisible(t, provider, ctx, secCtx, plan372BLI("BLI-TUI-NAV2", "Nav Two"), "originated")

	m := NewInspectTUIModel(ctx, objects.KindBacklogItem, nil, nil, "id", true, provider, secCtx, nil)

	for _, k := range [][]byte{
		[]byte("j"), []byte("k"), []byte("G"), []byte("g"), {27, '[', 'B'}, {27, '[', 'A'},
		{27, '[', 'C'}, {27, '[', 'D'}, []byte("/"), []byte("a"), {127}, {13},
		[]byte("a"), []byte("j"), []byte("k"), []byte("c"), []byte("a"), []byte("t"),
		{13}, []byte("j"), []byte("k"), []byte("c"), []byte("x"), {9}, {127}, {27}, []byte("q"),
	} {
		m.HandleInput(k)
	}
	m.PolicyStudioOpen = false
	m.ActionPaletteOpen = false
	m.DetailModalOpen = true
	m.HandleInput([]byte("j"))
	m.HandleInput([]byte("q"))
	if err := RunInspectTUI(&cobra.Command{}, objects.KindBacklogItem, nil, nil, "", true, provider, ctx, secCtx, nil); err != nil {
		t.Fatalf("RunInspectTUI non-tty failed: %v", err)
	}
}
