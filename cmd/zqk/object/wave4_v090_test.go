package object

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestWorkstream_IncompleteDraftUpdateAndRefAddNeverDeadlock verifies #1347:
// an incomplete draft workstream missing both owner_ref and entry_point can be
// incrementally repaired via `object update` + `object ref add` without deadlocking.
func TestWorkstream_IncompleteDraftUpdateAndRefAddNeverDeadlock(t *testing.T) {
	env := SetupTestEnvironment(t)
	projectRoot := env.TestRoot

	stor, err := storage.NewFileObjectStorage(projectRoot)
	if err != nil {
		t.Fatalf("init storage: %v", err)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	// Seed ACC-SYSTEM account in CAS so `object ref add <WS> ACC-SYSTEM` resolves it.
	acct := map[string]any{
		objects.FieldKeyID:          "ACC-SYSTEM",
		objects.FieldKeyKind:        objects.KindAccount,
		objects.FieldKeyTitle:       "System Account",
		objects.FieldKeyDescription: "Built-in system account for workstream ownership.",
		objects.FieldKeyStatus:      "active",
	}
	_ = stor.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, acct)

	// Write a raw incomplete draft workstream missing BOTH owner_ref and entry_point.
	wsID := "WS-DEADLOCK-TEST-001"
	wsDraft := map[string]any{
		objects.FieldKeyID:          wsID,
		objects.FieldKeyKind:        objects.KindWorkstream,
		objects.FieldKeyTitle:       "Incomplete Draft Workstream",
		objects.FieldKeyDescription: "Substantive description for testing workstream repair deadlock fix.",
		objects.FieldKeyStatus:      "conceptual",
	}
	wsPath := storage.ObjectDraftPlanePath(projectRoot, objects.KindWorkstream, wsID)
	if err := fileutil.MkdirAll(filepath.Dir(wsPath), 0755); err != nil {
		t.Fatalf("mkdir draft dir: %v", err)
	}
	raw, err := yaml.Marshal(wsDraft)
	if err != nil {
		t.Fatalf("marshal draft: %v", err)
	}
	if err := fileutil.WriteFile(wsPath, raw, 0644); err != nil {
		t.Fatalf("write draft: %v", err)
	}

	// Step 1: `object update <WS> --field entry_point=...` must NOT fail due to missing owner_ref.
	var updOut bytes.Buffer
	updCmd := NewUpdateCmd()
	updCmd.SetOut(&updOut)
	updCmd.SetErr(&updOut)
	updCmd.SetArgs([]string{wsID, "--field", "entry_point=docs/workstreams/deadlock.md"})
	if err := updCmd.Execute(); err != nil {
		t.Fatalf("object update entry_point on incomplete draft deadlocked: %v", err)
	}

	// Step 2: `object ref add <WS> ACC-SYSTEM` must resolve to owner_ref and succeed.
	var refOut bytes.Buffer
	refCmd := NewRefAddCmd()
	refCmd.SetOut(&refOut)
	refCmd.SetErr(&refOut)
	refCmd.SetArgs([]string{wsID, "ACC-SYSTEM"})
	if err := refCmd.Execute(); err != nil {
		t.Fatalf("object ref add ACC-SYSTEM on draft workstream failed: %v", err)
	}

	updated, err := stor.Read(ctx, secCtx, wsID)
	if err != nil {
		t.Fatalf("read repaired workstream: %v", err)
	}
	if got, _ := updated[objects.FieldKeyOwnerRef].(string); got != "ACC-SYSTEM" {
		t.Fatalf("expected owner_ref=ACC-SYSTEM, got %q", got)
	}
	if got, _ := updated[objects.FieldKeyEntryPoint].(string); got != "docs/workstreams/deadlock.md" {
		t.Fatalf("expected entry_point=docs/workstreams/deadlock.md, got %q", got)
	}
}

