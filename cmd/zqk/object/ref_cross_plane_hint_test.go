package object

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

type refCrossPlaneStaticCase struct {
	name           string
	casID          string
	casKind        string
	draftID        string
	draftKind      string
	draftObj       map[string]any
	wantContains   []string
	wantNotContain []string
}

func refCrossPlaneStaticFloorCases(updateCLI, promoteCLI string) []refCrossPlaneStaticCase {
	return []refCrossPlaneStaticCase{
		{
			name:      "question_missing_question_text",
			casID:     "BLI-100",
			casKind:   objects.KindBacklogItem,
			draftID:   "QUE-100",
			draftKind: objects.KindQuestion,
			draftObj: map[string]any{
				objects.FieldKeyID:          "QUE-100",
				objects.FieldKeyKind:        objects.KindQuestion,
				objects.FieldKeyTitle:       "Database backend choice",
				objects.FieldKeyDescription: "Decide between SQLite and Postgres for edge persistence.",
			},
			wantContains: []string{
				"association denied: CAS object BLI-100 (backlog_item) cannot reference draft-plane object QUE-100 (question); cross-plane references prohibited",
				"missing required field(s): question_text",
				updateCLI + ` QUE-100 --field question_text="<your question>"`,
				promoteCLI + " QUE-100",
			},
			wantNotContain: []string{"--field description="},
		},
		{
			name:      "technical_debt_missing_required_fields",
			casID:     "BLI-101",
			casKind:   objects.KindBacklogItem,
			draftID:   "TDE-101",
			draftKind: objects.KindTechnicalDebt,
			draftObj: map[string]any{
				objects.FieldKeyID:    "TDE-101",
				objects.FieldKeyKind:  objects.KindTechnicalDebt,
				objects.FieldKeyTitle: "Refactor monolithic parser",
			},
			wantContains: []string{
				"cross-plane references prohibited",
				objects.FieldKeyDebtType,
				objects.FieldKeyDescription,
				objects.FieldKeyImpactAssessment,
				objects.FieldKeyTargetResolutionDate,
				updateCLI + " TDE-101",
				promoteCLI + " TDE-101",
			},
		},
		{
			name:      "goal_missing_description",
			casID:     "BLI-102",
			casKind:   objects.KindBacklogItem,
			draftID:   "GOAL-102",
			draftKind: objects.KindGoal,
			draftObj: map[string]any{
				objects.FieldKeyID:    "GOAL-102",
				objects.FieldKeyKind:  objects.KindGoal,
				objects.FieldKeyTitle: "Zero-flake CI pipeline",
			},
			wantContains: []string{
				"cross-plane references prohibited",
				"missing required field(s): description",
				updateCLI + ` GOAL-102 --field description="<describe this object>"`,
				promoteCLI + " GOAL-102",
			},
		},
		{
			name:      "ready_question_zero_missing_fields",
			casID:     "BLI-103",
			casKind:   objects.KindBacklogItem,
			draftID:   "QUE-103",
			draftKind: objects.KindQuestion,
			draftObj: map[string]any{
				objects.FieldKeyID:           "QUE-103",
				objects.FieldKeyKind:         objects.KindQuestion,
				objects.FieldKeyTitle:        "Ready draft question",
				objects.FieldKeyDescription:  "Substantive description already populated on draft.",
				objects.FieldKeyQuestionText: "Should we enable incremental snapshots by default?",
			},
			wantContains: []string{
				"association denied: CAS object BLI-103 (backlog_item) cannot reference draft-plane object QUE-103 (question); cross-plane references prohibited",
				"Promote QUE-103 to CAS first: " + promoteCLI + " QUE-103",
			},
			wantNotContain: []string{
				"missing required field(s)",
				updateCLI,
			},
		},
	}
}

