package object

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

func setupRequirementsTestStorage(t *testing.T) (string, *storage.FileObjectStorage) {
	t.Helper()
	tempDir, cleanup := setupTestProject(t)
	t.Cleanup(cleanup)

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)
	return tempDir, provider
}

func seedRequirementsObject(t *testing.T, provider *storage.FileObjectStorage, obj map[string]any, status string) {
	t.Helper()
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	storage.CreateCASVisible(t, provider, ctx, secCtx, obj, status)
}

func findMissingByField(missing []MissingRequirement, field string) (MissingRequirement, bool) {
	for _, m := range missing {
		if m.Field == field {
			return m, true
		}
	}
	return MissingRequirement{}, false
}

func TestObjectRequirements_BLIMissingMultipleFields(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	bliID := "BLI-REQ-MULTI-001"
	bli := map[string]any{
		objects.FieldKeyID:            bliID,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Multi-field requirement check BLI",
		objects.FieldKeyDescription:   "A sufficiently detailed description for backlog item testing.",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyPriority:      "high",
		objects.FieldKeyGoalRefs:      []any{"GOAL-001"},
	}
	seedRequirementsObject(t, provider, bli, "originated")

	out, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "--to", "planned", "-f", "json")
	if err != nil {
		t.Fatalf("object requirements failed: %v\noutput: %s", err, out)
	}

	var report ObjectRequirementsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("expected valid JSON on stdout, got error %v\nraw: %s", err, out)
	}

	if report.ID != bliID {
		t.Errorf("expected id %q, got %q", bliID, report.ID)
	}
	if report.Kind != objects.KindBacklogItem {
		t.Errorf("expected kind %q, got %q", objects.KindBacklogItem, report.Kind)
	}
	if report.CurrentStatus != "originated" {
		t.Errorf("expected current_status %q, got %q", "originated", report.CurrentStatus)
	}
	if report.Target != "planned" {
		t.Errorf("expected target %q, got %q", "planned", report.Target)
	}
	if report.Ready {
		t.Fatalf("expected ready=false, got ready=true (missing=%+v)", report.Missing)
	}

	mil, ok := findMissingByField(report.Missing, objects.FieldKeyMilestoneRefs)
	if !ok {
		t.Errorf("expected milestone_refs in missing, got: %+v", report.Missing)
	} else {
		if mil.Kind != reqKindRef {
			t.Errorf("expected milestone_refs kind=%q, got %q", reqKindRef, mil.Kind)
		}
		if mil.Accepts != "MIL-*" {
			t.Errorf("expected milestone_refs accepts=%q, got %q", "MIL-*", mil.Accepts)
		}
		if !strings.Contains(mil.Fix, brand.ExecutableName()+" object ref add "+bliID) {
			t.Errorf("expected milestone_refs fix to reference ref add, got %q", mil.Fix)
		}
	}

	ps, ok := findMissingByField(report.Missing, objects.FieldKeyProblemStatement)
	if !ok {
		t.Errorf("expected problem_statement in missing, got: %+v", report.Missing)
	} else if ps.Kind != reqKindScalar {
		t.Errorf("expected problem_statement kind=%q, got %q", reqKindScalar, ps.Kind)
	}

	ac, ok := findMissingByField(report.Missing, objects.FieldKeyAcceptanceConsiderations)
	if !ok {
		t.Errorf("expected acceptance_considerations in missing, got: %+v", report.Missing)
	} else if ac.Kind != reqKindScalar {
		t.Errorf("expected acceptance_considerations kind=%q, got %q", reqKindScalar, ac.Kind)
	}
}

