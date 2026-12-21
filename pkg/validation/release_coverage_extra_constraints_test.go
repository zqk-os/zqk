package validation

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReleaseCoverageExtraValidatorConstraints(t *testing.T) {
	gv := NewGoValidator()

	if err := gv.validateRequired("category", nil, false); err == nil || !strings.Contains(err.Message, "exists: false") {
		t.Fatalf("missing category error = %+v", err)
	}
	if err := gv.validateRequired("title", "present", true); err != nil {
		t.Fatalf("present required field error = %+v", err)
	}
	if err := gv.validateDatatypeConstraint("count", "text", map[string]any{}); err != nil {
		t.Fatalf("field without type error = %+v", err)
	}
	if err := gv.validateDatatypeConstraint("count", 3, map[string]any{objects.FieldKeyType: "integer"}); err != nil {
		t.Fatalf("integer datatype error = %+v", err)
	}
	if err := gv.validateDatatypeConstraint("count", "three", map[string]any{objects.FieldKeyType: "integer"}); err == nil || err.Rule != "datatype" {
		t.Fatalf("invalid integer error = %+v", err)
	}

	if e, w := gv.validatePatternConstraint("name", 12, map[string]any{"pattern": "^a"}, "goal"); e != nil || w != nil {
		t.Fatalf("non-string pattern input = %+v, %+v", e, w)
	}
	if e, w := gv.validatePatternConstraint("last_run_at", "", map[string]any{"pattern": "^a"}, "goal"); e != nil || w != nil {
		t.Fatalf("optional empty pattern input = %+v, %+v", e, w)
	}
	if e, w := gv.validatePatternConstraint("name", "abc", map[string]any{"pattern": "^a"}, "goal"); e != nil || w != nil {
		t.Fatalf("matching pattern = %+v, %+v", e, w)
	}
	if e, _ := gv.validatePatternConstraint("name", "zzz", map[string]any{"pattern": "^a"}, "goal"); e == nil || e.Rule != "pattern" {
		t.Fatalf("mismatching pattern error = %+v", e)
	}
	if _, w := gv.validatePatternConstraint("name", "zzz", map[string]any{"pattern": "["}, "goal"); w == nil {
		t.Fatal("invalid pattern did not produce a warning")
	}
	if e, _ := gv.validatePatternConstraint("id", "not valid id", map[string]any{"pattern": "^GOAL-"}, objects.KindGoal); e == nil {
		t.Fatal("invalid goal id passed pattern validation")
	}
	if e, _ := gv.validatePatternConstraint("id", "GOAL-1", map[string]any{"pattern": "^GOAL-"}, objects.KindGoal); e != nil {
		t.Fatalf("valid goal id error = %+v", e)
	}

	if err := gv.validateEnumConstraint("status", "x", map[string]any{}); err != nil {
		t.Fatalf("missing enum error = %+v", err)
	}
	if err := gv.validateEnumConstraint("status", "OPEN", map[string]any{"enum": []any{"open"}}); err != nil {
		t.Fatalf("case-insensitive enum error = %+v", err)
	}
	if err := gv.validateEnumConstraint("status", "closed", map[string]any{"enum": []any{"open"}}); err == nil || err.Rule != "in" {
		t.Fatalf("enum mismatch error = %+v", err)
	}
	if !gv.validateIn(2, []any{1, 2}) || gv.validateIn("z", []any{"a"}) {
		t.Fatal("enum membership check is wrong")
	}

	if err := gv.validateLengthConstraints("title", "ab", map[string]any{"min_length": 3}); err == nil || err.Rule != "minLength" {
		t.Fatalf("short string error = %+v", err)
	}
	if err := gv.validateLengthConstraints("title", "abcdef", map[string]any{"min_length": 2, "max_length": 3}); err == nil || err.Rule != "maxLength" {
		t.Fatalf("long string error = %+v", err)
	}
	if err := gv.validateMinLength("items", []any{"a"}, 2); err == nil {
		t.Fatal("short list passed minimum length")
	}
	if err := gv.validateMaxLength("items", []string{"a", "b", "c"}, 2); err == nil {
		t.Fatal("long list passed maximum length")
	}
	if err := gv.validateLengthConstraints("items", []any{"a"}, map[string]any{"min_length": 1, "max_length": 2}); err != nil {
		t.Fatalf("valid list length error = %+v", err)
	}
	if err := gv.validateMinLength("count", 1, 5); err != nil {
		t.Fatalf("non-collection minimum length error = %+v", err)
	}

	long := strings.Repeat("x", 60)
	if w := gv.validateDisplayLength("title", long, map[string]any{}); w == nil || w.Rule != "display_length" {
		t.Fatalf("default display length warning = %+v", w)
	}
	if w := gv.validateDisplayLength("title", "abcdef", map[string]any{"display_length": float64(3)}); w == nil {
		t.Fatal("float display length did not warn")
	}
	if w := gv.validateDisplayLength("title", "abc", map[string]any{"display_length": 3}); w != nil {
		t.Fatalf("short display value warning = %+v", w)
	}
	if w := gv.validateDisplayLength("title", 4, map[string]any{}); w != nil {
		t.Fatalf("non-string display value warning = %+v", w)
	}

	if w := gv.validateSemanticTypeConstraint("ref", "GOAL-1", map[string]any{"semantic_type": "reference"}, &ValidationOptions{}); w != nil {
		t.Fatalf("disabled semantic validation warning = %+v", w)
	}
	opts := &ValidationOptions{ValidateSemanticTypes: true}
	if w := gv.validateSemanticTypeConstraint("ref", "GOAL-1", map[string]any{}, opts); w != nil {
		t.Fatalf("missing semantic type warning = %+v", w)
	}
	if w := gv.validateSemanticTypeConstraint("note", nil, map[string]any{"semantic_type": "text"}, opts); w != nil {
		t.Fatalf("optional nil semantic value warning = %+v", w)
	}
	if w := gv.validateSemanticTypeConstraint("note", " ", map[string]any{"semantic_type": "text"}, opts); w != nil {
		t.Fatalf("optional blank semantic value warning = %+v", w)
	}
}

