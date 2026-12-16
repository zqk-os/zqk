package object

import (
	"encoding/json"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// TestObjectPromoteRequirement_GH2996_StopsAtActiveUntilVerified reproduces GH-2996:
// repeatedly promoting a requirement with originated criteria and originated test_case
// must advance originated -> proposed -> active and FAIL CLOSED at active (never reaching
// terminal complete), while `object requirements <REQ> --to complete` reports the unmet guard.
// Once both the linked criteria and test_case are verified/complete, promotion to complete succeeds.
func seedGH2996RequirementFixture(t *testing.T, provider storage.ObjectStorageProvider, goalID, critID, reqID, tstID string) {
	t.Helper()
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            goalID,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "GH-2996 Verification Goal",
		objects.FieldKeyDescription:   "Goal anchoring GH-2996 requirement completion guard regression test.",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTarget:        "100",
		objects.FieldKeyMetric:        "percent",
	}, objects.ObjectStatusActive)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            critID,
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "GH-2996 Acceptance Criterion",
		objects.FieldKeyDescription:   "Criterion that must be validated before requirement completes.",
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusOriginated)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            reqID,
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "GH-2996 Guarded Requirement",
		objects.FieldKeyDescription:   "Requirement that must not reach terminal complete while criteria and test cases are originated.",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyGoalRefs:      []any{goalID},
		objects.FieldKeyCriteriaRefs:  []any{critID},
	}, objects.ObjectStatusOriginated)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              tstID,
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeyTitle:           "GH-2996 Linked Test Case",
		objects.FieldKeyDescription:     "Test case verifying REQ-2996-001.",
		objects.FieldKeyStatus:          objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyRequirementRefs: []any{reqID},
		objects.FieldKeyCriteriaRefs:    []any{critID},
	}, objects.ObjectStatusOriginated)
}

