package system

import (
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
)

func cov85AutofixCtx(t *testing.T, props map[string]any) *AutoFixContext {
	t.Helper()
	fixCtx := cov85SpecFixCtx(t.TempDir(), "BLI-COV85", objects.KindBacklogItem, props)
	fixCtx.AutoFix = true
	return fixCtx
}

func TestCov85CheckAutofix_ChooseRedundantFieldRules(t *testing.T) {
	cases := []struct{ a, b, target, want string }{
		{"technical_spec_refs", "related_object_refs", "DEC-1", "technical_spec_refs"},
		{"related_object_refs", "technical_spec_ref", "DEC-1", "technical_spec_ref"},
		{"related_object_refs", "goal_refs", "G-1", "related_object_refs"},
		{"goal_refs", "related_object_refs", "G-1", "related_object_refs"},
		{"stakeholder_refs", "persona_refs", "PER-1", "persona_refs"},
		{"persona_refs", "assignee_persona_ref", "PER-1", "persona_refs"},
		{"milestone_ref", "milestone_refs", "M-1", "milestone_ref"},
		{"milestone_refs", "milestone_ref", "M-1", "milestone_ref"},
		{"requirement_ref", "requirement_refs", "R-1", "requirement_ref"},
		{"requirement_refs", "requirement_ref", "R-1", "requirement_ref"},
		{"workstream_ref", "workstream_refs", "W-1", "workstream_ref"},
		{"workstream_refs", "workstream_ref", "W-1", "workstream_ref"},
		{"goal_ref", "goal_refs", "G-1", "goal_ref"},
		{"goal_refs", "goal_ref", "G-1", "goal_ref"},
		{"policy_ref", "policy_refs", "POL-1", "policy_ref"},
		{"policy_refs", "policy_ref", "POL-1", "policy_ref"},
		{"criteria_refs", "evidence_refs", "CRIT-1", "evidence_refs"},
		{"evidence_refs", "criteria_refs", "EVI-1", "criteria_refs"},
		{"criteria_refs", "evidence_refs", "X-1", "evidence_refs"},
		{"dependency_refs", "dependencies", "BLI-1", "dependencies"},
		{"decision_refs", "technical_spec_refs", "TS-1", "decision_refs"},
		{"blocked_by_refs", "dependency_refs", "BLI-1", "dependency_refs"},
		{"related_goal_refs", "goal_refs", "G-1", "related_goal_refs"},
		{"plan_refs", "related_plan_refs", "PRI-1", "related_plan_refs"},
		{"plan_refs", "owner_refs", "PRI-1", "owner_refs"},
	}
	for _, tc := range cases {
		if got := chooseRedundantField(tc.a, tc.b, tc.target); got != tc.want {
			t.Errorf("chooseRedundantField(%q, %q, %q) = %q, want %q", tc.a, tc.b, tc.target, got, tc.want)
		}
	}
}

func TestCov85CheckAutofix_RemoveAndDedupRefHelpers(t *testing.T) {
	props := map[string]any{
		"goal_ref":      " G-1 ",
		"goal_refs":     []string{"G-1", "G-2"},
		"only_refs":     []string{"G-1"},
		"any_refs":      []any{"G-1"},
		"mixed_refs":    []any{"G-1", "G-3"},
		"nil_refs":      nil,
		"number_refs":   42,
		"untouched_ref": "G-9",
	}
	if fieldContainsRef(props, "goal_refs", "G-9") || fieldContainsRef(props, "number_refs", "42") || fieldContainsRef(props, "nil_refs", "G-1") {
		t.Fatal("fieldContainsRef must only match string, []string and []any values that contain the target")
	}
	steps := []struct{ field, want string }{
		{"goal_ref", "by clearing goal_ref"},
		{"goal_refs", "from goal_refs"},
		{"only_refs", "cleared empty only_refs"},
		{"any_refs", "cleared empty any_refs"},
		{"mixed_refs", "from mixed_refs"},
		{"untouched_ref", ""},
		{"nil_refs", ""},
		{"missing_refs", ""},
	}
	for _, s := range steps {
		got := removeRefFromField(props, s.field, "G-1")
		if (s.want == "" && got != "") || !strings.Contains(got, s.want) {
			t.Fatalf("removeRefFromField(%s) = %q, want containing %q", s.field, got, s.want)
		}
	}
	if _, ok := props["only_refs"]; ok {
		t.Fatal("emptied list field must be deleted")
	}
	if !reflect.DeepEqual(props["goal_refs"], []string{"G-2"}) || !reflect.DeepEqual(props["mixed_refs"], []any{"G-3"}) {
		t.Fatalf("filtered lists = %v / %v", props["goal_refs"], props["mixed_refs"])
	}

	dups := map[string]any{
		"str_refs":  []string{"G-1", "G-2", "G-1", "G-1"},
		"any_refs":  []any{"G-1", "G-1", "G-2"},
		"uniq_refs": []any{"G-1", "G-2"},
		"scalar":    "G-1",
	}
	if got := dedupWithinField(dups, "str_refs", "G-1"); !strings.Contains(got, "removed 2 duplicate") {
		t.Fatalf("dedup []string = %q", got)
	}
	if got := dedupWithinField(dups, "any_refs", "G-1"); !strings.Contains(got, "removed 1 duplicate") {
		t.Fatalf("dedup []any = %q", got)
	}
	for _, field := range []string{"uniq_refs", "scalar", "missing"} {
		if got := dedupWithinField(dups, field, "G-1"); got != "" {
			t.Fatalf("dedup %s must be a no-op, got %q", field, got)
		}
	}
	if !reflect.DeepEqual(dups["str_refs"], []string{"G-1", "G-2"}) || !reflect.DeepEqual(dups["any_refs"], []any{"G-1", "G-2"}) {
		t.Fatalf("dedup kept first occurrence incorrectly: %v / %v", dups["str_refs"], dups["any_refs"])
	}
}