func TestReleaseCoverageExtraValidatorPreconditionsAndReferences(t *testing.T) {
	gv := NewGoValidator()

	if gv.checkReadyBacklogReferencesPlan(map[string]any{}, nil) {
		t.Fatal("plan without id satisfied backlog membership")
	}
	plan := map[string]any{objects.FieldKeyID: "PRI-1"}
	if gv.checkReadyBacklogReferencesPlan(plan, &ValidationOptions{}) {
		t.Fatal("plan without lookups satisfied backlog membership")
	}
	lookup := &ValidationOptions{
		DependentsLookup: func(string) []string { return []string{"", "GOAL-1", "BLI-err", "BLI-draft", "BLI-2"} },
		ObjectStatusLookup: func(id string) (string, error) {
			switch id {
			case "BLI-err":
				return "", errors.New("missing")
			case "BLI-draft":
				return "draft", nil
			default:
				return " Planned ", nil
			}
		},
	}
	if !gv.checkReadyBacklogReferencesPlan(plan, lookup) {
		t.Fatal("planned backlog dependent did not satisfy membership")
	}
	lookup.ObjectStatusLookup = func(string) (string, error) { return "draft", nil }
	if gv.checkReadyBacklogReferencesPlan(plan, lookup) {
		t.Fatal("draft backlog dependent satisfied membership")
	}

	if !gv.checkWorkflowConstraintsIfSet(map[string]any{}, nil) {
		t.Fatal("unset workflow reference failed")
	}
	withWorkflow := map[string]any{objects.FieldKeyWorkflowRef: " WFL-1 "}
	if gv.checkWorkflowConstraintsIfSet(withWorkflow, nil) {
		t.Fatal("workflow reference without lookup passed")
	}
	wfOpts := &ValidationOptions{ObjectLookup: func(string) (map[string]any, error) {
		return map[string]any{objects.FieldKeyKind: objects.KindWorkflow, objects.FieldKeyEnabled: true}, nil
	}}
	if !gv.checkWorkflowConstraintsIfSet(withWorkflow, wfOpts) {
		t.Fatal("enabled workflow failed constraint")
	}
	wfOpts.ObjectLookup = func(string) (map[string]any, error) {
		return map[string]any{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyEnabled: true}, nil
	}
	if gv.checkWorkflowConstraintsIfSet(withWorkflow, wfOpts) {
		t.Fatal("non-workflow reference passed constraint")
	}
	wfOpts.ObjectLookup = func(string) (map[string]any, error) { return nil, errors.New("missing") }
	if gv.checkWorkflowConstraintsIfSet(withWorkflow, wfOpts) {
		t.Fatal("missing workflow passed constraint")
	}

	if gv.hasNonEmptyField(map[string]any{}, "goal_refs") {
		t.Fatal("missing field reported non-empty")
	}
	if !gv.hasNonEmptyField(map[string]any{"resolved_goal_refs": []any{"GOAL-1"}}, "goal_refs") {
		t.Fatal("resolved overlay field was not recognized")
	}
	if gv.hasNonEmptyField(map[string]any{"title": " "}, "title") || !gv.hasNonEmptyField(map[string]any{"count": 0}, "count") {
		t.Fatal("field emptiness check is wrong")
	}
	if !gv.checkAtLeastField("goal_ref", 0, map[string]any{"goal_refs": []string{"GOAL-1"}}) {
		t.Fatal("plural field did not satisfy singular requirement")
	}
	if !gv.checkAtLeastField("goal_refs", 1, map[string]any{"goal_ref": "GOAL-1"}) {
		t.Fatal("singular field did not satisfy plural requirement")
	}
	if !gv.checkAtLeastField("count", 1, map[string]any{"resolved_count": 4}) {
		t.Fatal("resolved scalar did not satisfy count")
	}
	if gv.checkAtLeastField("goal_refs", 2, map[string]any{"goal_refs": []any{"GOAL-1"}}) || gv.checkAtLeastField("title", 1, map[string]any{"title": ""}) {
		t.Fatal("insufficient field satisfied count")
	}

	if got := stringSliceField(nil); got != nil {
		t.Fatalf("nil string slice = %v", got)
	}
	if got := stringSliceField([]string{"a"}); len(got) != 1 || got[0] != "a" {
		t.Fatalf("string slice = %v", got)
	}
	if got := stringSliceField([]any{"a", " ", 3, "b"}); len(got) != 2 || got[1] != "b" {
		t.Fatalf("mixed slice = %v", got)
	}
	if got := stringSliceField(4); got != nil {
		t.Fatalf("scalar string slice = %v", got)
	}

	for _, value := range []any{nil, "<UNSET>", " ", []any{}, []string{}, map[string]any{}, []int{}, map[string]int{}} {
		if !isEmptyUnknownFieldResidue(value) {
			t.Errorf("value %#v was not treated as empty residue", value)
		}
	}
	if isEmptyUnknownFieldResidue("value") || isEmptyUnknownFieldResidue(3) || isEmptyUnknownFieldResidue([]any{1}) {
		t.Fatal("non-empty value treated as empty residue")
	}

	spec := &objects.Spec{ResolvedFields: map[string]any{"title": map[string]any{"type": "string"}}}
	obj := map[string]any{objects.FieldKeyEpicRefs: []any{}, "title": "keep"}
	stripEmptyUnknownFieldResidue(objects.KindBacklogItem, obj, spec)
	if _, ok := obj[objects.FieldKeyEpicRefs]; ok && !objects.IsCompositionFieldAllowed(objects.KindBacklogItem, objects.FieldKeyEpicRefs, spec) {
		if _, known := spec.ResolvedFields[objects.FieldKeyEpicRefs]; !known {
			t.Fatal("empty unknown epic_refs residue remained")
		}
	}
	stripEmptyUnknownFieldResidue(objects.KindBacklogItem, nil, spec)
	stripEmptyUnknownFieldResidue(objects.KindBacklogItem, obj, nil)

	unknown := map[string]any{
		"title":            "known",
		"mystery":          "value",
		"another":          "value",
		"empty_unknown":    "",
		"unset_unknown":    "<UNSET>",
		"nil_unknown":      nil,
		objects.FieldKeyID: "BLI-1",
	}
	errs := gv.validateUnknownFieldsWithOptions(objects.KindBacklogItem, unknown, spec, nil)
	if len(errs) < 2 || errs[0].Field > errs[1].Field {
		t.Fatalf("unknown field errors = %+v", errs)
	}
	if errs := gv.validateUnknownFieldsWithOptions(objects.KindBacklogItem, unknown, spec, &ValidationOptions{RelaxedUnknownFields: true}); errs != nil {
		t.Fatalf("relaxed unknown fields = %+v", errs)
	}
	errs = gv.validateUnknownFieldsWithOptions(objects.KindBacklogItem, unknown, spec, &ValidationOptions{ModifiedFields: []string{"mystery"}})
	if len(errs) != 1 || errs[0].Field != "mystery" {
		t.Fatalf("modified unknown fields = %+v", errs)
	}
	if errs := gv.validateUnknownFields(objects.KindBacklogItem, unknown, nil); errs != nil {
		t.Fatalf("unknown fields without spec = %+v", errs)
	}

	dups := validateDuplicateRefs(map[string]any{
		"goal_refs":    []any{"GOAL-1", "GOAL-1", "", 2},
		"plan_ref":     "GOAL-1",
		"dependencies": []string{"REQ-1"},
		"title":        "GOAL-1",
	})
	if len(dups) != 2 {
		t.Fatalf("duplicate reference errors = %+v", dups)
	}
	if refs := stringRefsList("REQ-1"); len(refs) != 1 || refs[0] != "REQ-1" {
		t.Fatalf("string reference = %v", refs)
	}
	if stringRefsList("") != nil || stringRefsList(1) != nil {
		t.Fatal("empty or scalar reference list was not empty")
	}
	if escapeSingleQuotes(`a'b\c`) != `a\'b\\c` {
		t.Fatalf("escaped quotes = %q", escapeSingleQuotes(`a'b\c`))
	}
}