func TestObjectRequirements_ShovelReady(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	bliID := "BLI-REQ-SR-001"
	bli := map[string]any{
		objects.FieldKeyID:            bliID,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Shovel-ready diagnostic check BLI",
		objects.FieldKeyDescription:   "A sufficiently detailed description for shovel-ready testing.",
		objects.FieldKeyStatus:        "exploring",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	seedRequirementsObject(t, provider, bli, "exploring")

	for _, targetArg := range []string{"shovel-ready", "shovel_ready"} {
		out, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "--to", targetArg, "-f", "json")
		if err != nil {
			t.Fatalf("object requirements --to %s failed: %v\noutput: %s", targetArg, err, out)
		}

		var report ObjectRequirementsReport
		if err := json.Unmarshal([]byte(out), &report); err != nil {
			t.Fatalf("invalid JSON for --to %s: %v\nraw: %s", targetArg, err, out)
		}

		if report.Target != requirementsTargetShovelReady {
			t.Errorf("expected canonical target %q, got %q", requirementsTargetShovelReady, report.Target)
		}
		if report.Ready {
			t.Fatalf("expected ready=false for incomplete BLI under --to %s", targetArg)
		}

		wantFields := []string{
			objects.FieldKeyRequirementRefs,
			objects.FieldKeyCriteriaRefs,
			objects.FieldKeyEstimatedEffort,
			objects.FieldKeyPersonaRef,
			objects.FieldKeyMilestoneRefs,
			objects.FieldKeyProblemStatement,
			objects.FieldKeyAcceptanceConsiderations,
		}
		for _, wf := range wantFields {
			if _, ok := findMissingByField(report.Missing, wf); !ok {
				t.Errorf("--to %s: expected missing field %q, got: %+v", targetArg, wf, report.Missing)
			}
		}
	}
}

func TestObjectRequirements_WorkstreamMissingOwnerAndEntryPoint(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	wksID := "WS-REQ-001"
	wks := map[string]any{
		objects.FieldKeyID:            wksID,
		objects.FieldKeyKind:          objects.KindWorkstream,
		objects.FieldKeyTitle:         "Workstream missing owner and entry point",
		objects.FieldKeyDescription:   "A workstream description for requirements guard testing.",
		objects.FieldKeyStatus:        "conceptual",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCategory:      "feature",
	}
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	if err := provider.Create(ctx, secCtx, wks); err != nil {
		t.Fatalf("create draft workstream: %v", err)
	}

	out, err := executeObjectCommand(t, tempDir, provider, "requirements", wksID, "--to", "active", "-f", "json")
	if err != nil {
		t.Fatalf("object requirements for workstream failed: %v\noutput: %s", err, out)
	}

	var report ObjectRequirementsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("expected valid JSON on stdout, got error %v\nraw: %s", err, out)
	}

	if report.Ready {
		t.Fatalf("expected ready=false for workstream missing owner_ref and entry_point")
	}

	owner, ok := findMissingByField(report.Missing, objects.FieldKeyOwnerRef)
	if !ok {
		t.Errorf("expected owner_ref in missing, got: %+v", report.Missing)
	} else {
		if owner.Kind != reqKindRef {
			t.Errorf("expected owner_ref kind=%q, got %q", reqKindRef, owner.Kind)
		}
		if owner.Accepts != "ACC-*" {
			t.Errorf("expected owner_ref accepts=%q, got %q", "ACC-*", owner.Accepts)
		}
	}

	ep, ok := findMissingByField(report.Missing, objects.FieldKeyEntryPoint)
	if !ok {
		t.Errorf("expected entry_point in missing, got: %+v", report.Missing)
	} else if ep.Kind != reqKindScalar {
		t.Errorf("expected entry_point kind=%q, got %q", reqKindScalar, ep.Kind)
	}
}

