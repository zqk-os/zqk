package object

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/kernelcas/compose"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestWave2ObjectRequirements_DiagnosticsAccumulationAndTable(t *testing.T) {
	if cmd := NewRequirementsCmd(); cmd == nil {
		t.Fatal("expected NewRequirementsCmd")
	}
	cmd, out, proc := newWave2ProcessorWithStub(t, &objectWave2StubStorage{})
	if resolveRequirementsFormat(cmd, proc) != cli.FormatJSON {
		t.Fatalf("expected json format, got %q", resolveRequirementsFormat(cmd, proc))
	}
	lc := &objects.Lifecycle{
		Statuses: []objects.Status{
			{Value: "draft", Origin: true},
			{Value: "planned", Role: string(objects.LifecycleRoleShovelReady)},
			{Value: "complete", Terminal: true, WorkDone: true, Satisfied: true},
		},
		Transitions:     []objects.Transition{{From: "draft", To: "planned"}, {From: "planned", To: "complete"}},
		PercentComplete: objects.PercentCompleteConfig{DefaultByStatus: map[string]any{"draft": 0, "planned": 25, "complete": 100}},
	}
	if findShovelReadyRoleStatus(nil) != "" || findShovelReadyRoleStatus(lc) != "planned" {
		t.Fatal("unexpected findShovelReadyRoleStatus")
	}
	target := &loadedLifecycleTarget{
		id: "BLI-1", kind: objects.KindBacklogItem, lifecycle: lc,
		currentStatus: "draft", currentIdx: 0,
		statuses:       []string{"draft", "planned", "complete"},
		sortedStatuses: []statusWithPercent{{value: "draft", percent: 0}, {value: "planned", percent: 25}, {value: "complete", percent: 100}},
	}
	if next, err := resolveNextPromotionStatus(target); err != nil || next != "planned" {
		t.Fatalf("expected planned next status, got %q %v", next, err)
	}
	target.currentIdx = -1
	if next, err := resolveNextPromotionStatus(target); err != nil || next != "draft" {
		t.Fatalf("expected origin fallback draft, got %q %v", next, err)
	}

	spec := &objects.Spec{ResolvedFields: map[string]any{
		objects.FieldKeyMilestoneRefs:    map[string]any{"type": "list"},
		objects.FieldKeyProblemStatement: map[string]any{"validation": map[string]any{"min_length": int64(20)}},
		"custom_link":                    map[string]any{"semantic_type": "reference"},
	}}
	errs := []validation.ValidationError{
		{Field: "status", Message: validation.PrecondProblemStatementAndAcceptance},
		{Field: compose.FieldCRIShovelReady, Message: "shovel ready unmet"},
		{Field: "", Message: "invalid lifecycle transition from draft to complete"},
		{Field: objects.FieldKeyStatus, Message: "Precondition not met for transition to 'complete': test_case_refs missing"},
		{Field: objects.FieldKeyStatus, Message: "Precondition not met for status 'complete': test_case_refs missing"},
		{Field: objects.FieldKeyStatus, Message: "criteria_refs not satisfied"},
		{Field: objects.FieldKeyStatus, Message: "commit_hashes required"},
		{Field: objects.FieldKeyStatus, Message: "priority_plan must be archived"},
		{Field: objects.FieldKeyMilestoneRef, Message: "milestone missing"},
		{Field: "custom_link", Message: "link required"},
		{Field: objects.FieldKeyTargetDate, Message: "must be at least 10 characters"},
		{Field: objects.FieldKeyArtifacts, Message: "artifacts required"},
		{Field: objects.FieldKeyCommitHashes, Message: "commits required"},
	}
	cand := map[string]any{objects.FieldKeyCriteriaRefs: []any{"CRIT-1"}, objects.FieldKeyPriorityPlanRef: "PRI-1"}
	missing := validationErrorsToMissing(nil, spec, "BLI-1", cand, errs)
	if len(missing) < 8 {
		t.Fatalf("expected >=8 missing requirements, got %d: %+v", len(missing), missing)
	}
	for _, tok := range []string{"requirement_refs|technical_spec_refs", objects.FieldKeyCriteriaRefs, objects.FieldKeyEstimatedEffort, "persona|stakeholders", "unresolved_blocker", "other_tok"} {
		if m := shovelReadyTokenToMissing("zqk", "BLI-1", tok); m.Fix == "" {
			t.Fatalf("expected fix for token %q", tok)
		}
	}
	if resolveAcceptedPrefixes(nil, "goal_refs|criteria_refs") != "GOAL-*|CRIT-*" || !isFieldEmpty(cand, "missing") || isFieldEmpty(cand, objects.FieldKeyCriteriaRefs) {
		t.Fatal("unexpected prefix/empty checks")
	}
	if buildRefFixCommand("zqk", "BLI-1", objects.FieldKeyOwnerRef, "ACC-*") == "" || buildScalarFixCommand("zqk", "BLI-1", "other", "") == "" {
		t.Fatal("unexpected fix commands")
	}
	if err := outputRequirementsTable(cmd, &ObjectRequirementsReport{ID: "BLI-1", Kind: objects.KindBacklogItem, CurrentStatus: "draft", Target: "planned", Ready: true}); err != nil {
		t.Fatalf("outputRequirementsTable(ready): %v", err)
	}
	if err := outputRequirementsTable(cmd, &ObjectRequirementsReport{ID: "BLI-1", Kind: objects.KindBacklogItem, CurrentStatus: "draft", Target: "planned", Missing: missing}); err != nil || !strings.Contains(out.String(), "Ready: NO") {
		t.Fatalf("outputRequirementsTable(not-ready): out=%q err=%v", out.String(), err)
	}
}