// TestDraftPromote_AllAppliesWithoutExplicitDryRunFalse verifies #1348 (a):
// `object draft promote --all` actually promotes drafts without requiring `--dry-run=false`,
// while `object draft promote --all --dry-run` still previews without mutating.
func TestDraftPromote_AllAppliesWithoutExplicitDryRunFalse(t *testing.T) {
	env := SetupTestEnvironment(t)
	projectRoot := env.TestRoot

	stor, err := storage.NewFileObjectStorage(projectRoot)
	if err != nil {
		t.Fatalf("init storage: %v", err)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	critID := "CRIT-DRAFT-PROMOTE-ALL-001"
	crit := map[string]any{
		objects.FieldKeyID:          critID,
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Draft Promote All Verification Criteria",
		objects.FieldKeyDescription: "Substantive description verifying object draft promote --all applies.",
		"category":                  "functional",
		objects.FieldKeyStatus:      "conceptual",
	}
	if err := stor.Create(ctx, secCtx, crit); err != nil {
		t.Fatalf("create draft criteria: %v", err)
	}

	// 1. Explicit --dry-run --all must remain a dry-run.
	var dryOut bytes.Buffer
	dryCmd := NewDraftPromoteCmd()
	dryCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &dryOut))
	dryCmd.SetOut(&dryOut)
	dryCmd.SetErr(&bytes.Buffer{})
	dryCmd.SetArgs([]string{"--all", "--dry-run", "-f", "json"})
	if err := dryCmd.Execute(); err != nil {
		t.Fatalf("draft promote --all --dry-run failed: %v", err)
	}
	if !storage.IsDraftPlaneOnly(projectRoot, objects.KindCriteria, critID) {
		t.Fatalf("expected %s to remain draft-only after --dry-run --all", critID)
	}

	// 2. `--all` without explicit `--dry-run` must apply and materialize to CAS!
	var applyOut bytes.Buffer
	var applyErr bytes.Buffer
	applyCmd := NewDraftPromoteCmd()
	applyCmd.SetContext(pkgctx.WithCommandOutputWriter(ctx, &applyOut))
	applyCmd.SetOut(&applyOut)
	applyCmd.SetErr(&applyErr)
	applyCmd.SetArgs([]string{"--all", "-f", "json"})
	if err := applyCmd.Execute(); err != nil {
		t.Fatalf("draft promote --all failed: %v", err)
	}
	if !storage.CasBackedObjectID(projectRoot, objects.KindCriteria, critID) {
		t.Fatalf("expected %s to be promoted to CAS by `object draft promote --all`", critID)
	}

	// 3. Verify #1348 (b): `-f json` stdout is 100% pure valid JSON (no `✓ Promoted` prefix!).
	stdoutStr := strings.TrimSpace(applyOut.String())
	if strings.Contains(stdoutStr, "✓ Promoted") {
		t.Fatalf("stdout polluted with human progress line in -f json mode:\n%s", stdoutStr)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(stdoutStr), &parsed); err != nil {
		t.Fatalf("stdout is not valid JSON in -f json mode: %v\nraw stdout:\n%s", err, stdoutStr)
	}
	if dryRunVal, ok := parsed["dry_run"].(bool); !ok || dryRunVal {
		t.Fatalf("expected dry_run=false in JSON output, got %v", parsed["dry_run"])
	}
	if promotedVal, ok := parsed["promoted"].(float64); !ok || promotedVal < 1 {
		t.Fatalf("expected promoted >= 1 in JSON output, got %v", parsed["promoted"])
	}
}

