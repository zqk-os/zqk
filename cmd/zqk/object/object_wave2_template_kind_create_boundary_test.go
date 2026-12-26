package object

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2ObjectTemplate_GenerateFieldsAndPlaceholders(t *testing.T) {
	if getCommandOutputWriter(&cobra.Command{}) != nil {
		t.Fatal("expected nil output writer for nil context")
	}
	if cmd := NewTemplateCmd(); cmd == nil || !strings.Contains(cmd.Long, "Canonical draft path") {
		t.Fatal("unexpected NewTemplateCmd")
	}

	kindFields := &objects.KindFields{
		SpecializedFields: []objects.FieldInfo{{Name: "criteria_refs"}},
		AllFields: []objects.FieldInfo{
			{Name: "kind", Type: "string", Required: true},
			{Name: "schema_version", Type: "string", Required: true},
			{Name: "title", Type: "string", Required: true, Description: "Line 1\n\nLine 2"},
			{Name: "status", Type: "string", Required: true},
			{Name: objects.FieldKeyCreatedAt, Type: "string", Required: true},
			{Name: objects.FieldKeyCreatedBy, Type: "string", Required: true},
			{Name: "priority", Type: "enum", EnumValues: []string{"high", "low"}, Description: "Priority"},
			{Name: "count", Type: "integer"},
			{Name: "flag", Type: "boolean"},
			{Name: "tags", Type: "list"},
			{Name: "meta", Type: "map"},
			{Name: "empty_enum", Type: "enum"},
			{Name: "untyped_opt", Description: "No type"},
			{Name: "custom_other", Type: "unknown_type"},
			{Name: "criteria_refs", Type: "list"},
			{Name: "skipped_ref", Type: "string"},
			{Name: "parent_ref", Type: "reference", SemanticType: "goal"},
		},
	}

	tpl := generateTemplate(objects.KindAgentTask, kindFields, nil, nil)
	for _, want := range []string{"kind: agent_task", "artifacts:", "criteria_refs:", "2026-01-01T00:00:00Z", `Valid values: "high", "low"`} {
		if !strings.Contains(tpl, want) {
			t.Fatalf("expected %q in template:\n%s", want, tpl)
		}
	}
	if strings.Contains(tpl, "skipped_ref") {
		t.Fatalf("expected non-specialized optional ref skipped_ref omitted:\n%s", tpl)
	}

	// Ref placeholder & include predicates across zqk_session and persona kinds
	if isReferenceField(nil) || isOptionalRefField(nil) || isOptionalRefField(&objects.FieldInfo{Name: "goal_ref", Required: true}) {
		t.Fatal("unexpected ref predicate on nil/required field")
	}
	if p := getPlaceholderValue(&objects.FieldInfo{Name: "goal_ref", Type: "reference", SemanticType: "goal"}, ""); !strings.Contains(p, "goal:ID-###") {
		t.Fatalf("unexpected typed ref placeholder: %q", p)
	}
	if p := getPlaceholderValue(&objects.FieldInfo{Name: "goal_ref", Type: "reference"}, ""); !strings.Contains(p, "REF-ID-001") {
		t.Fatalf("unexpected untyped ref placeholder: %q", p)
	}
	if !shouldIncludeOptionalRefInTemplate(objects.KindZqkSession, objects.FieldKeyAgentID, false) ||
		!shouldIncludeOptionalRefInTemplate(objects.KindPersona, objects.FieldKeyGoalRefs, false) ||
		shouldIncludeOptionalRefInTemplate(objects.KindGoal, "other_ref", false) {
		t.Fatal("unexpected shouldIncludeOptionalRefInTemplate results")
	}
}

func TestWave2ObjectKindCmd_ShortSentenceRegistrarAndCompletions(t *testing.T) {
	if s := kindCommandShort(""); !strings.Contains(s, "Operations for a specific object kind") {
		t.Fatalf("unexpected empty kindCommandShort: %q", s)
	}
	if s := kindCommandShort("nonexistent_kind_xyz"); !strings.Contains(s, "schema registered") {
		t.Fatalf("unexpected fallback kindCommandShort: %q", s)
	}
	if firstHelpSentence("   ", 50) != "" {
		t.Fatal("expected empty firstHelpSentence for whitespace")
	}
	if got := firstHelpSentence("Lifecycle: goal\nFirst sentence here. Second sentence.", 96); got != "First sentence here." {
		t.Fatalf("unexpected firstHelpSentence: %q", got)
	}
	if got := firstHelpSentence("Lifecycle: only_lifecycle", 12); !strings.HasSuffix(got, "…") {
		t.Fatalf("expected truncated firstHelpSentence, got %q", got)
	}

	rootCmd := &cobra.Command{Use: "object"}
	rootCmd.AddGroup(&cobra.Group{ID: objectHelpGroupKinds, Title: "Kinds"})
	RegisterKindCommandsForKinds(rootCmd, []string{objects.KindGoal, objects.KindGoal})
	if kc := NewKindCmd(); kc == nil || kc.PersistentPreRunE == nil {
		t.Fatal("expected NewKindCmd with PersistentPreRunE")
	}
	// Exercise PackKindRegistrar add/attach/clear
	called := false
	SetPackKindRegistrar(nil)
	AddPackKindRegistrar(nil)
	SetPackKindRegistrar(func(*cobra.Command) { called = true })
	AddPackKindRegistrar(func(*cobra.Command) {})
	t.Cleanup(func() { SetPackKindRegistrar(nil) })
	attachDiscoveredKindCommands(rootCmd, []string{objects.KindRequirement})
	if !called {
		t.Fatal("expected pack kind registrar invoked")
	}

	// runKindFields error guards (no parent / empty kind)
	orphan := newKindFieldsCmd()
	if err := runKindFields(orphan, nil); err == nil {
		t.Fatal("expected error when fields has no parent")
	}

	// Completion helpers smoke coverage
	for _, fn := range []func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective){
		kindCompletion, completeGroupBy, completeSortBy, completeFilterField, completeListProjectFields, completeGetProjectFields,
	} {
		if _, dir := fn(rootCmd, []string{"GOAL-1"}, ""); dir < 0 {
			t.Fatalf("unexpected negative completion directive: %v", dir)
		}
	}
}

