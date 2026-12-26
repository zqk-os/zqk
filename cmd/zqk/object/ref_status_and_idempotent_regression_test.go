package object

import (
	stdctx "context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func seedPlanFixtureForRefRegression(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id string) {
	t.Helper()
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Regression Test Priority Plan " + id,
		objects.FieldKeyDescription:   "Priority plan for ref remove status-change regression tests.",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeyEpicRefs:      []string{},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusOriginated)
}

func seedReqFixtureForRefRegression(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id string) {
	t.Helper()
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Regression Test Requirement " + id,
		objects.FieldKeyDescription:   "Requirement for ref regression tests.",
		objects.FieldKeyPriority:      "p1",
		objects.FieldKeyStatus:        objects.ObjectStatusComplete,
		objects.FieldKeyGoalRefs:      []string{},
		objects.FieldKeyCriteriaRefs:  []string{bulkFixtureCriteriaID},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusComplete)
}

func seedMissionFixtureForRefRegression(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id string) {
	t.Helper()
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindMission,
		objects.FieldKeyTitle:         "Regression Mission " + id,
		objects.FieldKeyDescription:   "Mission for GH-3480 ref add idempotency regression test.",
		"mission_statement":           "Deliver accurate, non-contradictory CLI reference output.",
		objects.FieldKeyGoalRefs:      []string{},
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusOriginated)
}

func seedVisionFixtureForRefRegression(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, id string) {
	t.Helper()
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindVision,
		objects.FieldKeyTitle:         "Regression Vision " + id,
		objects.FieldKeyDescription:   "Vision for GH-3480 ref add idempotency regression test.",
		"narrative":                   "Clear lifecycle and link messaging across all object commands.",
		objects.FieldKeyMissionRefs:   []string{},
		objects.FieldKeyGoalRefs:      []string{},
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusOriginated)
}

func assertRefRemoveDemotionText(t *testing.T, tempDir string, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, srcID, dstID, bliID, planID, wantPrefix string) {
	t.Helper()
	out, err := executeObjectCommand(t, tempDir, provider, "ref", "remove", srcID, dstID)
	if err != nil {
		t.Fatalf("ref remove %s %s failed: %v\noutput: %s", srcID, dstID, err, out)
	}
	assertContainsAll(t, out,
		wantPrefix,
		"status changed: "+bliID+" planned -> validated",
		objects.FieldKeyPriorityPlanRef,
		planID,
	)
	obj, readErr := provider.Read(stdctx.Background(), secCtx, bliID)
	if readErr != nil {
		t.Fatalf("read %s: %v", bliID, readErr)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != objects.ObjectStatusValidated {
		t.Fatalf("status after ref remove = %q, want %q", got, objects.ObjectStatusValidated)
	}
}

func assertRefRemoveDemotionJSON(t *testing.T, tempDir string, provider storage.ObjectStorageProvider, srcID, dstID, wantTargetID, bliID, planID string) {
	t.Helper()
	out, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "ref", "remove", srcID, dstID)
	if err != nil {
		t.Fatalf("ref remove json %s %s failed: %v\noutput: %s", srcID, dstID, err, out)
	}
	var got refRemoveJSONResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal json output %q: %v", out, err)
	}
	if !got.Removed || got.SourceID != srcID || got.TargetID != wantTargetID || got.StatusObjectID != bliID {
		t.Fatalf("unexpected json result: %+v", got)
	}
	if got.StatusBefore != objectStatusPlanned || got.StatusAfter != objects.ObjectStatusValidated {
		t.Fatalf("unexpected status transition in json: %+v", got)
	}
	if !strings.Contains(got.StatusChangeReason, objects.FieldKeyPriorityPlanRef) || !strings.Contains(got.StatusChangeReason, planID) {
		t.Fatalf("status_change_reason missing field/plan detail: %q", got.StatusChangeReason)
	}
}