// TestCrossPlaneGuard_ConsistentAcrossAllCASStatuses verifies #1348 (c):
// CAS-backed backlog_item objects refuse references to draft-plane milestones consistently
// whether the CAS BLI status is `exploring` (preliminary) or `originated`.
func TestCrossPlaneGuard_ConsistentAcrossAllCASStatuses(t *testing.T) {
	env := SetupTestEnvironment(t)
	projectRoot := env.TestRoot

	stor, err := storage.NewFileObjectStorage(projectRoot)
	if err != nil {
		t.Fatalf("init storage: %v", err)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	// Seed a draft-plane milestone
	milID := "MIL-DRAFT-CROSSPLANE-001"
	mil := map[string]any{
		objects.FieldKeyID:          milID,
		objects.FieldKeyKind:        objects.KindMilestone,
		objects.FieldKeyTitle:       "Draft Milestone For Cross-Plane Guard",
		objects.FieldKeyDescription: "Substantive milestone description residing on draft plane.",
		objects.FieldKeyStatus:      "conceptual",
	}
	if err := stor.Create(ctx, secCtx, mil); err != nil {
		t.Fatalf("create draft milestone: %v", err)
	}
	if !storage.IsDraftPlaneOnly(projectRoot, objects.KindMilestone, milID) {
		t.Fatalf("expected %s to be draft-plane-only", milID)
	}

	// Seed two CAS-backed BLIs: one in `exploring` and one in `originated`.
	for _, tc := range []struct {
		id     string
		status string
	}{
		{id: "BLI-CAS-EXPLORING-001", status: objects.ObjectStatusExploring},
		{id: "BLI-CAS-ORIGINATED-001", status: objects.ObjectStatusOriginated},
	} {
		bli := map[string]any{
			objects.FieldKeyID:          tc.id,
			objects.FieldKeyKind:        objects.KindBacklogItem,
			objects.FieldKeyTitle:       "CAS BLI In Status " + tc.status,
			objects.FieldKeyDescription: "Substantive backlog item description residing in CAS storage.",
			objects.FieldKeyStatus:      tc.status,
		}
		if err := stor.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, bli); err != nil {
			t.Fatalf("create CAS BLI %s: %v", tc.id, err)
		}
		if !storage.CasBackedObjectID(projectRoot, objects.KindBacklogItem, tc.id) {
			t.Fatalf("expected %s to be CAS-backed", tc.id)
		}

		// 1. CLI `object ref add <CAS-BLI> <MIL-draft>` must fail with cross-plane error.
		var outBuf bytes.Buffer
		refCmd := NewRefAddCmd()
		refCmd.SetOut(&outBuf)
		refCmd.SetErr(&outBuf)
		refCmd.SetArgs([]string{tc.id, milID})
		refErr := refCmd.Execute()
		if refErr == nil {
			t.Fatalf("expected `object ref add %s %s` (status=%s) to fail cross-plane check, got nil", tc.id, milID, tc.status)
		}
		if !strings.Contains(refErr.Error(), "cross-plane") {
			t.Fatalf("expected cross-plane error for %s (status=%s), got: %v", tc.id, tc.status, refErr)
		}

		// 2. Direct storage.Update on CAS BLI referencing draft MIL must also fail cross-plane check.
		updErr := stor.Update(ctx, secCtx, tc.id, map[string]any{
			objects.FieldKeyMilestoneRefs: []any{milID},
		})
		if updErr == nil {
			t.Fatalf("expected storage.Update on CAS %s (status=%s) referencing draft %s to fail cross-plane check, got nil", tc.id, tc.status, milID)
		}
		if !strings.Contains(updErr.Error(), "cross-plane") && !strings.Contains(updErr.Error(), "no_draft_plane_refs_from_cas") {
			t.Fatalf("expected cross-plane error from storage.Update for %s (status=%s), got: %v", tc.id, tc.status, updErr)
		}
	}
}

