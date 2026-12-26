package newcmd

import (
	"bytes"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type firstPromotionDynamicCase struct {
	kind         string
	id           string
	wantMissing  []string
	wantCommands []string
}

type completeHintFixture struct {
	kind string
	id   string
	data map[string]any
}

func firstPromotionDynamicCases() []firstPromotionDynamicCase {
	updateCmd := paths.CLIUsage("object", "update")
	refAddCmd := paths.CLIUsage("object", "ref", "add")
	traceCmd := paths.CLIUsage("workflow", "gen-trace-pipeline")
	return []firstPromotionDynamicCase{
		{
			kind:         objects.KindGoal,
			id:           "GOAL-101",
			wantMissing:  []string{objects.FieldKeyDescription},
			wantCommands: []string{updateCmd + ` GOAL-101 --field description="<describe this object>"`},
		},
		{
			kind:        objects.KindRequirement,
			id:          "REQ-101",
			wantMissing: []string{objects.FieldKeyDescription, objects.FieldKeyCriteriaRefs},
			wantCommands: []string{
				updateCmd + ` REQ-101 --field description="<describe this object>"`,
				refAddCmd + " REQ-101 <CRIT-id>",
				traceCmd + " REQ-101",
			},
		},
		{
			kind:        objects.KindBacklogItem,
			id:          "BLI-101",
			wantMissing: []string{objects.FieldKeyDescription, "goal_ref or requirement_refs"},
			wantCommands: []string{
				updateCmd + ` BLI-101 --field description="<describe this object>"`,
				refAddCmd + " BLI-101 <GOAL-id-or-REQ-id>",
			},
		},
		{
			kind:         objects.KindMilestone,
			id:           "MIL-101",
			wantMissing:  []string{objects.FieldKeyDescription},
			wantCommands: []string{updateCmd + ` MIL-101 --field description="<describe this object>"`},
		},
		{
			kind:         objects.KindPriorityPlan,
			id:           "PRI-101",
			wantMissing:  []string{objects.FieldKeyDescription},
			wantCommands: []string{updateCmd + ` PRI-101 --field description="<describe this object>"`},
		},
		{
			kind:         objects.KindCriteria,
			id:           "CRIT-101",
			wantMissing:  []string{objects.FieldKeyDescription},
			wantCommands: []string{updateCmd + ` CRIT-101 --field description="<describe this object>"`},
		},
		{
			kind:        objects.KindQuestion,
			id:          "QUE-101",
			wantMissing: []string{objects.FieldKeyDescription, objects.FieldKeyQuestionText},
			wantCommands: []string{
				updateCmd + ` QUE-101 --field description="<describe this object>"`,
				updateCmd + ` QUE-101 --field question_text="<your question>"`,
			},
		},
		{
			kind: objects.KindTechnicalDebt,
			id:   "TDE-101",
			wantMissing: []string{
				objects.FieldKeyDescription,
				objects.FieldKeyDebtType,
				objects.FieldKeyImpactAssessment,
				objects.FieldKeyTargetResolutionDate,
			},
			wantCommands: []string{
				updateCmd + ` TDE-101 --field description="<describe this object>"`,
				updateCmd + ` TDE-101 --field debt_type="maintainability"`,
				updateCmd + ` TDE-101 --field impact_assessment="medium"`,
				updateCmd + ` TDE-101 --field target_resolution_date="YYYY-MM-DD"`,
			},
		},
		{
			kind:         objects.KindDecision,
			id:           "DEC-101",
			wantMissing:  []string{objects.FieldKeyDescription},
			wantCommands: []string{updateCmd + ` DEC-101 --field description="<describe this object>"`},
		},
		{
			kind:         objects.KindEpic,
			id:           "EPC-101",
			wantMissing:  []string{objects.FieldKeyDescription},
			wantCommands: []string{updateCmd + ` EPC-101 --field description="<describe this object>"`},
		},
		{
			kind:         objects.KindRoadmap,
			id:           "RDM-101",
			wantMissing:  []string{objects.FieldKeyDescription},
			wantCommands: []string{updateCmd + ` RDM-101 --field description="<describe this object>"`},
		},
		{
			kind:         objects.KindTestCase,
			id:           "TST-101",
			wantMissing:  []string{objects.FieldKeyDescription},
			wantCommands: []string{updateCmd + ` TST-101 --field description="<describe this object>"`},
		},
	}
}

func completeFirstPromotionObjects() []completeHintFixture {
	return []completeHintFixture{
		{objects.KindGoal, "GOAL-1", map[string]any{objects.FieldKeyID: "GOAL-1", objects.FieldKeyDescription: "Clear strategic goal"}},
		{objects.KindMilestone, "MIL-1", map[string]any{objects.FieldKeyID: "MIL-1", objects.FieldKeyDescription: "Clear release milestone"}},
		{objects.KindPriorityPlan, "PRI-1", map[string]any{objects.FieldKeyID: "PRI-1", objects.FieldKeyDescription: "Clear priority plan"}},
		{objects.KindCriteria, "CRIT-1", map[string]any{objects.FieldKeyID: "CRIT-1", objects.FieldKeyDescription: "Clear acceptance criteria"}},
		{
			objects.KindRequirement,
			"REQ-1",
			map[string]any{
				objects.FieldKeyID:           "REQ-1",
				objects.FieldKeyDescription:  "Clear functional requirement",
				objects.FieldKeyCriteriaRefs: []string{"CRIT-1"},
			},
		},
		{
			objects.KindBacklogItem,
			"BLI-1",
			map[string]any{
				objects.FieldKeyID:          "BLI-1",
				objects.FieldKeyDescription: "Clear backlog item",
				objects.FieldKeyGoalRefs:    []string{"GOAL-1"},
			},
		},
		{
			objects.KindBacklogItem,
			"BLI-2",
			map[string]any{
				objects.FieldKeyID:              "BLI-2",
				objects.FieldKeyDescription:     "Clear backlog item",
				objects.FieldKeyRequirementRefs: []string{"REQ-1"},
			},
		},
		{
			objects.KindQuestion,
			"QUE-1",
			map[string]any{
				objects.FieldKeyID:           "QUE-1",
				objects.FieldKeyDescription:  "Clear architectural question context",
				objects.FieldKeyQuestionText: "Should we adopt event-sourced snapshots?",
			},
		},
		{
			objects.KindTechnicalDebt,
			"TDE-1",
			map[string]any{
				objects.FieldKeyID:                   "TDE-1",
				objects.FieldKeyDescription:          "Clear maintainability debt narrative",
				objects.FieldKeyDebtType:             "maintainability",
				objects.FieldKeyImpactAssessment:     "medium",
				objects.FieldKeyTargetResolutionDate: "2026-12-31",
			},
		},
		{objects.KindDecision, "DEC-1", map[string]any{objects.FieldKeyID: "DEC-1", objects.FieldKeyDescription: "Clear governance decision"}},
		{objects.KindEpic, "EPC-1", map[string]any{objects.FieldKeyID: "EPC-1", objects.FieldKeyDescription: "Clear epic enclave scope"}},
		{objects.KindRoadmap, "RDM-1", map[string]any{objects.FieldKeyID: "RDM-1", objects.FieldKeyDescription: "Clear strategic roadmap"}},
		{objects.KindTestCase, "TST-1", map[string]any{objects.FieldKeyID: "TST-1", objects.FieldKeyDescription: "Clear test case description"}},
	}
}

func TestFirstPromotionReadinessHint_StaticFloor_NoPlaceholderSpecsAndCoreKindsCovered(t *testing.T) {
	root, err := findModuleRoot()
	if err != nil {
		t.Fatalf("findModuleRoot: %v", err)
	}
	specsDir := filepath.Join(root, paths.ProjectDataDir, "cli", "specs")
	var yamlCount int
	walkErr := filepath.WalkDir(specsDir, func(path string, d fs.DirEntry, entryErr error) error {
		if entryErr != nil {
			return entryErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".yaml") {
			return nil
		}
		yamlCount++
		raw, readErr := fileutil.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if strings.Contains(string(raw), "Generated spec for") {
			t.Errorf("spec %s still contains placeholder text 'Generated spec for'", path)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", specsDir, walkErr)
	}
	if yamlCount == 0 {
		t.Fatalf("expected CLI spec YAML files under %s, found 0", specsDir)
	}

	coreKinds := []string{
		objects.KindGoal,
		objects.KindRequirement,
		objects.KindBacklogItem,
		objects.KindMilestone,
		objects.KindPriorityPlan,
		objects.KindCriteria,
		objects.KindQuestion,
		objects.KindTechnicalDebt,
		objects.KindDecision,
		objects.KindEpic,
		objects.KindRoadmap,
		objects.KindTestCase,
	}
	for _, kind := range coreKinds {
		missing, commands := firstPromotionMissingGuidance(kind, "ID-1", map[string]any{
			objects.FieldKeyID:    "ID-1",
			objects.FieldKeyTitle: "Minimal title",
		})
		if len(missing) == 0 || len(commands) == 0 {
			t.Errorf("expected missing guidance for minimal %s, got missing=%v commands=%v", kind, missing, commands)
		}
	}
}

func TestFirstPromotionReadinessHint_OperationalDynamic_EmitsMissingFieldsAndCommands(t *testing.T) {
	for _, tc := range firstPromotionDynamicCases() {
		t.Run(tc.kind, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := &cobra.Command{Use: "test"}
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)

			objData := map[string]any{
				objects.FieldKeyID:    tc.id,
				objects.FieldKeyTitle: "Minimal " + tc.kind,
			}
			emitFirstPromotionReadinessHint(cmd, tc.kind, tc.id, objData, false)

			if stdout.Len() != 0 {
				t.Fatalf("expected empty stdout, got %q", stdout.String())
			}
			errText := stderr.String()
			for _, field := range tc.wantMissing {
				if !strings.Contains(errText, field) {
					t.Errorf("stderr missing field %q; got:\n%s", field, errText)
				}
			}
			for _, wantCmd := range tc.wantCommands {
				if !strings.Contains(errText, wantCmd) {
					t.Errorf("stderr missing remediation command %q; got:\n%s", wantCmd, errText)
				}
			}
			promoteCmd := paths.CLIUsage("object", "promote") + " " + tc.id
			if !strings.Contains(errText, promoteCmd) {
				t.Errorf("stderr missing promote command %q; got:\n%s", promoteCmd, errText)
			}
		})
	}
}

func assertNoHintEmitted(t *testing.T, label string, cmd *cobra.Command, kind, id string, data map[string]any, wantCAS bool) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	emitFirstPromotionReadinessHint(cmd, kind, id, data, wantCAS)
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Errorf("%s: expected zero output, got stdout=%q stderr=%q", label, stdout.String(), stderr.String())
	}
}