func TestCov85CheckAutofix_DuplicateReferenceIssue(t *testing.T) {
	off := cov85AutofixCtx(t, map[string]any{"goal_refs": []any{"G-1", "G-1"}})
	off.AutoFix = false
	if got := processDuplicateReferenceIssue(off, Issue{Message: `duplicate reference "G-1" within goal_refs`}); got != "" {
		t.Fatalf("duplicate fix without --auto-fix = %q", got)
	}

	fixCtx := cov85AutofixCtx(t, map[string]any{
		"goal_refs":           []any{"G-1", "G-1"},
		"related_object_refs": []any{"G-2"},
		"dependency_refs":     []any{"G-2"},
		"blocked_by_refs":     []any{"G-2"},
	})
	if got := processDuplicateReferenceIssue(fixCtx, Issue{Message: "no quoted target"}); got != "" {
		t.Fatalf("message without target = %q", got)
	}
	if got := processDuplicateReferenceIssue(fixCtx, Issue{Message: `duplicate reference "G-1" within goal_refs`}); !strings.Contains(got, "Deduplicated") {
		t.Fatalf("within-field duplicate = %q", got)
	}
	both := Issue{Message: `duplicate reference "G-2": target ID appears in both related_object_refs and dependency_refs`}
	if got := processDuplicateReferenceIssue(fixCtx, both); !strings.Contains(got, "related_object_refs") {
		t.Fatalf("cross-field duplicate = %q", got)
	}
	if got := processDuplicateReferenceIssue(fixCtx, both); !strings.Contains(got, "dependency_refs") {
		t.Fatalf("re-reported pair must resolve the remaining duplicate in blocked_by_refs/dependency_refs, got %q", got)
	}
	if fieldContainsRef(fixCtx.Obj.Properties, "dependency_refs", "G-2") || !fieldContainsRef(fixCtx.Obj.Properties, "blocked_by_refs", "G-2") {
		t.Fatalf("remaining refs = %v", fixCtx.Obj.Properties)
	}
	if got := processDuplicateReferenceIssue(fixCtx, both); got != "" {
		t.Fatalf("fully resolved duplicate must be a no-op, got %q", got)
	}
	if got := processDuplicateReferenceIssue(fixCtx, Issue{Message: `duplicate reference "G-2" somewhere`}); got != "" {
		t.Fatalf("unrecognized duplicate shape = %q", got)
	}
}

