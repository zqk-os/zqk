package object

import (
	stdctx "context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func requirementsLifecycle() *objects.Lifecycle {
	return &objects.Lifecycle{
		Statuses: []objects.Status{
			{Value: "originated"},
			{Value: "validated"},
			{Value: "planned"},
			{Value: "in_progress"},
			{Value: "complete"},
			{Value: "archived"},
		},
		Transitions: []objects.Transition{
			{From: "originated", To: "validated"},
			{From: "originated", To: "planned"},
			{From: "validated", To: "planned"},
			{From: "planned", To: "in_progress"},
			{From: "in_progress", To: "complete"},
			{From: "*", To: "archived"},
			{From: "complete", To: ""},
			{From: "planned", To: "planned"},
			{From: "originated", To: "validated"},
		},
		PercentComplete: objects.PercentCompleteConfig{DefaultByStatus: map[string]any{
			"originated":  0,
			"validated":   10,
			"planned":     20,
			"in_progress": 50,
			"complete":    100,
		}},
	}
}

func TestRequirementsPaths_FindShortestAndStepwiseTransitions(t *testing.T) {
	lc := requirementsLifecycle()
	if got := findShortestTransitionPath(nil, "originated", "planned"); got != nil {
		t.Errorf("nil lifecycle path = %v", got)
	}
	if got := findShortestTransitionPath(lc, "planned", "PLANNED"); got != nil {
		t.Errorf("same status path = %v", got)
	}
	if got := findShortestTransitionPath(lc, "originated", "planned"); !reflect.DeepEqual(got, []string{"originated", "planned"}) {
		t.Errorf("shortest path = %v", got)
	}
	if got := findShortestTransitionPath(lc, "originated", "complete"); !reflect.DeepEqual(got, []string{"originated", "planned", "in_progress", "complete"}) {
		t.Errorf("path to complete = %v", got)
	}
	if got := findShortestTransitionPath(lc, "complete", "originated"); got != nil {
		t.Errorf("unreachable path = %v", got)
	}
	if got := findStepwiseForwardPath(nil, "originated", "planned"); got != nil {
		t.Errorf("nil lifecycle stepwise path = %v", got)
	}
	if got := findStepwiseForwardPath(lc, "planned", "originated"); got != nil {
		t.Errorf("backward stepwise path = %v", got)
	}
	if got := findStepwiseForwardPath(lc, "originated", "planned"); !reflect.DeepEqual(got, []string{"originated", "validated", "planned"}) {
		t.Errorf("stepwise path = %v", got)
	}
	neighbors := transitionNeighbors(lc, "originated")
	if !reflect.DeepEqual(neighbors, []string{"validated", "planned", "archived"}) {
		t.Errorf("neighbors = %v", neighbors)
	}
}