func TestObjectRequirements_ReadyObject(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	seedRequirementsObject(t, provider, map[string]any{
		objects.FieldKeyID:            "MIL-001",
		objects.FieldKeyKind:          objects.KindMilestone,
		objects.FieldKeyTitle:         "Ready Milestone",
		objects.FieldKeyDescription:   "Milestone for ready requirements test.",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "originated")
	seedRequirementsObject(t, provider, map[string]any{
		objects.FieldKeyID:            "CRIT-001",
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "Ready Criteria",
		objects.FieldKeyDescription:   "Criteria for ready requirements test.",
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "originated")
	seedRequirementsObject(t, provider, map[string]any{
		objects.FieldKeyID:            "REQ-001",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Ready Requirement",
		objects.FieldKeyDescription:   "Requirement for ready requirements test.",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyCriteriaRefs:  []any{"CRIT-001"},
	}, "originated")
	seedRequirementsObject(t, provider, map[string]any{
		objects.FieldKeyID:            "PER-001",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "Ready Persona",
		objects.FieldKeyDescription:   "Persona for ready requirements test.",
		objects.FieldKeyRole:          "engineer",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "originated")

	planID := "PRI-REQ-READY-001"
	plan := map[string]any{
		objects.FieldKeyID:            planID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Grooming Plan for Ready BLI",
		objects.FieldKeyDescription:   "Grooming plan for testing ready backlog items.",
		objects.FieldKeyStatus:        "grooming",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	seedRequirementsObject(t, provider, plan, "grooming")

	bliID := "BLI-REQ-READY-001"
	bli := map[string]any{
		objects.FieldKeyID:                       bliID,
		objects.FieldKeyKind:                     objects.KindBacklogItem,
		objects.FieldKeyTitle:                    "Fully groomed ready BLI",
		objects.FieldKeyDescription:              "A complete backlog item with all shovel-ready and planned guards satisfied.",
		objects.FieldKeyStatus:                   "validated",
		objects.FieldKeySchemaVersion:            objects.DefaultSchemaVersion,
		objects.FieldKeyPriority:                 "high",
		objects.FieldKeyPriorityTier:             "P1",
		objects.FieldKeyEstimatedEffort:          "2h",
		objects.FieldKeyPriorityPlanRef:          planID,
		objects.FieldKeyMilestoneRefs:            []any{"MIL-001"},
		objects.FieldKeyRequirementRefs:          []any{"REQ-001"},
		objects.FieldKeyCriteriaRefs:             []any{"CRIT-001"},
		objects.FieldKeyPersonaRef:               "PER-001",
		objects.FieldKeyProblemStatement:         "Clear problem statement describing the engineering need in detail.",
		objects.FieldKeyAcceptanceConsiderations: "All unit tests pass and JSON schema matches specification.",
	}
	seedRequirementsObject(t, provider, bli, "validated")

	// 1. --to planned -> ready: true, missing: []
	out, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "--to", "planned", "-f", "json")
	if err != nil {
		t.Fatalf("object requirements --to planned failed: %v\noutput: %s", err, out)
	}
	if !strings.Contains(out, `"missing": []`) {
		t.Errorf("expected empty JSON array for missing, got:\n%s", out)
	}
	var report ObjectRequirementsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("invalid JSON: %v\nraw: %s", err, out)
	}
	if !report.Ready || len(report.Missing) != 0 {
		t.Errorf("expected ready=true, missing=[], got ready=%v, missing=%+v", report.Ready, report.Missing)
	}

	// 2. --to shovel-ready -> ready: true, missing: []
	outSR, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "--to", "shovel-ready", "-f", "json")
	if err != nil {
		t.Fatalf("object requirements --to shovel-ready failed: %v\noutput: %s", err, outSR)
	}
	var srReport ObjectRequirementsReport
	if err := json.Unmarshal([]byte(outSR), &srReport); err != nil {
		t.Fatalf("invalid JSON for shovel-ready: %v\nraw: %s", err, outSR)
	}
	if !srReport.Ready || len(srReport.Missing) != 0 {
		t.Errorf("expected shovel-ready ready=true, missing=[], got ready=%v, missing=%+v", srReport.Ready, srReport.Missing)
	}

	// 3. Omitted --to defaults to next promotion status ("planned" from "validated")
	outDefault, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "-f", "json")
	if err != nil {
		t.Fatalf("object requirements (default --to) failed: %v\noutput: %s", err, outDefault)
	}
	var defaultReport ObjectRequirementsReport
	if err := json.Unmarshal([]byte(outDefault), &defaultReport); err != nil {
		t.Fatalf("invalid JSON for default --to: %v\nraw: %s", err, outDefault)
	}
	if defaultReport.Target != "planned" {
		t.Errorf("expected default target %q from validated, got %q", "planned", defaultReport.Target)
	}
	if !defaultReport.Ready {
		t.Errorf("expected default target ready=true, got missing=%+v", defaultReport.Missing)
	}
}

