package system

import (
	"errors"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestCheckGroomingPlanWithAdvancedBLIs(t *testing.T) {
	t.Parallel()
	planID := "PRI-DRIFT-001"
	planObj := map[string]any{
		objects.FieldKeyID:     planID,
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyStatus: objects.ObjectStatusGrooming,
	}

	t.Run("testing BLI under grooming plan emits drift finding with promote --to in_progress", func(t *testing.T) {
		opts := &validation.ValidationOptions{
			DependentsLookup: func(id string) []string {
				if id == planID {
					return []string{"BLI-1"}
				}
				return nil
			},
			ObjectLookup: func(id string) (map[string]any, error) {
				if id == "BLI-1" {
					return map[string]any{
						objects.FieldKeyID:              "BLI-1",
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyStatus:          "testing",
						objects.FieldKeyPriorityPlanRef: planID,
					}, nil
				}
				return nil, errors.New("not found")
			},
		}
		issues := checkPostValidationInvariants(&parser.ParsedObject{ID: planID}, objects.KindPriorityPlan, objects.ObjectStatusGrooming, planObj, opts)
		if len(issues) != 1 {
			t.Fatalf("expected 1 drift issue, got %+v", issues)
		}
		if issues[0].Category != "lifecycle" {
			t.Fatalf("category = %q, want lifecycle", issues[0].Category)
		}
		if !strings.Contains(issues[0].Message, "lifecycle drift") {
			t.Fatalf("message = %q, want lifecycle drift", issues[0].Message)
		}
		if !strings.Contains(issues[0].FixCommand, "promote "+planID+" --to in_progress") {
			t.Fatalf("fix_command = %q, want promote --to in_progress", issues[0].FixCommand)
		}
	})

	t.Run("all terminal BLIs under grooming plan emits drift finding with promote --to complete", func(t *testing.T) {
		opts := &validation.ValidationOptions{
			DependentsLookup: func(id string) []string {
				if id == planID {
					return []string{"BLI-2"}
				}
				return nil
			},
			ObjectLookup: func(id string) (map[string]any, error) {
				if id == "BLI-2" {
					return map[string]any{
						objects.FieldKeyID:              "BLI-2",
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyStatus:          objects.ObjectStatusComplete,
						objects.FieldKeyPriorityPlanRef: planID,
					}, nil
				}
				return nil, errors.New("not found")
			},
		}
		issues := checkPostValidationInvariants(&parser.ParsedObject{ID: planID}, objects.KindPriorityPlan, objects.ObjectStatusGrooming, planObj, opts)
		if len(issues) != 1 {
			t.Fatalf("expected 1 drift issue, got %+v", issues)
		}
		if !strings.Contains(issues[0].FixCommand, "promote "+planID+" --to complete") {
			t.Fatalf("fix_command = %q, want promote --to complete", issues[0].FixCommand)
		}
	})

	t.Run("planned-only BLIs under grooming plan emits no drift finding", func(t *testing.T) {
		opts := &validation.ValidationOptions{
			DependentsLookup: func(id string) []string {
				if id == planID {
					return []string{"BLI-3"}
				}
				return nil
			},
			ObjectLookup: func(id string) (map[string]any, error) {
				if id == "BLI-3" {
					return map[string]any{
						objects.FieldKeyID:              "BLI-3",
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
						objects.FieldKeyPriorityPlanRef: planID,
					}, nil
				}
				return nil, errors.New("not found")
			},
		}
		issues := checkPostValidationInvariants(&parser.ParsedObject{ID: planID}, objects.KindPriorityPlan, objects.ObjectStatusGrooming, planObj, opts)
		if len(issues) != 0 {
			t.Fatalf("expected 0 drift issues for planned-only plan, got %+v", issues)
		}
	})
}