func assertRefRemoveUnrelatedText(t *testing.T, tempDir string, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, bliID, reqID string) {
	t.Helper()
	out, err := executeObjectCommand(t, tempDir, provider, "ref", "remove", bliID, reqID)
	if err != nil {
		t.Fatalf("unrelated ref remove failed: %v\noutput: %s", err, out)
	}
	if strings.Contains(out, "status changed") {
		t.Fatalf("unrelated ref remove must not emit status change warning, got: %s", out)
	}
	obj, readErr := provider.Read(stdctx.Background(), secCtx, bliID)
	if readErr != nil {
		t.Fatalf("read %s: %v", bliID, readErr)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != objectStatusPlanned {
		t.Fatalf("status after unrelated remove = %q, want %q", got, objectStatusPlanned)
	}

	outNoop, errNoop := executeObjectCommand(t, tempDir, provider, "ref", "remove", bliID, reqID)
	if errNoop != nil {
		t.Fatalf("noop ref remove failed: %v\noutput: %s", errNoop, outNoop)
	}
	if !strings.Contains(outNoop, "No matching references found to remove.") || strings.Contains(outNoop, "status changed") {
		t.Fatalf("unexpected noop remove output: %s", outNoop)
	}
}

func assertRefRemoveUnrelatedJSON(t *testing.T, tempDir string, provider storage.ObjectStorageProvider, bliID, reqID string) {
	t.Helper()
	out, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "ref", "remove", bliID, reqID)
	if err != nil {
		t.Fatalf("unrelated ref remove json failed: %v\noutput: %s", err, out)
	}
	var got refRemoveJSONResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("unmarshal json output %q: %v", out, err)
	}
	if !got.Removed || got.StatusBefore != "" || got.StatusAfter != "" || got.StatusChangeReason != "" || got.StatusObjectID != "" {
		t.Fatalf("unexpected status change metadata on unrelated remove: %+v", got)
	}

	outNoop, errNoop := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "ref", "remove", bliID, reqID)
	if errNoop != nil {
		t.Fatalf("noop ref remove json failed: %v\noutput: %s", errNoop, outNoop)
	}
	var noopGot refRemoveJSONResult
	if err := json.Unmarshal([]byte(outNoop), &noopGot); err != nil {
		t.Fatalf("unmarshal noop json output %q: %v", outNoop, errNoop)
	}
	if noopGot.Removed || noopGot.StatusBefore != "" || noopGot.StatusAfter != "" || noopGot.StatusChangeReason != "" {
		t.Fatalf("unexpected noop json result: %+v", noopGot)
	}
}

func TestRefRemove_PlannedBLIReportsStatusDemotion_GH3479(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	const (
		planID       = "PRI-3479-001"
		reqID        = "REQ-3479-001"
		bliDirID     = "BLI-3479-DIR"
		bliJSONID    = "BLI-3479-JSON"
		bliInvID     = "BLI-3479-INV"
		bliInvJSONID = "BLI-3479-INV-JSON"
		bliNegID     = "BLI-3479-NEG"
		bliNegJSONID = "BLI-3479-NEG-JSON"
	)

	seedPlanFixtureForRefRegression(t, provider, secCtx, planID)
	seedReqFixtureForRefRegression(t, provider, secCtx, reqID)

	for _, id := range []string{bliDirID, bliJSONID, bliInvID, bliInvJSONID, bliNegID, bliNegJSONID} {
		storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI(id, "Planned BLI "+id, map[string]any{
			objects.FieldKeyPriorityPlanRef: planID,
			objects.FieldKeyRequirementRefs: []string{reqID},
		}), objectStatusPlanned)
	}

	t.Run("direct_remove_text_reports_status_change", func(t *testing.T) {
		assertRefRemoveDemotionText(t, tempDir, provider, secCtx, bliDirID, planID, bliDirID, planID, "Successfully removed reference(s) from "+bliDirID)
	})
	t.Run("direct_remove_json_reports_status_change", func(t *testing.T) {
		assertRefRemoveDemotionJSON(t, tempDir, provider, bliJSONID, planID, "", bliJSONID, planID)
	})
	t.Run("inverted_remove_text_reports_status_change", func(t *testing.T) {
		assertRefRemoveDemotionText(t, tempDir, provider, secCtx, planID, bliInvID, bliInvID, planID, "Successfully removed "+objects.KindBacklogItem+" "+bliInvID)
	})
	t.Run("inverted_remove_json_reports_status_change", func(t *testing.T) {
		assertRefRemoveDemotionJSON(t, tempDir, provider, planID, bliInvJSONID, bliInvJSONID, bliInvJSONID, planID)
	})
	t.Run("unrelated_ref_remove_has_no_demotion_notice", func(t *testing.T) {
		assertRefRemoveUnrelatedText(t, tempDir, provider, secCtx, bliNegID, reqID)
	})
	t.Run("unrelated_and_noop_remove_json_omit_status_change", func(t *testing.T) {
		assertRefRemoveUnrelatedJSON(t, tempDir, provider, bliNegJSONID, reqID)
	})
}