func TestRequirementsFixCommands_DescribeMissingRequirements(t *testing.T) {
	tokens := map[string]string{
		"requirement_refs|technical_spec_refs": objects.FieldKeyRequirementRefs,
		objects.FieldKeyCriteriaRefs:           objects.FieldKeyCriteriaRefs,
		objects.FieldKeyEstimatedEffort:        objects.FieldKeyEstimatedEffort,
		"estimated_effort|scope_signal":        objects.FieldKeyEstimatedEffort,
		"persona|stakeholders":                 objects.FieldKeyPersonaRef,
		"unresolved_blocker":                   objects.FieldKeyRiskBlockerRefs,
		"custom_guard":                         "custom_guard",
	}
	for token, field := range tokens {
		got := shovelReadyTokenToMissing("zqk", "BLI-1", token)
		if got.Field != field || got.Reason == "" || !strings.Contains(got.Fix, "zqk object") {
			t.Errorf("token %s = %+v", token, got)
		}
	}

	if got := normalizeRequirementField(" milestone_ref ", nil); got != objects.FieldKeyMilestoneRefs {
		t.Errorf("milestone field = %q", got)
	}
	if got := normalizeRequirementField("milestone_ref", &objects.Spec{ResolvedFields: map[string]any{}}); got != objects.FieldKeyMilestoneRef {
		t.Errorf("milestone field without plural = %q", got)
	}
	if got := normalizeRequirementField(" title ", nil); got != "title" {
		t.Errorf("title field = %q", got)
	}

	status := buildMissingRequirement(nil, nil, "zqk", "BLI-1", objects.FieldKeyStatus, "", "Invalid lifecycle transition", nil)
	if status.Kind != reqKindLifecycle {
		t.Errorf("status requirement kind = %q", status.Kind)
	}
	precondition := buildMissingRequirement(nil, nil, "zqk", "BLI-1", objects.FieldKeyStatus, "", "precondition failed", nil)
	if precondition.Kind != reqKindPrecondition {
		t.Errorf("precondition kind = %q", precondition.Kind)
	}
	ref := buildMissingRequirement(nil, nil, "zqk", "BLI-1", objects.FieldKeyCriteriaRefs, "required", "missing criteria", nil)
	if ref.Kind != reqKindRef || ref.Accepts != "CRIT-*" || !strings.Contains(ref.Fix, "CRIT-...") {
		t.Errorf("ref requirement = %+v", ref)
	}
	scalar := buildMissingRequirement(nil, nil, "zqk", "BLI-1", "description", "", "description must be at least 20 characters", nil)
	if scalar.Kind != reqKindScalar || scalar.MinLen != 20 {
		t.Errorf("scalar requirement = %+v", scalar)
	}

	obj := map[string]any{
		objects.FieldKeyCriteriaRefs:    []any{"CRIT-1", " ", 3},
		objects.FieldKeyPriorityPlanRef: "PRI-1",
	}
	fixes := map[string]string{
		"test_case_refs missing":                 "zqk object ref add CRIT-1 TC-...",
		"criteria_refs not validated":            "zqk object promote CRIT-1",
		"commit_hashes required":                 `commit_hashes='["<commit-sha>"]'`,
		"priority_plan must be archived":         "zqk object promote PRI-1 --to archived",
		"invalid lifecycle transition to review": "zqk object promote BLI-1",
		"something else":                         "zqk object promote BLI-1",
	}
	for msg, want := range fixes {
		if got := buildPreconditionFixCommand("zqk", "BLI-1", msg, obj); !strings.Contains(got, want) {
			t.Errorf("fix for %q = %q, want %q", msg, got, want)
		}
	}
	if got := buildPreconditionFixCommand("zqk", "BLI-1", "tdd red phase", nil); got != "zqk object ref add CRIT-... TC-..." {
		t.Errorf("tdd fix without criteria = %q", got)
	}
	if got := buildPreconditionFixCommand("zqk", "BLI-1", "criteria_refs missing", nil); !strings.Contains(got, "CRIT-...") {
		t.Errorf("criteria fix without criteria = %q", got)
	}
	if got := buildPreconditionFixCommand("zqk", "BLI-1", "priority_plan archived", nil); !strings.Contains(got, "PRI-...") {
		t.Errorf("plan fix without plan = %q", got)
	}

	if got := extractStringSliceField(nil, "x"); got != nil {
		t.Errorf("nil object slice = %v", got)
	}
	if got := extractStringSliceField(obj, objects.FieldKeyCriteriaRefs); !reflect.DeepEqual(got, []string{"CRIT-1"}) {
		t.Errorf("any slice = %v", got)
	}
	if got := extractStringSliceField(map[string]any{"x": []string{" a ", ""}}, "x"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("string slice = %v", got)
	}
	if got := extractStringSliceField(map[string]any{"x": " b "}, "x"); !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("scalar = %v", got)
	}
	if got := extractStringSliceField(map[string]any{"x": nil}, "x"); got != nil {
		t.Errorf("nil value = %v", got)
	}

	for _, field := range []string{"owner_ref", "criteria_refs", "a_ref/b", "a_refs|b", "owner"} {
		if field != "owner" && !isRefField(field, nil) {
			t.Errorf("%s should be a reference field", field)
		}
	}
	spec := &objects.Spec{ResolvedFields: map[string]any{
		"typed":    map[string]any{"type": "reference"},
		"semantic": map[string]any{"semantic_type": "Reference"},
		"title": map[string]any{
			"type":       "string",
			"validation": map[string]any{"min_length": 12},
		},
		"long":  map[string]any{"validation": map[string]any{"min_length": int64(7)}},
		"float": map[string]any{"validation": map[string]any{"min_length": float64(3)}},
	}}
	if !isRefField("typed", spec) || !isRefField("semantic", spec) || isRefField("title", spec) {
		t.Error("spec reference detection is wrong")
	}
	if fieldMinLen(spec, "title", "") != 12 || fieldMinLen(spec, "long", "") != 7 || fieldMinLen(spec, "float", "") != 3 {
		t.Error("minimum length from spec is wrong")
	}
	if fieldMinLen(nil, "title", "no length") != 0 {
		t.Error("minimum length without constraint should be zero")
	}

	prefixes := map[string]string{
		objects.FieldKeyOwnerRef:       "ACC-*",
		"goal_refs/requirement_refs":   "GOAL-*|REQ-*",
		"criteria_refs|unknown_refs":   "CRIT-*",
		"unknown_kind_refs":            "",
		"unknown_a_refs/unknown_b_ref": "",
	}
	for field, want := range prefixes {
		if got := resolveAcceptedPrefixes(nil, field); got != want {
			t.Errorf("accepted prefixes for %s = %q, want %q", field, got, want)
		}
	}

	if got := buildRefFixCommand("zqk", "BLI-1", objects.FieldKeyOwnerRef, "ACC-*"); got != "zqk object update BLI-1 --field owner_ref=ACC-..." {
		t.Errorf("owner fix = %q", got)
	}
	if got := buildRefFixCommand("zqk", "BLI-1", "custom_ref", ""); !strings.Contains(got, "<REF-ID>") {
		t.Errorf("generic ref fix = %q", got)
	}
	scalarFixes := map[string]string{
		objects.FieldKeyDescription:  "--file patch.yaml",
		objects.FieldKeyArtifacts:    "artifacts=",
		objects.FieldKeyCommitHashes: "commit_hashes=",
		objects.FieldKeyTargetDate:   "target_date=YYYY-MM-DD",
		"title":                      "title=<value>",
	}
	for field, want := range scalarFixes {
		if got := buildScalarFixCommand("zqk", "BLI-1", field, ""); !strings.Contains(got, want) {
			t.Errorf("scalar fix for %s = %q", field, got)
		}
	}

	empties := []struct {
		obj  map[string]any
		want bool
	}{
		{map[string]any{}, true},
		{map[string]any{"x": nil}, true},
		{map[string]any{"x": "  "}, true},
		{map[string]any{"x": "v"}, false},
		{map[string]any{"x": []string{}}, true},
		{map[string]any{"x": []any{}}, true},
		{map[string]any{"x": 1}, false},
	}
	for _, tc := range empties {
		if got := isFieldEmpty(tc.obj, "x"); got != tc.want {
			t.Errorf("isFieldEmpty(%v) = %v", tc.obj, got)
		}
	}

	acc := newMissingAccumulator()
	if got := acc.items(); got == nil || len(got) != 0 {
		t.Errorf("empty accumulator = %#v", got)
	}
	acc.add(MissingRequirement{Field: "title", Reason: "missing"})
	acc.add(MissingRequirement{Field: "title", Reason: "missing"})
	if got := acc.items(); len(got) != 1 {
		t.Errorf("duplicate requirements were not merged: %+v", got)
	}
}