func TestObjectRequirements_FormatsAndInvalidTarget(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	bliID := "BLI-REQ-FMT-001"
	bli := map[string]any{
		objects.FieldKeyID:            bliID,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Format and error test BLI",
		objects.FieldKeyDescription:   "Description for format test.",
		objects.FieldKeyStatus:        "exploring",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	seedRequirementsObject(t, provider, bli, "exploring")

	// Table format
	outTable, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "--to", "validated")
	if err != nil {
		t.Fatalf("table format failed: %v\noutput: %s", err, outTable)
	}
	if !strings.Contains(outTable, "Requirements for "+bliID) || !strings.Contains(outTable, "problem_statement") {
		t.Errorf("unexpected table output:\n%s", outTable)
	}

	// YAML format
	outYAML, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "--to", "validated", "-f", "yaml")
	if err != nil {
		t.Fatalf("yaml format failed: %v\noutput: %s", err, outYAML)
	}
	var yamlReport ObjectRequirementsReport
	if err := yaml.Unmarshal([]byte(outYAML), &yamlReport); err != nil {
		t.Fatalf("invalid YAML output: %v\nraw:\n%s", err, outYAML)
	}
	if yamlReport.ID != bliID || yamlReport.Ready {
		t.Errorf("unexpected YAML report: %+v", yamlReport)
	}

	// Invalid target status returns an error
	if _, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "--to", "nonexistent_status"); err == nil {
		t.Errorf("expected error for invalid --to status, got nil")
	}
}

func TestObjectRequirements_BLICompleteGatesDedupAndNoArchivedLeak(t *testing.T) {
	for _, startStatus := range []string{"exploring", "originated"} {
		t.Run("from_"+startStatus, func(t *testing.T) {
			tempDir, provider := setupRequirementsTestStorage(t)

			critID := "CRIT-REQ-CMP-001"
			seedRequirementsObject(t, provider, map[string]any{
				objects.FieldKeyID:            critID,
				objects.FieldKeyKind:          objects.KindCriteria,
				objects.FieldKeyTitle:         "Unvalidated Criteria for Complete Gate Test",
				objects.FieldKeyDescription:   "Criteria still in originated status.",
				objects.FieldKeyCategory:      "functional",
				objects.FieldKeyStatus:        "originated",
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			}, "originated")

			bliID := "BLI-REQ-CMP-001"
			bli := map[string]any{
				objects.FieldKeyID:            bliID,
				objects.FieldKeyKind:          objects.KindBacklogItem,
				objects.FieldKeyTitle:         "Complete gate diagnostic BLI",
				objects.FieldKeyDescription:   "A backlog item with only one criterion linked and no plan/milestone/artifacts.",
				objects.FieldKeyStatus:        startStatus,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
				objects.FieldKeyCriteriaRefs:  []any{critID},
			}
			seedRequirementsObject(t, provider, bli, startStatus)

			out, err := executeObjectCommand(t, tempDir, provider, "requirements", bliID, "--to", "complete", "-f", "json")
			if err != nil {
				t.Fatalf("object requirements --to complete failed: %v\noutput: %s", err, out)
			}

			var report ObjectRequirementsReport
			if err := json.Unmarshal([]byte(out), &report); err != nil {
				t.Fatalf("invalid JSON: %v\nraw: %s", err, out)
			}
			if report.Ready {
				t.Fatalf("expected ready=false for %s BLI targeting complete", startStatus)
			}

			exe := brand.ExecutableName()

			// 1. Completion latches: artifacts + qa_success
			art, ok := findMissingByField(report.Missing, objects.FieldKeyArtifacts)
			if !ok {
				t.Errorf("expected artifacts completion latch in missing, got: %+v", report.Missing)
			} else if !strings.Contains(art.Fix, exe+" object update "+bliID+" --field artifacts=") {
				t.Errorf("expected specific artifacts fix command, got %q", art.Fix)
			}

			qaReq, ok := findMissingByField(report.Missing, qa.KindQASuccess)
			if !ok {
				t.Errorf("expected qa_success auditor gate in missing, got: %+v", report.Missing)
			} else if !strings.Contains(qaReq.Fix, exe+" system truth-sentinel --once --ids "+bliID) {
				t.Errorf("expected truth-sentinel fix command for qa_success, got %q", qaReq.Fix)
			}

			// 2. Composed integrity gates along the path to complete (Issue #1405 comment #1)
			for _, wantField := range []string{
				"goal_refs/requirement_refs",
				objects.FieldKeyPriorityPlanRef,
				objects.FieldKeyMilestoneRefs,
			} {
				if _, found := findMissingByField(report.Missing, wantField); !found {
					t.Errorf("expected composed_integrity gate %q in missing, got: %+v", wantField, report.Missing)
				}
			}

			// 3. No unrelated 'archived' transition preconditions, deduplicated criteria precondition,
			//    commit_hashes precondition present, and specific actionable fix commands (no generic patch.yaml on status preconditions).
			criteriaPrecondCount := 0
			commitHashesPrecondFound := false
			for _, m := range report.Missing {
				reasonLower := strings.ToLower(m.Reason)
				if strings.Contains(reasonLower, "transition to 'archived'") || strings.Contains(reasonLower, "status 'archived'") {
					t.Errorf("unrelated archived precondition leaked into --to complete report: %+v", m)
				}
				if m.Field == objects.FieldKeyStatus {
					if strings.Contains(m.Fix, "--file patch.yaml") {
						t.Errorf("status precondition should have a specific fix command, not generic patch.yaml: %+v", m)
					}
					if strings.Contains(reasonLower, "criteria_refs") {
						criteriaPrecondCount++
						if !strings.Contains(m.Fix, exe+" object promote "+critID) {
							t.Errorf("expected criteria precondition fix to promote %s, got %q", critID, m.Fix)
						}
					}
					if strings.Contains(reasonLower, "commit_hashes") {
						commitHashesPrecondFound = true
						if !strings.Contains(m.Fix, "commit_hashes=") {
							t.Errorf("expected commit_hashes precondition fix to reference commit_hashes=, got %q", m.Fix)
						}
					}
				}
			}
			if criteriaPrecondCount != 1 {
				t.Errorf("expected criteria_refs precondition to appear exactly once (deduplicated), got %d; missing=%+v", criteriaPrecondCount, report.Missing)
			}
			if !commitHashesPrecondFound {
				t.Errorf("expected commit_hashes precondition in --to complete report, got: %+v", report.Missing)
			}
		})
	}
}