func TestReleaseCoverageExtraCrossPlaneReferences(t *testing.T) {
	gv := NewGoValidator()
	if errs := gv.validateCrossPlaneReferences(nil, objects.KindBacklogItem, nil); errs != nil {
		t.Fatalf("nil object errors = %+v", errs)
	}
	obj := map[string]any{
		objects.FieldKeyID:     "BLI-1",
		objects.FieldKeyStatus: "in_progress",
		"goal_refs":            []any{"GOAL-draft", " "},
		"plan_ref":             "PRI-cas",
		"title":                "GOAL-draft",
	}
	opts := &ValidationOptions{
		IsCASBacked:      func(string, string) bool { return true },
		IsDraftPlaneOnly: func(id string) bool { return id == "GOAL-draft" },
	}
	errs := gv.validateCrossPlaneReferences(obj, objects.KindBacklogItem, opts)
	if len(errs) != 1 || errs[0].Field != "goal_refs" || errs[0].Rule != "no_draft_plane_refs_from_cas" {
		t.Fatalf("cross-plane errors = %+v", errs)
	}

	root := t.TempDir()
	target := "GOAL-draft-file"
	sum := sha256.Sum256([]byte(target))
	shard := fmt.Sprintf("%x", sum[:])[:2]
	draft := filepath.Join(root, paths.ProjectDataDir, paths.ObjectDraftsDir, objects.KindGoal, shard, target+".yaml")
	if err := fileutil.MkdirAll(filepath.Dir(draft), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(draft, []byte("id: "+target+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir, paths.ObjectDraftsDir, "note.txt"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !gv.isDraftPlaneOnly(target, &ValidationOptions{ProjectRoot: root}) {
		t.Fatal("draft-only object was not detected")
	}
	index := filepath.Join(root, paths.ProcessInternalDir, "indexes", "cas_id_mappings", objects.KindGoal+".json")
	if err := fileutil.MkdirAll(filepath.Dir(index), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(index, []byte(`{"`+target+`":"hash"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if gv.isDraftPlaneOnly(target, &ValidationOptions{ProjectRoot: root}) {
		t.Fatal("object materialized in CAS was treated as draft-only")
	}
	if gv.isDraftPlaneOnly("GOAL-absent", &ValidationOptions{ProjectRoot: root}) {
		t.Fatal("absent object was treated as draft-only")
	}
	if gv.isDraftPlaneOnly(target, &ValidationOptions{ProjectRoot: t.TempDir()}) {
		t.Fatal("project without drafts reported a draft-only object")
	}
}