func newWave2MissingReadProc(t *testing.T) (*cobra.Command, *cli.Processor) {
	t.Helper()
	stub := &objectWave2StubStorage{
		readFn: func(context.Context, *storage.SecurityContext, string) (map[string]any, error) {
			return nil, errors.New("missing")
		},
	}
	cmd, _, proc := newWave2ProcessorWithStub(t, stub)
	return cmd, proc
}

func TestWave2ObjectUpdateHelpers_FlagsHashAndRefParsing(t *testing.T) {
	cmd, proc := newWave2MissingReadProc(t)
	cmd.Flags().StringArray("field", nil, "")
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("data", "", "")

	if readOptionalFlag(nil, "field", (*pflag.FlagSet).GetStringArray) != nil {
		t.Fatal("expected nil for nil cmd")
	}
	if err := cmd.Flags().Set("field", "meta.tag=v1"); err != nil {
		t.Fatalf("set field: %v", err)
	}
	if err := cmd.Flags().Set("field", "tags+=x"); err != nil {
		t.Fatalf("set field append: %v", err)
	}
	upd, err := buildUpdatesFromFieldFlags(cmd, proc, map[string]any{"tags": []any{"a"}})
	if err != nil || upd["meta"] == nil {
		t.Fatalf("buildUpdatesFromFieldFlags failed: upd=%v err=%v", upd, err)
	}
	nested := map[string]any{"a": "scalar"}
	setNestedMap(nested, nil, 1)
	setNestedMap(nested, []string{"a", "b"}, 2)
	if nested["a"].(map[string]any)["b"] != 2 {
		t.Fatalf("unexpected setNestedMap: %v", nested)
	}

	// validateFileHash + loadUpdatesFromFile + extractObjectIDFromUpdateFile + loadUpdatesFromData
	root := t.TempDir()
	body := []byte("id: GOAL-9\ntitle: Updated\n")
	hash := storage.CalculateSHA256Hash(body)
	goodPath := filepath.Join(root, hash+".yaml")
	badPath := filepath.Join(root, strings.Repeat("0", 64)+".yaml")
	if err := fileutil.WriteFile(goodPath, body, 0600); err != nil {
		t.Fatalf("write goodPath: %v", err)
	}
	if err := fileutil.WriteFile(badPath, body, 0600); err != nil {
		t.Fatalf("write badPath: %v", err)
	}
	if err := validateFileHash(filepath.Join(root, "plain.yaml")); err != nil {
		t.Fatalf("plain filename should skip hash check: %v", err)
	}
	if err := validateFileHash(goodPath); err != nil {
		t.Fatalf("matching hash file failed: %v", err)
	}
	if err := validateFileHash(badPath); err == nil {
		t.Fatal("expected mismatch error for badPath")
	}
	if err := cmd.Flags().Set("file", goodPath); err != nil {
		t.Fatalf("set file: %v", err)
	}
	if id, err := extractObjectIDFromUpdateFile(cmd, proc); err != nil || id != "GOAL-9" {
		t.Fatalf("extractObjectIDFromUpdateFile: id=%q err=%v", id, err)
	}
	if err := cmd.Flags().Set("data", `{"title":"Inline"}`); err != nil {
		t.Fatalf("set data: %v", err)
	}
	if d, err := loadUpdatesFromData(cmd, proc); err != nil || d["title"] != "Inline" {
		t.Fatalf("loadUpdatesFromData: d=%v err=%v", d, err)
	}
}