func TestCov85CheckAutofix_EmptyRefFieldAndDemoteReason(t *testing.T) {
	props := map[string]any{
		"blank_ref":  "  ",
		"list_refs":  []any{},
		"str_refs":   []string{},
		"nil_ref":    nil,
		"full_refs":  []any{"G-1"},
		"title":      "",
		"owner_type": "",
	}
	fixCtx := cov85AutofixCtx(t, props)
	for _, field := range []string{"blank_ref", "list_refs", "str_refs", "nil_ref"} {
		if got := processEmptyReferenceFieldIssue(fixCtx, Issue{Message: field + ": must not be empty"}); !strings.Contains(got, field) {
			t.Fatalf("empty %s = %q", field, got)
		}
	}
	if got := processEmptyReferenceFieldIssue(fixCtx, Issue{Message: "owner_type: reference cannot be empty"}); !strings.Contains(got, "owner_type") {
		t.Fatalf("explicit reference-empty message on non-ref field = %q", got)
	}
	for _, msg := range []string{"full_refs: must not be empty", "title: must not be empty", "gone_ref: must not be empty", ": nothing"} {
		if got := processEmptyReferenceFieldIssue(fixCtx, Issue{Message: msg}); got != "" {
			t.Fatalf("%q must not unset anything, got %q", msg, got)
		}
	}
	fixCtx.AutoFix = false
	if got := processEmptyReferenceFieldIssue(fixCtx, Issue{Message: "full_refs: reference cannot be empty"}); got != "" {
		t.Fatalf("without --auto-fix = %q", got)
	}

	recordAutofixDemoteReason(nil, "ignored")
	same := map[string]any{"notes": "keep"}
	recordAutofixDemoteReason(same, "")
	if same["notes"] != "keep" {
		t.Fatal("empty reason must not modify props")
	}
	cases := []struct {
		props map[string]any
		key   string
		want  any
	}{
		{map[string]any{objects.FieldKeyChangeLog: []string{"a"}}, objects.FieldKeyChangeLog, []string{"a", "autofix demote: r"}},
		{map[string]any{objects.FieldKeyChangeLog: []any{"a"}}, objects.FieldKeyChangeLog, []any{"a", "autofix demote: r"}},
		{map[string]any{objects.FieldKeyChangeLog: "text", objects.FieldKeyNotes: "n"}, objects.FieldKeyNotes, "n\nautofix demote: r"},
		{map[string]any{}, objects.FieldKeyNotes, "autofix demote: r"},
	}
	for _, tc := range cases {
		recordAutofixDemoteReason(tc.props, "r")
		if !reflect.DeepEqual(tc.props[tc.key], tc.want) {
			t.Fatalf("demote reason in %s = %#v, want %#v", tc.key, tc.props[tc.key], tc.want)
		}
	}
}

func TestCov85CheckAutofix_ParseReferenceMessagesAndDocPolicy(t *testing.T) {
	cases := []struct{ msg, id, kind, field string }{
		{"no reference phrase", "", "", ""},
		{"Referenced object G-1 (kind: goal) in field goal_refs does not exist", "G-1", "goal", "goal_refs"},
		{"Referenced object G-2 in field parent_ref", "G-2", "", "parent_ref"},
		{"Referenced object G-3 does not exist", "G-3", "", ""},
		{"Referenced object G-4 (kind: ) does not exist", "G-4", "", ""},
	}
	for _, tc := range cases {
		id, kind, field := parseReferenceIssueMessage(tc.msg)
		if id != tc.id || kind != tc.kind || field != tc.field {
			t.Errorf("parse %q = (%q, %q, %q), want (%q, %q, %q)", tc.msg, id, kind, field, tc.id, tc.kind, tc.field)
		}
	}

	fixCtx := cov85AutofixCtx(t, map[string]any{})
	if processDocumentationPolicyIssue(fixCtx, Issue{Message: "missing docs"}) != "" ||
		processDocumentationPolicyIssue(fixCtx, Issue{Message: "missing docs (Recommendation:   "}) != "" {
		t.Fatal("documentation issue without a recommendation must be a no-op")
	}
	if got := processDocumentationPolicyIssue(fixCtx, Issue{Message: "missing docs Recommendation: add a summary"}); got != "Applied policy recommendation for BLI-COV85: add a summary" {
		t.Fatalf("doc policy fix = %q", got)
	}
}

func TestCov85CheckAutofix_ProcessIssueDispatchByCategory(t *testing.T) {
	fixCtx := cov85AutofixCtx(t, map[string]any{"goal_refs": []any{"G-MISSING", "G-KEEP"}, "parent_ref": "G-PARENT"})
	saf := NewSpecBasedAutoFixer(fixCtx.Ctx, fixCtx.Logger)
	store := &systemWave2FuncStorage{}
	run := func(issue Issue) string { return processIssueForAutoFix(fixCtx, issue, nil, saf, store) }

	doc := Issue{Category: "documentation_policy", Message: "x Recommendation: add tags"}
	if got := run(doc); !strings.Contains(got, "add tags") {
		t.Fatalf("documentation_policy with --auto-fix = %q", got)
	}
	missingRef := Issue{Category: "reference", Message: "Referenced object G-MISSING in field goal_refs\ndoes not exist"}
	for _, msg := range []string{"G-MISSING is fine", "Something does not exist"} {
		if got := run(Issue{Category: "reference", Message: msg}); got != "" {
			t.Fatalf("reference issue %q must be a no-op, got %q", msg, got)
		}
	}
	if got := run(missingRef); got != "" {
		t.Fatalf("missing target without --force must not unlink, got %q", got)
	}
	fixCtx.Force = true
	if got := run(Issue{Category: "reference", Message: "Referenced object G-MISSING does not exist"}); got != "" {
		t.Fatalf("missing target without a field must not unlink, got %q", got)
	}
	if got := run(missingRef); !strings.Contains(got, "Unlinked missing reference G-MISSING") {
		t.Fatalf("forced unlink = %q", got)
	}
	if fieldContainsRef(fixCtx.Obj.Properties, "goal_refs", "G-MISSING") || !fieldContainsRef(fixCtx.Obj.Properties, "goal_refs", "G-KEEP") {
		t.Fatalf("goal_refs after unlink = %#v", fixCtx.Obj.Properties["goal_refs"])
	}
	if got := run(Issue{Category: "reference", Message: "Referenced object G-OTHER in field parent_ref does not exist"}); got != "" {
		t.Fatalf("scalar ref pointing elsewhere must not be unlinked, got %q", got)
	}
	if fixCtx.Obj.Properties["parent_ref"] != "G-PARENT" {
		t.Fatalf("parent_ref = %v", fixCtx.Obj.Properties["parent_ref"])
	}

	dup := Issue{Category: "registration", Message: "Duplicate object ID BLI-COV85", AutoFixable: true}
	if got := run(dup); !strings.Contains(got, "refused to auto-delete purported duplicate") {
		t.Fatalf("duplicate id with --auto-fix = %q", got)
	}
	fixCtx.AutoFix, fixCtx.Force = false, false
	if got := run(Issue{Category: "documentation_policy", Message: doc.Message}); got != "" {
		t.Fatalf("documentation_policy without --auto-fix = %q", got)
	}
	if got := run(dup); got != "" {
		t.Fatalf("duplicate id without --auto-fix must not act, got %q", got)
	}
	lifecycle := Issue{Category: objects.KindLifecycle, Message: "Invalid lifecycle status", FixCommand: "not a parsable command"}
	if got := run(lifecycle); got != "" {
		t.Fatalf("lifecycle issue without --auto-fix and with a failing fix command = %q", got)
	}
	if got := run(Issue{Category: "cov85_unknown"}); got != "" {
		t.Fatalf("unknown category = %q", got)
	}
}

