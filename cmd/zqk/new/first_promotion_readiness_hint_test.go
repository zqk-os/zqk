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
	cases := []struct {
		kind         string
		id           string
		wantMissing  []string
		wantCommands []string
	}{
		{
			kind:         objects.KindGoal,
			id:           "GOAL-101",
			wantMissing:  []string{"description"},
			wantCommands: []string{paths.CLIUsage("object", "update") + " GOAL-101 --field description=\"<describe this object>\""},
		},
		{
			kind:        objects.KindRequirement,
			id:          "REQ-101",
			wantMissing: []string{"description", "criteria_refs"},
			wantCommands: []string{
				paths.CLIUsage("object", "update") + " REQ-101 --field description=\"<describe this object>\"",
				paths.CLIUsage("object", "ref", "add") + " REQ-101 <CRIT-id>",
				paths.CLIUsage("workflow", "gen-trace-pipeline") + " REQ-101",
			},
		},
		{
			kind:        objects.KindBacklogItem,
			id:          "BLI-101",
			wantMissing: []string{"description", "goal_ref or requirement_refs"},
			wantCommands: []string{
				paths.CLIUsage("object", "update") + " BLI-101 --field description=\"<describe this object>\"",
				paths.CLIUsage("object", "ref", "add") + " BLI-101 <GOAL-id-or-REQ-id>",
			},
		},
		{
			kind:         objects.KindMilestone,
			id:           "MIL-101",
			wantMissing:  []string{"description"},
			wantCommands: []string{paths.CLIUsage("object", "update") + " MIL-101 --field description=\"<describe this object>\""},
		},
		{
			kind:         objects.KindPriorityPlan,
			id:           "PRI-101",
			wantMissing:  []string{"description"},
			wantCommands: []string{paths.CLIUsage("object", "update") + " PRI-101 --field description=\"<describe this object>\""},
		},
		{
			kind:         objects.KindCriteria,
			id:           "CRIT-101",
			wantMissing:  []string{"description"},
			wantCommands: []string{paths.CLIUsage("object", "update") + " CRIT-101 --field description=\"<describe this object>\""},
		},
	}

	for _, tc := range cases {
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

	completeObjects := []struct {
		kind string
		id   string
		data map[string]any
	}{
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
	}
	for _, item := range completeObjects {
		assertNoHintEmitted(t, "complete "+item.kind+" "+item.id, &cobra.Command{Use: "test"}, item.kind, item.id, item.data, false)
	}
}