func TestObjectCreate_RejectsInvalidEnumValues(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	badFile := filepath.Join(tempDir, "bad-criteria.yaml")
	badYAML := "title: enum probe\ndescription: criteria with an invalid validation method\ncategory: functional\nvalidation_method: bogus\n"
	if err := fileutil.WriteFile(badFile, []byte(badYAML), 0644); err != nil {
		t.Fatalf("write bad criteria yaml: %v", err)
	}

	// 1. Draft create must reject invalid enum value immediately
	if _, err := executeObjectCommand(t, tempDir, provider, "create", "criteria", "--file", badFile); err == nil {
		t.Fatalf("expected draft object create criteria with validation_method=bogus to fail, got nil")
	} else if !strings.Contains(err.Error(), `field "validation_method" has invalid value "bogus"`) {
		t.Errorf("expected enum validation error for draft create, got: %v", err)
	}

	// 2. --promote create must also reject invalid enum value immediately
	if _, err := executeObjectCommand(t, tempDir, provider, "create", "criteria", "--file", badFile, "--promote"); err == nil {
		t.Fatalf("expected --promote object create criteria with validation_method=bogus to fail, got nil")
	} else if !strings.Contains(err.Error(), `field "validation_method" has invalid value "bogus"`) {
		t.Errorf("expected enum validation error for --promote create, got: %v", err)
	}

	// 3. Valid draft create (omitting optional fields, valid enum) must still succeed
	goodFile := filepath.Join(tempDir, "good-criteria.yaml")
	goodYAML := "title: valid enum probe\ndescription: criteria with a valid validation method\ncategory: functional\nvalidation_method: automated_test\n"
	if err := fileutil.WriteFile(goodFile, []byte(goodYAML), 0644); err != nil {
		t.Fatalf("write good criteria yaml: %v", err)
	}
	if out, err := executeObjectCommand(t, tempDir, provider, "create", "criteria", "--file", goodFile); err != nil {
		t.Fatalf("expected valid draft object create criteria to succeed, got: %v\noutput: %s", err, out)
	}
}