func TestRequirementsTable_RendersReadyAndMissingReports(t *testing.T) {
	cmd, buf := requirementsOutputCommand()
	if err := outputRequirementsTable(cmd, &ObjectRequirementsReport{ID: "BLI-1", Kind: "backlog_item", CurrentStatus: "originated", Target: "planned", Ready: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "Ready: YES") || !strings.Contains(buf.String(), "Requirements for BLI-1") {
		t.Errorf("ready table:\n%s", buf.String())
	}

	cmd, buf = requirementsOutputCommand()
	report := &ObjectRequirementsReport{
		ID: "BLI-2", Kind: "backlog_item", CurrentStatus: "originated", Target: "planned",
		Missing: []MissingRequirement{
			{Field: "criteria_refs", Kind: reqKindRef, Accepts: "CRIT-*", Reason: "missing criteria", Fix: "zqk object ref add BLI-2 CRIT-..."},
			{Field: "description", Kind: reqKindScalar, MinLen: 20, Reason: "too short"},
			{Field: "status", Kind: reqKindPrecondition, Reason: "blocked"},
		},
	}
	if err := outputRequirementsTable(cmd, report); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Ready: NO (3 missing)", "CRIT-*", "min_len=20", "fix: zqk object ref add BLI-2 CRIT-..."} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing table lacks %q:\n%s", want, buf.String())
		}
	}
}

func requirementsOutputCommand() (*cobra.Command, *strings.Builder) {
	var buf strings.Builder
	cmd := &cobra.Command{Use: "requirements"}
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(stdctx.Background(), &buf))
	return cmd, &buf
}

func TestRequirementsCommand_ReportsRequirementsInEachFormat(t *testing.T) {
	projectRoot, cleanup := setupTestProject(t)
	defer cleanup()
	secCtx := pkgctx.NewSystemSecurityContext()
	provider, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, projectRoot, provider)
	seedBulkUpdateSupportObjects(t, provider)
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI("BLI-REQ-001", "Requirements item"), objectStatusPlanned)

	for _, format := range []string{"", "json", "yaml"} {
		args := []string{"requirements", "BLI-REQ-001", "--to", "in_progress"}
		if format != "" {
			args = append(args, "--format", format)
		}
		out, err := executeObjectCommandWithFormat(t, projectRoot, provider, cli.OutputFormat(format), args...)
		if format == "" {
			out, err = executeObjectCommand(t, projectRoot, provider, args...)
		}
		if err != nil {
			t.Errorf("requirements format %q failed: %v\n%s", format, err, out)
			continue
		}
		if !strings.Contains(out, "BLI-REQ-001") {
			t.Errorf("requirements format %q output missing object:\n%s", format, out)
		}
		if format == "json" {
			var report map[string]any
			if jsonErr := json.Unmarshal([]byte(out), &report); jsonErr != nil {
				t.Errorf("JSON requirements output invalid: %v\n%s", jsonErr, out)
			}
		}
	}
	if _, err := executeObjectCommand(t, projectRoot, provider, "requirements", "BLI-REQ-404"); err == nil {
		t.Error("requirements for missing object should fail")
	}
}