func TestRefCrossPlaneHint_StaticFloor(t *testing.T) {
	t.Parallel()

	updateCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIUpdateSubcmd)
	promoteCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIPromoteSubcmd)

	for _, tc := range refCrossPlaneStaticFloorCases(updateCLI, promoteCLI) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := formatCrossPlaneRefError(tc.casID, tc.casKind, tc.draftID, tc.draftKind, tc.draftObj)
			if err == nil {
				t.Fatalf("expected non-nil error")
			}
			msg := err.Error()
			assertErrorContainsAll(t, tc.name, msg, tc.wantContains...)
			for _, bad := range tc.wantNotContain {
				if strings.Contains(msg, bad) {
					t.Errorf("error unexpectedly contains %q; got: %s", bad, msg)
				}
			}
		})
	}
}

func setupRefCrossPlaneTestStorage(t *testing.T) (string, storage.ObjectStorageProvider, *pkgctx.SecurityContext, context.Context) {
	t.Helper()
	env := SetupTestEnvironment(t)
	proc, err := cli.NewProcessor(NewRefAddCmd())
	if err != nil {
		t.Fatalf("init processor: %v", err)
	}
	return env.TestRoot, proc.Storage(), pkgctx.NewSystemSecurityContext(), context.Background()
}

func TestRefCrossPlaneHint_OperationalDynamic(t *testing.T) {
	projectRoot, stor, secCtx, ctx := setupRefCrossPlaneTestStorage(t)

	bliID := "BLI-GH3379-CAS-001"
	bli := map[string]any{
		objects.FieldKeyID:          bliID,
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyTitle:       "CAS Backlog Item For Cross-Plane Question Hint",
		objects.FieldKeyDescription: "Substantive description for CAS-backed backlog item.",
		objects.FieldKeyStatus:      objects.ObjectStatusOriginated,
	}
	if err := stor.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, bli); err != nil {
		t.Fatalf("create CAS BLI: %v", err)
	}

	verifyDirectQuestionCrossPlaneHint(t, ctx, secCtx, stor, projectRoot, bliID)
	verifyInvertedGoalCrossPlaneHint(t, ctx, secCtx, stor, bliID)
}

func verifyDirectQuestionCrossPlaneHint(
	t *testing.T,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	stor storage.ObjectStorageProvider,
	projectRoot string,
	bliID string,
) {
	t.Helper()

	queID := "QUE-GH3379-DRAFT-001"
	que := map[string]any{
		objects.FieldKeyID:          queID,
		objects.FieldKeyKind:        objects.KindQuestion,
		objects.FieldKeyTitle:       "Draft Question Missing question_text",
		objects.FieldKeyDescription: "Substantive context for draft question awaiting question_text.",
		objects.FieldKeyStatus:      objects.ObjectStatusConceptual,
	}
	if err := stor.Create(ctx, secCtx, que); err != nil {
		t.Fatalf("create draft question: %v", err)
	}
	if !storage.IsDraftPlaneOnly(projectRoot, objects.KindQuestion, queID) {
		t.Fatalf("expected %s to reside on draft plane", queID)
	}

	updateCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIUpdateSubcmd)
	promoteCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIPromoteSubcmd)

	directErr := execRefAddForTest(bliID, queID)
	if directErr == nil {
		t.Fatalf("expected direct cross-plane ref add to fail, got nil")
	}
	assertErrorContainsAll(t, "direct missing question_text", directErr.Error(),
		"cross-plane references prohibited",
		objects.FieldKeyQuestionText,
		updateCLI+" "+queID,
		promoteCLI+" "+queID,
	)

	bliAfter, err := stor.Read(ctx, secCtx, bliID)
	if err != nil {
		t.Fatalf("read BLI after refusal: %v", err)
	}
	if rel, ok := bliAfter[objects.FieldKeyRelatedObjectRefs].([]any); ok && len(rel) > 0 {
		t.Fatalf("expected zero mutation on CAS BLI, got related_object_refs=%v", rel)
	}
	if !storage.IsDraftPlaneOnly(projectRoot, objects.KindQuestion, queID) {
		t.Fatalf("expected draft question %s to remain on draft plane after refusal", queID)
	}

	if err := stor.Update(ctx, secCtx, queID, map[string]any{
		objects.FieldKeyQuestionText: "Should cross-plane refusal errors surface missing fields?",
	}); err != nil {
		t.Fatalf("update draft question_text: %v", err)
	}
	readyErr := execRefAddForTest(bliID, queID)
	if readyErr == nil {
		t.Fatalf("expected cross-plane ref add to still fail while question is on draft plane")
	}
	readyMsg := readyErr.Error()
	assertErrorContainsAll(t, "ready draft direct promote", readyMsg,
		"cross-plane references prohibited",
		"Promote "+queID+" to CAS first: "+promoteCLI+" "+queID,
	)
	if strings.Contains(readyMsg, "missing required field(s)") || strings.Contains(readyMsg, objects.FieldKeyQuestionText) {
		t.Errorf("expected no false missing fields once question_text is set; got: %s", readyMsg)
	}
}