func TestFirstPromotionReadinessHint_NegativeBoundary_SuppressedOnStructuredOrComplete(t *testing.T) {
	minimalGoal := map[string]any{
		objects.FieldKeyID:    "GOAL-200",
		objects.FieldKeyTitle: "Minimal goal",
	}

	for _, format := range []cli.OutputFormat{
		cli.FormatJSON,
		cli.FormatYAML,
		cli.FormatJSONL,
		cli.FormatJSONRPC,
		cli.FormatStream,
	} {
		cmd := &cobra.Command{Use: "test"}
		cmd.Flags().String("format", "", "")
		if err := cmd.Flags().Set("format", string(format)); err != nil {
			t.Fatalf("set format %s: %v", format, err)
		}
		assertNoHintEmitted(t, "format "+string(format), cmd, objects.KindGoal, "GOAL-200", minimalGoal, false)
	}

	assertNoHintEmitted(t, "wantCAS=true", &cobra.Command{Use: "test"}, objects.KindGoal, "GOAL-200", minimalGoal, true)

	quietCmd := &cobra.Command{Use: "test"}
	quietCmd.Flags().Bool("quiet", false, "")
	if err := quietCmd.Flags().Set("quiet", "true"); err != nil {
		t.Fatalf("set quiet: %v", err)
	}
	assertNoHintEmitted(t, "quiet=true", quietCmd, objects.KindGoal, "GOAL-200", minimalGoal, false)

	for _, item := range completeFirstPromotionObjects() {
		assertNoHintEmitted(t, "complete "+item.kind+" "+item.id, &cobra.Command{Use: "test"}, item.kind, item.id, item.data, false)
	}

	partialQuestion := map[string]any{
		objects.FieldKeyID:          "QUE-200",
		objects.FieldKeyTitle:       "Question with description but no question_text",
		objects.FieldKeyDescription: "Substantive question context already provided via -d.",
	}
	missing, cmds := firstPromotionMissingGuidance(objects.KindQuestion, "QUE-200", partialQuestion)
	if len(missing) != 1 || missing[0] != objects.FieldKeyQuestionText || len(cmds) != 1 {
		t.Errorf("expected only question_text missing for described question, got missing=%v cmds=%v", missing, cmds)
	}
	assertNoHintEmitted(t, "question wantCAS=true", &cobra.Command{Use: "test"}, objects.KindQuestion, "QUE-200", partialQuestion, true)
	assertNoHintEmitted(t, "question quiet=true", quietCmd, objects.KindQuestion, "QUE-200", partialQuestion, false)
	jsonCmd := &cobra.Command{Use: "test"}
	jsonCmd.Flags().String("format", "", "")
	if err := jsonCmd.Flags().Set("format", string(cli.FormatJSON)); err != nil {
		t.Fatalf("set format json: %v", err)
	}
	assertNoHintEmitted(t, "question format=json", jsonCmd, objects.KindQuestion, "QUE-200", partialQuestion, false)
}