func TestObjectPromoteRequirement_GH2996_StopsAtActiveUntilVerified(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	goalID := "GOAL-2996-001"
	critID := "CRIT-2996-001"
	reqID := "REQ-2996-001"
	tstID := "TST-2996-001"
	seedGH2996RequirementFixture(t, provider, goalID, critID, reqID, tstID)

	// 1st promote: originated -> proposed
	if out, err := executeObjectCommand(t, tempDir, provider, "promote", reqID); err != nil {
		t.Fatalf("1st promote (originated -> proposed) failed: %v\noutput: %s", err, out)
	}
	// 2nd promote: proposed -> active
	if out, err := executeObjectCommand(t, tempDir, provider, "promote", reqID); err != nil {
		t.Fatalf("2nd promote (proposed -> active) failed: %v\noutput: %s", err, out)
	}

	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	obj, err := provider.Read(ctx, secCtx, reqID)
	if err != nil {
		t.Fatalf("read %s: %v", reqID, err)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != objects.ObjectStatusActive {
		t.Fatalf("expected status 'active' after 2 promotes, got %q", got)
	}

	// 3rd promote: active -> complete MUST FAIL CLOSED while test_case & criteria are originated.
	out3, err3 := executeObjectCommand(t, tempDir, provider, "promote", reqID)
	if err3 == nil {
		t.Fatalf("expected 3rd promote (active -> complete) to fail closed while criteria and test_case are originated; output: %s", out3)
	}
	obj, err = provider.Read(ctx, secCtx, reqID)
	if err != nil {
		t.Fatalf("re-read %s: %v", reqID, err)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != objects.ObjectStatusActive {
		t.Fatalf("expected status to remain 'active' after blocked promote, got %q", got)
	}

	// `object requirements <REQ> --to complete` must list the unmet test_case & criteria guard.
	reqOut, reqErr := executeObjectCommand(t, tempDir, provider, "requirements", reqID, "--to", objects.ObjectStatusComplete, "-f", "json")
	if reqErr != nil {
		t.Fatalf("object requirements --to complete failed: %v\noutput: %s", reqErr, reqOut)
	}
	var report ObjectRequirementsReport
	if err := json.Unmarshal([]byte(reqOut), &report); err != nil {
		t.Fatalf("parse requirements JSON: %v\nraw: %s", err, reqOut)
	}
	if report.Ready {
		t.Fatalf("expected requirements report ready=false while criteria/test_case are originated")
	}
	foundGuard := false
	for _, m := range report.Missing {
		if strings.Contains(strings.ToLower(m.Reason), "test_cases") && strings.Contains(strings.ToLower(m.Reason), "criteria_refs") {
			foundGuard = true
			break
		}
	}
	if !foundGuard {
		t.Fatalf("expected requirements --to complete to report unmet test_cases & criteria_refs guard, got: %+v", report.Missing)
	}

	// Verify criteria and complete test_case, then re-promote -> must succeed to complete.
	breakGlassCtx := pkgctx.WithLifecycleBreakGlass(ctx, "gh-2996 test setup verified state")
	if err := provider.Update(breakGlassCtx, secCtx, critID, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusValidated}); err != nil {
		t.Fatalf("update criteria to validated: %v", err)
	}
	if err := provider.Update(breakGlassCtx, secCtx, tstID, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusComplete}); err != nil {
		t.Fatalf("update test_case to complete: %v", err)
	}

	if out4, err4 := executeObjectCommand(t, tempDir, provider, "promote", reqID); err4 != nil {
		t.Fatalf("expected promote to complete after criteria & test_case verified, got error: %v\noutput: %s", err4, out4)
	}
	obj, err = provider.Read(ctx, secCtx, reqID)
	if err != nil {
		t.Fatalf("read final %s: %v", reqID, err)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != objects.ObjectStatusComplete {
		t.Fatalf("expected final status 'complete', got %q", got)
	}
}

// TestObjectPromoteRequirement_GH2996_SucceedsWhenLinkedMilestoneComplete verifies the
// spec OR-branch: an active requirement with unverified criteria/test_case cannot complete
// while its linked milestone is in_progress, and succeeds once that linked milestone is complete.
func TestObjectPromoteRequirement_GH2996_SucceedsWhenLinkedMilestoneComplete(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	goalID := "GOAL-2996-MS1"
	msID := "MIL-2996-MS1"
	critID := "CRIT-2996-MS1"
	reqID := "REQ-2996-MS1"

	seedRequirementsObject(t, provider, map[string]any{
		objects.FieldKeyID:            goalID,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "GH-2996 Milestone Goal",
		objects.FieldKeyDescription:   "Goal anchoring milestone OR-branch test.",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTarget:        "100",
		objects.FieldKeyMetric:        "percent",
	}, objects.ObjectStatusActive)

	seedRequirementsObject(t, provider, map[string]any{
		objects.FieldKeyID:            msID,
		objects.FieldKeyKind:          objects.KindMilestone,
		objects.FieldKeyTitle:         "GH-2996 Linked Milestone",
		objects.FieldKeyDescription:   "Milestone whose completion satisfies the requirement OR-branch.",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyGoalRefs:      []any{goalID},
	}, objects.ObjectStatusInProgress)

	seedRequirementsObject(t, provider, map[string]any{
		objects.FieldKeyID:            critID,
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "GH-2996 Milestone Criterion",
		objects.FieldKeyDescription:   "Unverified criterion under milestone OR-branch.",
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusOriginated)

	seedRequirementsObject(t, provider, map[string]any{
		objects.FieldKeyID:            reqID,
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "GH-2996 Milestone Requirement",
		objects.FieldKeyDescription:   "Requirement linked to MIL-2996-MS1.",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyGoalRefs:      []any{goalID},
		objects.FieldKeyMilestoneRefs: []any{msID},
		objects.FieldKeyCriteriaRefs:  []any{critID},
	}, objects.ObjectStatusActive)

	// While linked milestone is in_progress and criteria is originated, promote must fail closed.
	if out, err := executeObjectCommand(t, tempDir, provider, "promote", reqID); err == nil {
		t.Fatalf("expected promote active -> complete to fail while linked milestone is in_progress; output: %s", out)
	}

	// Mark linked milestone complete -> requirement promote must now succeed.
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	breakGlassCtx := pkgctx.WithLifecycleBreakGlass(ctx, "gh-2996 test setup milestone complete")
	if err := provider.Update(breakGlassCtx, secCtx, msID, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusComplete}); err != nil {
		t.Fatalf("update milestone to complete: %v", err)
	}

	if out, err := executeObjectCommand(t, tempDir, provider, "promote", reqID); err != nil {
		t.Fatalf("expected promote active -> complete to succeed once linked milestone is complete: %v\noutput: %s", err, out)
	}
	obj, err := provider.Read(ctx, secCtx, reqID)
	if err != nil {
		t.Fatalf("read %s: %v", reqID, err)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != objects.ObjectStatusComplete {
		t.Fatalf("expected final status 'complete', got %q", got)
	}
}