// TestObjectCreate_PromoteRequiredFieldDefaults_GH3559 proves `object create --promote` persists the
// template default for an omitted required field and refuses a required field that has no default.
func TestObjectCreate_PromoteRequiredFieldDefaults_GH3559(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)

	cvsFile := filepath.Join(tempDir, "cvs.yaml")
	cvsYAML := "title: GH 3559 convergence session\ndescription: Promote create without outcome_character\ncurrent_phase: c1_scope\n"
	if err := fileutil.WriteFile(cvsFile, []byte(cvsYAML), 0644); err != nil {
		t.Fatalf("write convergence_session yaml: %v", err)
	}
	out, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, "create", objects.KindConvergenceSession, "--file", cvsFile, "--promote")
	if err != nil {
		t.Fatalf("expected convergence_session --promote create to succeed, got: %v\noutput: %s", err, out)
	}
	jsonStart := strings.Index(out, "{")
	if jsonStart < 0 {
		t.Fatalf("expected JSON create output, got: %s", out)
	}
	var created map[string]any
	if err := json.Unmarshal([]byte(out[jsonStart:]), &created); err != nil {
		t.Fatalf("decode create output: %v\noutput: %s", err, out)
	}
	stored, err := provider.Read(pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), objects.GetString(created, objects.FieldKeyID))
	if err != nil {
		t.Fatalf("read created convergence_session: %v", err)
	}
	if got := objects.GetString(stored, objects.FieldKeyOutcomeCharacter); got != "pending" {
		t.Fatalf("expected persisted outcome_character default %q, got %q", "pending", got)
	}

	tdeFile := filepath.Join(tempDir, "tde.yaml")
	tdeYAML := "title: GH 3559 debt probe\ndescription: Promote create missing required fields without defaults\n"
	if err := fileutil.WriteFile(tdeFile, []byte(tdeYAML), 0644); err != nil {
		t.Fatalf("write technical_debt yaml: %v", err)
	}
	_, err = executeObjectCommand(t, tempDir, provider, "create", objects.KindTechnicalDebt, "--file", tdeFile, "--promote")
	if err == nil {
		t.Fatalf("expected technical_debt --promote create without debt_type to fail closed")
	}
	if !strings.Contains(err.Error(), "debt_type") || !strings.Contains(err.Error(), "is required") {
		t.Errorf("expected refusal naming debt_type as required, got: %v", err)
	}
}

func TestRequirementsCmd_MilestoneRequiresDateBeforeNotStarted(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	milID := "MIL-REQ-DATE-001"
	mil := map[string]any{
		objects.FieldKeyID:            milID,
		objects.FieldKeyKind:          objects.KindMilestone,
		objects.FieldKeyTitle:         "Gate A",
		objects.FieldKeyDescription:   "Milestone without target_date or deadline",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	if err := provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, mil); err != nil {
		t.Fatalf("seed milestone: %v", err)
	}

	// originated -> not_started must report target_date missing
	out, err := executeObjectCommand(t, tempDir, provider, "requirements", milID, "--to", objects.ObjectStatusNotStarted, "-f", "json")
	if err != nil {
		t.Fatalf("requirements failed: %v\noutput: %s", err, out)
	}
	var report ObjectRequirementsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("unmarshal report: %v\nraw: %s", err, out)
	}
	if report.Ready {
		t.Fatalf("expected milestone without target_date/deadline to NOT be ready for not_started; report=%+v", report)
	}
	foundDateGuard := false
	for _, m := range report.Missing {
		if m.Field == objects.FieldKeyTargetDate {
			foundDateGuard = true
			break
		}
	}
	if !foundDateGuard {
		t.Fatalf("expected target_date in missing requirements, got: %+v", report.Missing)
	}

	// After setting target_date, originated -> not_started must be ready
	if err := provider.Update(ctx, secCtx, milID, map[string]any{objects.FieldKeyTargetDate: "2026-06-30"}); err != nil {
		t.Fatalf("update milestone target_date: %v", err)
	}
	out, err = executeObjectCommand(t, tempDir, provider, "requirements", milID, "--to", objects.ObjectStatusNotStarted, "-f", "json")
	if err != nil {
		t.Fatalf("requirements after target_date failed: %v\noutput: %s", err, out)
	}
	var reportAfter ObjectRequirementsReport
	if err := json.Unmarshal([]byte(out), &reportAfter); err != nil {
		t.Fatalf("unmarshal reportAfter: %v\nraw: %s", err, out)
	}
	if !reportAfter.Ready {
		t.Fatalf("expected milestone with target_date to be ready for not_started, got missing=%+v", reportAfter.Missing)
	}
}

