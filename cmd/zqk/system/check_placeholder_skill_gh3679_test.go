package system

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestCheckPostValidationInvariants_PlaceholderSkillWarns_GH3679(t *testing.T) {
	opts := &validation.ValidationOptions{}
	placeholder := map[string]any{
		objects.FieldKeyID:           "ASK-3679-PLACEHOLDER",
		objects.FieldKeyKind:         objects.KindAgentSkill,
		objects.FieldKeyStatus:       objects.ObjectStatusProposed,
		objects.FieldKeyInstructions: "TODO: Add instructions here.",
	}
	issues := checkPostValidationInvariants(&parser.ParsedObject{ID: "ASK-3679-PLACEHOLDER"}, objects.KindAgentSkill, objects.ObjectStatusProposed, placeholder, opts)
	if !placeholderSkillIssueNames(issues, "ASK-3679-PLACEHOLDER") {
		t.Fatalf("placeholder skill issues = %+v, want a warning naming ASK-3679-PLACEHOLDER", issues)
	}

	real := map[string]any{
		objects.FieldKeyID:           "ASK-COMMUNITY-CODE-CRAFTSMAN",
		objects.FieldKeyKind:         objects.KindAgentSkill,
		objects.FieldKeyStatus:       objects.ObjectStatusApproved,
		objects.FieldKeyInstructions: "# Software Engineering\n\nWrite tests first.",
	}
	realIssues := checkPostValidationInvariants(&parser.ParsedObject{ID: "ASK-COMMUNITY-CODE-CRAFTSMAN"}, objects.KindAgentSkill, objects.ObjectStatusApproved, real, opts)
	if placeholderSkillIssueNames(realIssues, "ASK-COMMUNITY-CODE-CRAFTSMAN") {
		t.Fatalf("real-instruction skill produced placeholder warning: %+v", realIssues)
	}

	archived := map[string]any{
		objects.FieldKeyID:           "ASK-3679-ARCHIVED",
		objects.FieldKeyKind:         objects.KindAgentSkill,
		objects.FieldKeyStatus:       objects.ObjectStatusArchived,
		objects.FieldKeyInstructions: "TODO: Add instructions here.",
	}
	archivedIssues := checkPostValidationInvariants(&parser.ParsedObject{ID: "ASK-3679-ARCHIVED"}, objects.KindAgentSkill, objects.ObjectStatusArchived, archived, opts)
	if placeholderSkillIssueNames(archivedIssues, "ASK-3679-ARCHIVED") {
		t.Fatalf("archived placeholder skill should not warn: %+v", archivedIssues)
	}

	errored := map[string]any{
		objects.FieldKeyID:           "ASK-3679-ERROR",
		objects.FieldKeyKind:         objects.KindAgentSkill,
		objects.FieldKeyStatus:       "error",
		objects.FieldKeyInstructions: "TODO: Add instructions here.",
	}
	errorIssues := checkPostValidationInvariants(&parser.ParsedObject{ID: "ASK-3679-ERROR"}, objects.KindAgentSkill, "error", errored, opts)
	if placeholderSkillIssueNames(errorIssues, "ASK-3679-ERROR") {
		t.Fatalf("error-status placeholder skill should not warn: %+v", errorIssues)
	}

	opts.ObjectLookup = func(id string) (map[string]any, error) {
		return nil, nil
	}
	opts.DependentsLookup = func(id string) []string {
		return nil
	}
	unbound := checkPostValidationInvariants(&parser.ParsedObject{ID: "CRIT-3679"}, objects.KindCriteria, objects.ObjectStatusActive, map[string]any{
		objects.FieldKeyCategory: "test",
		"validation_method":      "automated_test",
	}, opts)
	foundUnbound := false
	for _, issue := range unbound {
		if strings.Contains(issue.Message, "CRIT-3679") {
			foundUnbound = true
			break
		}
	}
	if !foundUnbound {
		t.Fatalf("expected unbound criteria finding, got %+v", unbound)
	}

	markup := checkPostValidationInvariants(&parser.ParsedObject{ID: "ASK-3679-MARKUP"}, objects.KindAgentSkill, objects.ObjectStatusApproved, map[string]any{
		objects.FieldKeyTitle:        "id: leaked",
		objects.FieldKeyInstructions: "Real instructions for markup title coverage.",
	}, opts)
	foundMarkup := false
	for _, issue := range markup {
		if strings.Contains(issue.Message, "raw YAML markup prefix") {
			foundMarkup = true
			break
		}
	}
	if !foundMarkup {
		t.Fatalf("expected raw YAML markup title finding, got %+v", markup)
	}
}

func TestCheckPriorityPlanAllBLIsTerminal_MissingDependentSkipped_GH3679(t *testing.T) {
	opts := &validation.ValidationOptions{
		DependentsLookup: func(id string) []string {
			return []string{"BLI-3679-MISSING"}
		},
		ObjectLookup: func(id string) (map[string]any, error) {
			return nil, nil
		},
	}
	issue := checkPriorityPlanAllBLIsTerminal("PRI-3679-MISSING-BLI", objects.KindPriorityPlan, objects.ObjectStatusInProgress, opts)
	if issue != nil {
		t.Fatalf("missing dependent should not emit a terminal-plan issue: %+v", issue)
	}
}

func placeholderSkillIssueNames(issues []Issue, skillID string) bool {
	for _, issue := range issues {
		if strings.Contains(issue.Message, skillID) && strings.Contains(strings.ToLower(issue.Message), "todo") {
			return true
		}
	}
	return false
}