func TestWave2ObjectUpdateHelpers_RefFlagAndRelatedValidation(t *testing.T) {
	cmd, proc := newWave2MissingReadProc(t)
	// parseRefFlag, stringSliceToAny, refIDFromRef, currentRefFieldValue, validateAddRefRelatedObject
	if f, v, err := parseRefFlag("goal_refs=GOAL-1"); err != nil || f != "goal_refs" || v != "GOAL-1" {
		t.Fatalf("parseRefFlag(=): %q %q %v", f, v, err)
	}
	if f, v, err := parseRefFlag("goal_ref:GOAL-2"); err != nil || f != "goal_ref" || v != "GOAL-2" {
		t.Fatalf("parseRefFlag(:): %q %q %v", f, v, err)
	}
	if _, _, err := parseRefFlag("broken"); err == nil {
		t.Fatal("expected error for broken ref flag")
	}
	if len(stringSliceToAny([]string{"a", "b"})) != 2 || refIDFromRef("GOAL-1") != "GOAL-1" {
		t.Fatal("unexpected stringSliceToAny/refIDFromRef")
	}
	if isSl, _, sl := currentRefFieldValue("goal_refs", map[string]any{}, nil, map[string]any{"goal_refs": []any{"GOAL-1"}}); !isSl || len(sl) != 1 {
		t.Fatalf("unexpected currentRefFieldValue slice: %v %v", isSl, sl)
	}
	if isSl, single, sl := currentRefFieldValue("goal_ref", map[string]any{"goal_ref": "GOAL-2"}, nil, map[string]any{}); isSl || single != "GOAL-2" || len(sl) != 0 {
		t.Fatalf("unexpected currentRefFieldValue single: %v %q", isSl, single)
	}
	if err := validateAddRefRelatedObject(cmd, proc, map[string]any{objects.FieldKeyID: "GOAL-1"}, nil, nil, "GOAL-1", "GOAL-1", false); err == nil {
		t.Fatal("expected self-ref error")
	}
	if err := validateAddRefRelatedObject(cmd, proc, map[string]any{objects.FieldKeyID: "GOAL-1"}, nil, nil, "GOAL-2", "GOAL-2", true); err != nil {
		t.Fatalf("expected relaxed missing target to pass, got %v", err)
	}
	if err := validateAddRefRelatedObject(cmd, proc, map[string]any{objects.FieldKeyID: "GOAL-1"}, nil, nil, "GOAL-2", "GOAL-2", false); err == nil {
		t.Fatal("expected strict missing target to fail")
	}
}