func verifyInvertedGoalCrossPlaneHint(
	t *testing.T,
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	stor storage.ObjectStorageProvider,
	bliID string,
) {
	t.Helper()

	goalID := "GOAL-GH3379-DRAFT-001"
	goal := map[string]any{
		objects.FieldKeyID:     goalID,
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyTitle:  "Draft Goal Missing Description",
		objects.FieldKeyStatus: objects.ObjectStatusConceptual,
	}
	if err := stor.Create(ctx, secCtx, goal); err != nil {
		t.Fatalf("create draft goal: %v", err)
	}

	updateCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIUpdateSubcmd)
	promoteCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIPromoteSubcmd)

	invErr := execRefAddForTest(goalID, bliID)
	if invErr == nil {
		t.Fatalf("expected inverted cross-plane ref add to fail, got nil")
	}
	assertErrorContainsAll(t, "inverted missing description", invErr.Error(),
		"cross-plane references prohibited",
		objects.FieldKeyDescription,
		updateCLI+" "+goalID,
		promoteCLI+" "+goalID,
	)

	bliAfterInv, err := stor.Read(ctx, secCtx, bliID)
	if err != nil {
		t.Fatalf("read BLI after inverted refusal: %v", err)
	}
	if grefs, ok := bliAfterInv[objects.FieldKeyGoalRefs].([]any); ok && len(grefs) > 0 {
		t.Fatalf("expected zero mutation on CAS BLI goal_refs after inverted refusal, got %v", grefs)
	}
}

func TestRefCrossPlaneHint_NegativeBoundaries(t *testing.T) {
	t.Parallel()

	promoteCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIPromoteSubcmd)
	cases := []struct {
		name      string
		draftID   string
		draftKind string
		draftObj  map[string]any
	}{
		{
			name:      "nil_draft_object",
			draftID:   "QUE-NIL-001",
			draftKind: objects.KindQuestion,
			draftObj:  nil,
		},
		{
			name:      "empty_kind",
			draftID:   "OBJ-EMPTY-001",
			draftKind: "",
			draftObj:  map[string]any{objects.FieldKeyID: "OBJ-EMPTY-001"},
		},
		{
			name:      "unknown_kind",
			draftID:   "UNK-999",
			draftKind: "nonexistent_custom_kind_xyz",
			draftObj:  map[string]any{objects.FieldKeyID: "UNK-999"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := formatCrossPlaneRefError("BLI-999", objects.KindBacklogItem, tc.draftID, tc.draftKind, tc.draftObj)
			if err == nil {
				t.Fatalf("expected non-nil error")
			}
			msg := err.Error()
			assertErrorContainsAll(t, tc.name, msg,
				"cross-plane references prohibited",
				"Promote "+tc.draftID+" to CAS first: "+promoteCLI+" "+tc.draftID,
			)
			if strings.Contains(msg, "missing required field(s)") {
				t.Errorf("%s: expected graceful degradation without missing fields, got: %s", tc.name, msg)
			}
		})
	}
}