func TestWave2ObjectCreateHelpers_StatusGuardRepairDraftAndCreateFlows(t *testing.T) {
	// handleKindSynonym + writeCreateRepairDraft + guardManualStatusOnCreate
	syn := map[string]any{objects.FieldKeyKind: objects.KindGoal}
	handleKindSynonym(syn)
	if syn[objects.FieldKeyKind] != objects.KindSynonym || syn[objects.FieldKeyTargetKind] != objects.KindGoal {
		t.Fatalf("unexpected handleKindSynonym result: %v", syn)
	}
	root := t.TempDir()
	draftPath, err := writeCreateRepairDraft(root, objects.KindGoal, "GOAL:1/2", map[string]any{"title": "T"})
	if err != nil || !strings.Contains(filepath.Base(draftPath), "GOAL-1-2") {
		t.Fatalf("writeCreateRepairDraft failed: path=%q err=%v", draftPath, err)
	}
	if _, err := fileutil.Stat(draftPath); err != nil {
		t.Fatalf("expected repair draft file on disk: %v", err)
	}
	if draftEmpty, err := writeCreateRepairDraft(root, objects.KindGoal, "", map[string]any{"title": "T"}); err != nil || !strings.Contains(draftEmpty, "unknown-id") {
		t.Fatalf("expected unknown-id fallback, got %q %v", draftEmpty, err)
	}

	cmd, _, proc := newWave2ProcessorWithStub(t, &objectWave2StubStorage{})
	cmd.Flags().Bool("promote", false, "")
	cmd.Flags().Bool("override", false, "")
	cmd.Flags().Bool("dry-run", false, "")

	// guardManualStatusOnCreate: empty/nil allowed, non-origin blocked without --override, allowed with --promote
	if err := guardManualStatusOnCreate(cmd, proc, objects.KindGoal, map[string]any{}); err != nil {
		t.Fatalf("expected nil for unset status: %v", err)
	}
	if err := guardManualStatusOnCreate(cmd, proc, objects.KindGoal, map[string]any{objects.FieldKeyStatus: "completed"}); err == nil {
		t.Fatal("expected manual status error without --promote/--override")
	}
	if err := cmd.Flags().Set("promote", "true"); err != nil {
		t.Fatalf("set promote: %v", err)
	}
	if err := guardManualStatusOnCreate(cmd, proc, objects.KindGoal, map[string]any{objects.FieldKeyStatus: "completed"}); err != nil {
		t.Fatalf("expected promote to allow status: %v", err)
	}
	if err := ensureKindMatches(map[string]any{objects.FieldKeyKind: objects.KindGoal}, objects.KindSynonym, proc); err != nil {
		t.Fatalf("ensureKindMatches synonym: %v", err)
	}
	obj := map[string]any{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "T"}
	normalizeObjectData(obj, objects.KindGoal, proc)
	if _, err := handleDryRun(cmd, obj, objects.KindGoal, proc); err != nil {
		t.Fatalf("handleDryRun: %v", err)
	}
}

func TestWave2ObjectCreateHelpers_ExecuteForceAndRepairDraft(t *testing.T) {
	var created, updated bool
	var createErr, readErr error
	stub := &objectWave2StubStorage{
		createFn: func(context.Context, *storage.SecurityContext, map[string]any) error {
			created = true
			return createErr
		},
		readFn: func(context.Context, *storage.SecurityContext, string) (map[string]any, error) {
			if readErr != nil {
				return nil, readErr
			}
			return map[string]any{objects.FieldKeyID: "GOAL-1"}, nil
		},
		updateFn: func(context.Context, *storage.SecurityContext, string, map[string]any) error {
			updated = true
			return nil
		},
	}
	cmd, out, proc := newWave2ProcessorWithStub(t, stub)
	obj := map[string]any{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "T"}
	if err := executeObjectStorageCreate(cmd, proc, obj, objects.KindGoal, "", false, true, true); err != nil || !created || out.Len() == 0 {
		t.Fatalf("executeObjectStorageCreate happy path failed: created=%v out=%q err=%v", created, out.String(), err)
	}
	createErr = storage.ErrObjectExists
	if err := executeObjectStorageCreate(cmd, proc, obj, objects.KindGoal, "", true, false, false); err != nil || !updated {
		t.Fatalf("executeObjectStorageCreate --force failed: updated=%v err=%v", updated, err)
	}
	createErr = nil
	readErr = errors.New("readback miss")
	if err := emitCreateRepairDraft(cmd, proc, obj, objects.KindGoal, "GOAL-1", errors.New("flush lag"), readErr); err == nil {
		t.Fatal("expected repair_draft error return")
	}
}