func TestCov85CheckAutofix_InstanceValidationRoutesStagedFixes(t *testing.T) {
	fixCtx := cov85AutofixCtx(t, map[string]any{"parent_ref": "", "goal_refs": []any{"G-1", "G-1"}})
	saf := NewSpecBasedAutoFixer(fixCtx.Ctx, fixCtx.Logger)
	run := func(msg string) string {
		return processInstanceValidationIssue(fixCtx, Issue{Category: "instance_validation", Message: msg}, saf, nil)
	}
	if got := run("parent_ref: reference cannot be empty"); !strings.Contains(got, "parent_ref") {
		t.Fatalf("empty reference route = %q", got)
	}
	if got := run(`goal_refs: duplicate reference "G-1" within goal_refs`); !strings.Contains(got, "Deduplicated") {
		t.Fatalf("duplicate reference route = %q", got)
	}
	if got := run("actual_effort: clamped to wall-clock span 2h"); got != "" {
		t.Fatalf("wall-clock clamp without completed_at must not fix, got %q", got)
	}
	fixCtx.AutoFix = false
	for _, msg := range []string{"Invalid lifecycle status bogus", "x: reference cannot be empty", `duplicate reference "G-1" within goal_refs`} {
		if got := run(msg); got != "" {
			t.Fatalf("%q without --auto-fix = %q", msg, got)
		}
	}
	if got := processInvalidLifecycleStatusIssue(cov85AutofixCtx(t, map[string]any{}), Issue{Message: "unrelated"}); got != "" {
		t.Fatalf("non-lifecycle issue = %q", got)
	}
}

func TestCov85CheckAutofix_CoreAndDryRunGuards(t *testing.T) {
	root := t.TempDir()
	ctx := cli.ContextForProjectAndProfile(root, "test")
	obj := &parser.ParsedObject{ID: "BLI-COV85", Kind: objects.KindBacklogItem, Properties: map[string]any{"title": "t"}}
	issues := []Issue{{Category: "documentation_policy", Message: "x Recommendation: y", AutoFixable: true}}
	if got := executeAutoFixIssuesCore(ctx, &cobra.Command{Use: "check"}, obj, "", objects.KindBacklogItem, issues, nil, nil, nil, nil); len(got) != 0 {
		t.Fatalf("auto-fix without --auto-fix/--force must not fix anything, got %v", got)
	}

	fixCtx := &AutoFixContext{Ctx: ctx, Obj: obj, Kind: obj.Kind, Logger: logging.GetLoggerFromProfile("test")}
	planned := []string{"would fix title"}
	if got := wave5PersistOrLogDryRunAutoFix(ctx, fixCtx, obj, obj.Kind, map[string]any{"title": "old"}, planned, nil, nil); !reflect.DeepEqual(got, planned) {
		t.Fatalf("dry-run without storage must return the planned fixes, got %v", got)
	}
	if got := wave5PersistOrLogDryRunAutoFix(ctx, fixCtx, obj, obj.Kind, map[string]any{"title": "t"}, nil, nil, &systemWave2FuncStorage{}); got != nil {
		t.Fatalf("unchanged object with storage = %v", got)
	}
}