// TestBacklogItemPromote_ConceptualToOriginatedToExploringStaysInCAS verifies the #1348
// post-merge follow-up: promoting a backlog_item from conceptual -> originated -> exploring
// materializes it into CAS (.zqk/process/backlog_items/) and NEVER demotes it back to
// .zqk/object_drafts/.
func TestBacklogItemPromote_ConceptualToOriginatedToExploringStaysInCAS(t *testing.T) {
	env := SetupTestEnvironment(t)
	projectRoot := env.TestRoot

	stor, err := storage.NewFileObjectStorage(projectRoot)
	if err != nil {
		t.Fatalf("init storage: %v", err)
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	bliID := "BLI-PROMOTE-CAS-STAY-001"
	bli := map[string]any{
		objects.FieldKeyID:          bliID,
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyTitle:       "Backlog item stays in CAS across exploring",
		objects.FieldKeyDescription: "Substantive description verifying originated -> exploring does not demote to draft plane.",
		objects.FieldKeyStatus:      objects.ObjectStatusConceptual,
	}
	if err := stor.Create(ctx, secCtx, bli); err != nil {
		t.Fatalf("create conceptual BLI: %v", err)
	}
	if !storage.ObjectDraftPlaneExists(projectRoot, objects.KindBacklogItem, bliID) {
		t.Fatalf("expected conceptual %s to start on draft plane", bliID)
	}

	// Step 1: Promote conceptual -> originated (crosses membrane into CAS).
	var p1Out bytes.Buffer
	p1 := NewPromoteCmd()
	p1.SetOut(&p1Out)
	p1.SetErr(&p1Out)
	p1.SetArgs([]string{bliID})
	if err := p1.Execute(); err != nil {
		t.Fatalf("promote conceptual -> originated failed: %v (out=%s)", err, p1Out.String())
	}
	objAfter1, err := stor.Read(ctx, secCtx, bliID)
	if err != nil {
		t.Fatalf("read after first promote: %v", err)
	}
	if got, _ := objAfter1[objects.FieldKeyStatus].(string); got != objects.ObjectStatusOriginated {
		t.Fatalf("expected status=%q after first promote, got %q", objects.ObjectStatusOriginated, got)
	}
	if !storage.CasBackedObjectID(projectRoot, objects.KindBacklogItem, bliID) {
		t.Fatalf("expected %s to be in CAS after conceptual -> originated", bliID)
	}
	if storage.ObjectDraftPlaneExists(projectRoot, objects.KindBacklogItem, bliID) {
		t.Fatalf("expected %s draft file removed after conceptual -> originated", bliID)
	}

	// Step 2: Promote originated -> exploring (must STAY in CAS, never demote to draft plane).
	var p2Out bytes.Buffer
	p2 := NewPromoteCmd()
	p2.SetOut(&p2Out)
	p2.SetErr(&p2Out)
	p2.SetArgs([]string{bliID})
	if err := p2.Execute(); err != nil {
		t.Fatalf("promote originated -> exploring failed: %v (out=%s)", err, p2Out.String())
	}
	objAfter2, err := stor.Read(ctx, secCtx, bliID)
	if err != nil {
		t.Fatalf("read after second promote: %v", err)
	}
	if got, _ := objAfter2[objects.FieldKeyStatus].(string); got != objects.ObjectStatusExploring {
		t.Fatalf("expected status=%q after second promote, got %q", objects.ObjectStatusExploring, got)
	}
	if !storage.CasBackedObjectID(projectRoot, objects.KindBacklogItem, bliID) {
		t.Fatalf("expected %s to remain in CAS after originated -> exploring", bliID)
	}
	if storage.ObjectDraftPlaneExists(projectRoot, objects.KindBacklogItem, bliID) {
		t.Fatalf("regression (#1348): %s was demoted back to .zqk/object_drafts/ on originated -> exploring", bliID)
	}
}

// TestDraftPromote_HelpTextReflectsBehavior verifies the #1348 post-merge follow-up:
// --dry-run does not misleadingly advertise "(default true)" and --max notes that applying
// still requires a filter or --all.
func TestDraftPromote_HelpTextReflectsBehavior(t *testing.T) {
	t.Parallel()
	cmd := NewDraftPromoteCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--help"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("draft promote --help failed: %v", err)
	}
	helpText := buf.String()
	if strings.Contains(helpText, "(default true)") {
		t.Fatalf("draft promote --help must not claim --dry-run is (default true); got:\n%s", helpText)
	}
	if !strings.Contains(helpText, "still requires a filter or --all") {
		t.Fatalf("draft promote --help must document --max filter/--all requirement; got:\n%s", helpText)
	}
}