func TestRefAdd_MissionToVisionSingleAccurateMessage_GH3480(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	const (
		missionID = "MIS-3480-001"
		vision1ID = "VIS-3480-001"
		vision2ID = "VIS-3480-002"
		vision3ID = "VIS-3480-003"
		goalID    = "GOAL-3480-001"
		reqID     = "REQ-3480-001"
		bliID     = "BLI-3480-001"
	)

	seedMissionFixtureForRefRegression(t, provider, secCtx, missionID)
	seedVisionFixtureForRefRegression(t, provider, secCtx, vision1ID)
	seedVisionFixtureForRefRegression(t, provider, secCtx, vision2ID)
	seedVisionFixtureForRefRegression(t, provider, secCtx, vision3ID)
	seedReqFixtureForRefRegression(t, provider, secCtx, reqID)

	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:            goalID,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Regression Goal " + goalID,
		objects.FieldKeyDescription:   "Goal for mixed direct+inverted ref add test.",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusOriginated)

	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI(bliID, "BLI for GH-3480 direct idempotency", map[string]any{
		objects.FieldKeyRequirementRefs: []string{},
	}), objectStatusPlanned)

	t.Run("mission_to_vision_new_link_prints_only_success", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", missionID, vision1ID)
		if err != nil {
			t.Fatalf("ref add mission->vision failed: %v\noutput: %s", err, out)
		}
		assertContainsAll(t, out, "Successfully linked vision "+vision1ID+" to mission "+missionID)
		assertContainsNone(t, out, "No reference changes required", "already up to date", "idempotent")

		visObj, readErr := provider.Read(stdctx.Background(), secCtx, vision1ID)
		if readErr != nil {
			t.Fatalf("read %s: %v", vision1ID, readErr)
		}
		if refs := getRefSlice(visObj, nil, objects.FieldKeyMissionRefs); !slices.Contains(refs, missionID) {
			t.Fatalf("expected %s in %s.mission_refs, got %v", missionID, vision1ID, refs)
		}
	})

	t.Run("mission_to_vision_repeat_prints_only_idempotent", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", missionID, vision1ID)
		if err != nil {
			t.Fatalf("idempotent ref add mission->vision failed: %v\noutput: %s", err, out)
		}
		assertContainsAll(t, out, "Reference "+vision1ID+" -> "+missionID+" is already up to date (idempotent).")
		assertContainsNone(t, out, "Successfully linked", "Successfully added", "No reference changes required")
	})

	t.Run("multi_ref_inverted_one_existing_one_new", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", missionID, vision1ID, vision2ID)
		if err != nil {
			t.Fatalf("multi-ref add mission->visions failed: %v\noutput: %s", err, out)
		}
		assertContainsAll(t, out,
			"Reference "+vision1ID+" -> "+missionID+" is already up to date (idempotent).",
			"Successfully linked vision "+vision2ID+" to mission "+missionID,
		)
		assertContainsNone(t, out, "No reference changes required")
	})

	t.Run("mixed_existing_direct_and_new_inverted", func(t *testing.T) {
		if out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", missionID, goalID); err != nil {
			t.Fatalf("seed direct goal link failed: %v\noutput: %s", err, out)
		}
		out, err := executeObjectCommand(t, tempDir, provider, "ref", "add", missionID, goalID, vision3ID)
		if err != nil {
			t.Fatalf("mixed ref add failed: %v\noutput: %s", err, out)
		}
		assertContainsAll(t, out, "Successfully linked vision "+vision3ID+" to mission "+missionID)
		assertContainsNone(t, out, "No reference changes required")
	})

	t.Run("direct_ref_add_and_repeat_idempotent", func(t *testing.T) {
		outNew, err := executeObjectCommand(t, tempDir, provider, "ref", "add", bliID, reqID)
		if err != nil {
			t.Fatalf("direct ref add failed: %v\noutput: %s", err, outNew)
		}
		assertContainsAll(t, outNew, "Successfully added reference(s) to "+bliID)
		assertContainsNone(t, outNew, "No reference changes required", "idempotent")

		outIdem, err := executeObjectCommand(t, tempDir, provider, "ref", "add", bliID, reqID)
		if err != nil {
			t.Fatalf("direct idempotent ref add failed: %v\noutput: %s", err, outIdem)
		}
		assertContainsAll(t, outIdem, "No reference changes required (idempotent).")
		assertContainsNone(t, outIdem, "Successfully")
	})
}

func assertContainsAll(t *testing.T, output string, want ...string) {
	t.Helper()
	for _, substr := range want {
		if !strings.Contains(output, substr) {
			t.Errorf("output missing %q\ngot:\n%s", substr, output)
		}
	}
}

func assertContainsNone(t *testing.T, output string, forbidden ...string) {
	t.Helper()
	for _, substr := range forbidden {
		if strings.Contains(output, substr) {
			t.Errorf("output unexpectedly contained %q\ngot:\n%s", substr, output)
		}
	}
}