func execRefAddForTest(sourceID, targetID string) error {
	_, err := execRefAddForTestWithOutput(sourceID, targetID)
	return err
}

func execRefAddForTestWithOutput(sourceID, targetID string) (string, error) {
	var out bytes.Buffer
	cmd := NewRefAddCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{sourceID, targetID})
	err := cmd.Execute()
	return out.String(), err
}

func TestRefAddAndPromote_DraftToDraftCrossPlaneRemediation_GH3459(t *testing.T) {
	projectRoot, stor, secCtx, ctx := setupRefCrossPlaneTestStorage(t)

	misID := "MIS-GH3459-DRAFT-001"
	visID := "VIS-GH3459-DRAFT-001"
	for _, obj := range []map[string]any{
		{
			objects.FieldKeyID:          misID,
			objects.FieldKeyKind:        objects.KindMission,
			objects.FieldKeyTitle:       "Example mission",
			objects.FieldKeyDescription: "An example used to reproduce a link refusal",
			"mission_statement":         "An example used to reproduce a link refusal",
			objects.FieldKeyStatus:      objects.ObjectStatusConceptual,
		},
		{
			objects.FieldKeyID:          visID,
			objects.FieldKeyKind:        objects.KindVision,
			objects.FieldKeyTitle:       "Example vision",
			objects.FieldKeyDescription: "An example used to reproduce a link refusal",
			"narrative":                 "An example used to reproduce a link refusal",
			objects.FieldKeyStatus:      objects.ObjectStatusConceptual,
		},
	} {
		if createErr := stor.Create(ctx, secCtx, obj); createErr != nil {
			t.Fatalf("create draft %v: %v", obj[objects.FieldKeyID], createErr)
		}
	}

	out, refErr := execRefAddForTestWithOutput(misID, visID)
	if refErr != nil {
		t.Fatalf("draft-to-draft ref add failed: %v\noutput: %s", refErr, out)
	}
	if strings.Contains(out, "No reference changes required (idempotent).") {
		t.Fatalf("inverted ref add must not emit spurious idempotent line:\n%s", out)
	}

	// Standalone promote must fail closed with actionable recovery commands.
	var promOut bytes.Buffer
	promCmd := NewPromoteCmd()
	promCmd.SetOut(&promOut)
	promCmd.SetErr(&promOut)
	promCmd.SetArgs([]string{visID})
	promErr := promCmd.Execute()
	if promErr == nil {
		t.Fatalf("expected standalone promote of %s with draft ref %s to fail", visID, misID)
	}
	promoteCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, crossPlaneCLIPromoteSubcmd)
	refRemoveCLI := paths.CLIUsage(crossPlaneCLIObjSubcmd, "ref", "remove")
	assertErrorContainsAll(t, "gh3459 promote refusal", promErr.Error(),
		"no_draft_plane_refs_from_cas",
		"cross-plane reference prohibited",
		promoteCLI+" "+misID,
		promoteCLI+" "+visID+" --cascade",
		refRemoveCLI+" "+visID+" "+misID+" --field mission_refs",
	)

	// Promoting with --cascade promotes mission first and then vision cleanly.
	var casOut bytes.Buffer
	casCmd := NewPromoteCmd()
	casCmd.SetOut(&casOut)
	casCmd.SetErr(&casOut)
	casCmd.SetArgs([]string{visID, "--cascade"})
	if casErr := casCmd.Execute(); casErr != nil {
		t.Fatalf("expected promote --cascade to succeed, got: %v\noutput: %s", casErr, casOut.String())
	}
	if storage.IsDraftPlaneOnly(projectRoot, objects.KindMission, misID) || storage.IsDraftPlaneOnly(projectRoot, objects.KindVision, visID) {
		t.Fatalf("expected both %s and %s promoted out of draft plane", misID, visID)
	}
}

func assertErrorContainsAll(t *testing.T, label, msg string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(msg, want) {
			t.Errorf("%s: expected error to contain %q, got: %s", label, want, msg)
		}
	}
}