func TestWave2ObjectRef_OptionsSourceTargetAndPlanGate(t *testing.T) {
	if cmd := NewRefCmd(); cmd == nil || len(cmd.Commands()) < 2 {
		t.Fatal("expected NewRefCmd with add/remove subcommands")
	}
	stub := &objectWave2StubStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "GOAL-1" {
				return map[string]any{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: "active"}, nil
			}
			if id == "REQ-1" {
				return map[string]any{objects.FieldKeyID: "REQ-1", objects.FieldKeyKind: objects.KindRequirement, objects.FieldKeyStatus: "active"}, nil
			}
			return nil, storage.ErrObjectNotFound
		},
	}
	cmd, _, proc := newWave2ProcessorWithStub(t, stub)
	cmd.Flags().Bool("override", false, "")
	cmd.Flags().Bool("force", true, "")
	cmd.Flags().String("field", "goal_refs", "")
	cmd.Flags().String("reason-code", "HOTFIX", "")
	cmd.Flags().Bool("all", true, "")
	cmd.Flags().String("kind", objects.KindGoal, "")
	cmd.Flags().Bool("park", false, "")

	addOpts := readRefAddOptions(cmd)
	remOpts := readRefRemoveOptions(cmd)
	if !addOpts.override || addOpts.explicitField != "goal_refs" || !remOpts.allFlag || remOpts.kindFlag != objects.KindGoal {
		t.Fatalf("unexpected ref options: add=%+v rem=%+v", addOpts, remOpts)
	}
	if readStringFlagOrDefault(cmd, "nonexistent") != "" {
		t.Fatal("expected empty string for nonexistent flag")
	}
	if _, err := buildRefUpdateContext(cmd, proc, "GOAL-1", objects.KindGoal, false, ""); err != nil {
		t.Fatalf("buildRefUpdateContext(normal): %v", err)
	}
	if _, err := buildRefUpdateContext(cmd, proc, "CUSTOM-1", "custom_kind", true, ""); err != nil {
		t.Fatalf("buildRefUpdateContext(override non-core): %v", err)
	}

	if _, err := loadRefSourceState(cmd, proc, "MISSING-1"); err == nil {
		t.Fatal("expected missing source error")
	}
	src, err := loadRefSourceState(cmd, proc, "GOAL-1")
	if err != nil || src.id != "GOAL-1" || src.kind != objects.KindGoal {
		t.Fatalf("loadRefSourceState failed: %+v %v", src, err)
	}
	if _, _, _, err := resolveAndReadRefTarget(cmd, proc, "GOAL-1", "GOAL-1"); err == nil {
		t.Fatal("expected self-reference error")
	}
	if _, _, _, err := resolveAndReadRefTarget(cmd, proc, "GOAL-1", "MISSING-2"); err == nil {
		t.Fatal("expected missing target error")
	}
	if tid, tk, _, err := resolveAndReadRefTarget(cmd, proc, "GOAL-1", "REQ-1"); err != nil || tid != "REQ-1" || tk != objects.KindRequirement {
		t.Fatalf("resolveAndReadRefTarget failed: tid=%q tk=%q err=%v", tid, tk, err)
	}

	// validatePlanAssociationGate: terminal child, terminal plan, sealed without override, sealed no reason, sealed ok, open ok
	if _, err := validatePlanAssociationGate(cmd, objects.KindBacklogItem, "BLI-1", "complete", "PRI-1", "planned", refAddOptions{}); err == nil {
		t.Fatal("expected terminal child rejection")
	}
	if _, err := validatePlanAssociationGate(cmd, objects.KindBacklogItem, "BLI-1", "planned", "PRI-1", "completed", refAddOptions{}); err == nil {
		t.Fatal("expected terminal plan rejection")
	}
	if _, err := validatePlanAssociationGate(cmd, objects.KindBacklogItem, "BLI-1", "planned", "PRI-1", objects.ObjectStatusInProgress, refAddOptions{}); err == nil {
		t.Fatal("expected sealed plan rejection without override")
	}
	if _, err := validatePlanAssociationGate(cmd, objects.KindBacklogItem, "BLI-1", "planned", "PRI-1", objects.ObjectStatusInProgress, refAddOptions{override: true}); err == nil {
		t.Fatal("expected sealed plan rejection without reason-code")
	}
	if pid, err := validatePlanAssociationGate(cmd, objects.KindBacklogItem, "BLI-1", "planned", "PRI-1", objects.ObjectStatusInProgress, refAddOptions{override: true, reasonCode: "R1"}); err != nil || pid != "PRI-1" {
		t.Fatalf("expected override pass on sealed plan, got pid=%q err=%v", pid, err)
	}
	if pid, err := validatePlanAssociationGate(cmd, objects.KindBacklogItem, "BLI-1", "planned", "PRI-1", "planned", refAddOptions{}); err != nil || pid != "" {
		t.Fatalf("expected open plan pass, got pid=%q err=%v", pid, err)
	}
}