func TestRequirementsCmd_ImportantDateRequiresFieldsBeforeActive(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	dateID := "DATE-REQ-001"
	dateObj := map[string]any{
		objects.FieldKeyID:            dateID,
		objects.FieldKeyKind:          objects.KindImportantDate,
		objects.FieldKeyTitle:         "Release Cutoff",
		objects.FieldKeyDescription:   "Important date missing date, date_type, and importance",
		objects.FieldKeyStatus:        objects.ObjectStatusDraft,
		objects.FieldKeySchemaVersion: "2.0.0",
	}
	if err := provider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, dateObj); err != nil {
		t.Fatalf("seed important_date: %v", err)
	}

	// draft -> active must report date, date_type, importance
	out, err := executeObjectCommand(t, tempDir, provider, "requirements", dateID, "--to", objects.ObjectStatusActive, "-f", "json")
	if err != nil {
		t.Fatalf("requirements failed: %v\noutput: %s", err, out)
	}
	var report ObjectRequirementsReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("unmarshal report: %v\nraw: %s", err, out)
	}
	if report.Ready {
		t.Fatalf("expected important_date without date/date_type/importance to NOT be ready for active")
	}
	missingFields := map[string]bool{}
	for _, m := range report.Missing {
		missingFields[m.Field] = true
	}
	for _, want := range []string{objects.FieldKeyDate, objects.FieldKeyDateType, objects.FieldKeyImportance} {
		if !missingFields[want] {
			t.Errorf("expected %q in missing requirements for important_date -> active, got: %+v", want, report.Missing)
		}
	}

	// Non-ISO-8601 date must still fail on date
	if err := provider.Update(ctx, secCtx, dateID, map[string]any{
		objects.FieldKeyDate:       "sometime-soon",
		objects.FieldKeyDateType:   "deadline",
		objects.FieldKeyImportance: "high",
	}); err != nil {
		t.Fatalf("update important_date with bad date: %v", err)
	}
	out, err = executeObjectCommand(t, tempDir, provider, "requirements", dateID, "--to", objects.ObjectStatusActive, "-f", "json")
	if err != nil {
		t.Fatalf("requirements with bad date failed: %v\noutput: %s", err, out)
	}
	var reportBad ObjectRequirementsReport
	if err := json.Unmarshal([]byte(out), &reportBad); err != nil {
		t.Fatalf("unmarshal reportBad: %v\nraw: %s", err, out)
	}
	if reportBad.Ready {
		t.Fatalf("expected important_date with non-ISO-8601 date to NOT be ready for active")
	}

	// Valid ISO-8601 date + date_type + importance must be ready
	if err := provider.Update(ctx, secCtx, dateID, map[string]any{
		objects.FieldKeyDate: "2026-06-30",
	}); err != nil {
		t.Fatalf("update important_date with valid ISO date: %v", err)
	}
	out, err = executeObjectCommand(t, tempDir, provider, "requirements", dateID, "--to", objects.ObjectStatusActive, "-f", "json")
	if err != nil {
		t.Fatalf("requirements with valid date failed: %v\noutput: %s", err, out)
	}
	var reportGood ObjectRequirementsReport
	if err := json.Unmarshal([]byte(out), &reportGood); err != nil {
		t.Fatalf("unmarshal reportGood: %v\nraw: %s", err, out)
	}
	if !reportGood.Ready {
		t.Fatalf("expected valid important_date to be ready for active, got missing=%+v", reportGood.Missing)
	}
}
