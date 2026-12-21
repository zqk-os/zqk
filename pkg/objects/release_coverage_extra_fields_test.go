package objects

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReleaseCoverageExtraSnapshotHandlers(t *testing.T) {
	mapped, err := ApplyFieldHandler("GOAL-1", &SnapableFieldHandler{
		Handler: "reference",
		Params:  map[string]any{"mapping": map[string]any{"GOAL-1": "GOAL-2"}},
	}, nil)
	if err != nil || mapped != "GOAL-2" {
		t.Fatalf("mapped reference = %v, err %v", mapped, err)
	}

	typed, err := applyReferenceHandler("GOAL-3", map[string]any{
		"mapping": map[string]string{"GOAL-3": "GOAL-4"},
	})
	if err != nil || typed != "GOAL-4" {
		t.Fatalf("typed mapping = %v, err %v", typed, err)
	}

	prefixed, err := applyReferenceHandler(12, map[string]any{
		"mapping": map[string]any{},
		"prefix":  "copy-",
	})
	if err != nil || prefixed != "copy-12" {
		t.Fatalf("prefixed reference = %v, err %v", prefixed, err)
	}

	unchanged, err := applyReferenceHandler("GOAL-9", map[string]any{"mapping": map[string]any{}})
	if err != nil || unchanged != "GOAL-9" {
		t.Fatalf("unmapped reference = %v, err %v", unchanged, err)
	}
	if _, err := applyReferenceHandler("GOAL-1", nil); err == nil || !strings.Contains(err.Error(), "requires a mapping") {
		t.Fatalf("missing mapping error = %v", err)
	}

	stamp := time.Date(2026, 12, 20, 15, 4, 5, 0, time.FixedZone("offset", 2*3600))
	got, err := applyTimestampHandler(stamp, nil)
	if err != nil || got != "2026-12-20T13:04:05Z" {
		t.Fatalf("time.Time timestamp = %v, err %v", got, err)
	}
	for _, input := range []string{"2026-12-20T13:04:05.123Z", "2026-12-20T13:04:05Z", "2026-12-20 13:04:05", "2026-12-20"} {
		got, err := applyTimestampHandler(input, map[string]any{"format": "2006-01-02"})
		if err != nil || got != "2026-12-20" {
			t.Errorf("timestamp %q = %v, err %v", input, got, err)
		}
	}
	if _, err := applyTimestampHandler("not a date", nil); err == nil || !strings.Contains(err.Error(), "could not parse") {
		t.Fatalf("invalid timestamp error = %v", err)
	}
	if _, err := applyTimestampHandler(42, nil); err == nil || !strings.Contains(err.Error(), "cannot normalize") {
		t.Fatalf("unsupported timestamp error = %v", err)
	}

	transforms := []struct {
		name  string
		value any
		want  any
	}{
		{"lower", "AbC", "abc"},
		{" LOWERCASE ", "AbC", "abc"},
		{"upper", "AbC", "ABC"},
		{"uppercase", "AbC", "ABC"},
		{"trim", "  AbC  ", "AbC"},
	}
	for _, tc := range transforms {
		got, err := applyTransformHandler(tc.value, map[string]any{"transform": tc.name})
		if err != nil || got != tc.want {
			t.Errorf("transform %q = %v, err %v", tc.name, got, err)
		}
	}
	got, err = applyTransformHandler("AbC", map[string]any{"function": "upper"})
	if err != nil || got != "ABC" {
		t.Fatalf("function transform = %v, err %v", got, err)
	}
	for _, name := range []string{"lower", "upper", "trim"} {
		if _, err := applyTransformHandler(7, map[string]any{"transform": name}); err == nil || !strings.Contains(err.Error(), "requires a string") {
			t.Errorf("non-string %s error = %v", name, err)
		}
	}
	if _, err := applyTransformHandler("x", map[string]any{"transform": "reverse"}); err == nil || !strings.Contains(err.Error(), "unsupported snapshot transform") {
		t.Fatalf("unsupported transform error = %v", err)
	}

	sum256 := sha256.Sum256([]byte("secret"))
	hashed, err := applyHashHandler("secret", nil)
	if err != nil || hashed != hex.EncodeToString(sum256[:]) {
		t.Fatalf("sha256 = %v, err %v", hashed, err)
	}
	sum512 := sha512.Sum512([]byte("secret"))
	hashed, err = applyHashHandler("secret", map[string]any{FieldKeyAlgorithm: " SHA512 "})
	if err != nil || hashed != hex.EncodeToString(sum512[:]) {
		t.Fatalf("sha512 = %v, err %v", hashed, err)
	}
	if _, err := applyHashHandler("secret", map[string]any{FieldKeyAlgorithm: "md5"}); err == nil {
		t.Fatal("unsupported hash algorithm should fail")
	}
	if _, err := applyHashHandler(make(chan int), nil); err == nil {
		t.Fatal("unencodable hash value should fail")
	}
	numberHash, err := applyHashHandler(5, nil)
	if err != nil {
		t.Fatal(err)
	}
	expectedNumber := sha256.Sum256([]byte("5"))
	if numberHash != hex.EncodeToString(expectedNumber[:]) {
		t.Fatalf("numeric hash = %v", numberHash)
	}

	if got, err := applyRedactHandler("token=abc", map[string]any{"replacement": "[hidden]"}); err != nil || got != "[hidden]" {
		t.Fatalf("full redaction = %v, err %v", got, err)
	}
	if got, err := applyRedactHandler("token=abc", map[string]any{"pattern": `token=\w+`}); err != nil || got != "***" {
		t.Fatalf("pattern redaction = %v, err %v", got, err)
	}
	if _, err := applyRedactHandler("token", map[string]any{"pattern": "["}); err == nil {
		t.Fatal("invalid redaction pattern should fail")
	}
	if got, err := applyRedactHandler(9, nil); err != nil || got != 9 {
		t.Fatalf("non-string redaction = %v, err %v", got, err)
	}

	if got, err := ApplyFieldHandler("keep", nil, nil); err != nil || got != "keep" {
		t.Fatalf("nil handler = %v, err %v", got, err)
	}
	if got, err := ApplyFieldHandler("keep", &SnapableFieldHandler{Handler: "include"}, nil); err != nil || got != "keep" {
		t.Fatalf("include = %v, err %v", got, err)
	}
	for _, handler := range []string{"exclude", "null"} {
		if got, err := ApplyFieldHandler("drop", &SnapableFieldHandler{Handler: handler}, nil); err != nil || got != nil {
			t.Errorf("%s = %v, err %v", handler, got, err)
		}
	}
	if got, err := ApplyFieldHandler("keep", &SnapableFieldHandler{Handler: "custom"}, nil); err != nil || got != "keep" {
		t.Fatalf("unknown handler = %v, err %v", got, err)
	}
	conditional := &SnapableFieldHandler{
		Handler:   "exclude",
		Condition: map[string]any{"security": "secret"},
	}
	if got, err := ApplyFieldHandler("visible", conditional, map[string]any{"security": "public"}); err != nil || got != "visible" {
		t.Fatalf("unmet condition = %v, err %v", got, err)
	}
	if got, err := ApplyFieldHandler("hidden", conditional, map[string]any{"security": "secret"}); err != nil || got != nil {
		t.Fatalf("met condition = %v, err %v", got, err)
	}
}

func TestReleaseCoverageExtraSnapshotConditionsAndFilters(t *testing.T) {
	tagCondition := map[string]any{"field_tags": map[string]any{"$has": "pii"}}
	if !evaluateCondition(tagCondition, map[string]any{"field_tags": []any{"pii", 3}}) {
		t.Error("field_tags condition did not match")
	}
	if !evaluateCondition(tagCondition, map[string]any{FieldKeyTags: []any{"pii"}}) {
		t.Error("legacy tags condition did not match")
	}
	if evaluateCondition(tagCondition, map[string]any{"field_tags": []any{"public"}}) {
		t.Error("unrelated tag matched")
	}
	if evaluateCondition(map[string]any{"security": "secret"}, map[string]any{"security": 1}) {
		t.Error("non-string security matched")
	}
	if evaluateCondition(map[string]any{"unknown": true}, map[string]any{}) {
		t.Error("unknown condition matched")
	}

	defaults, err := parseListFilter(map[string]any{"sort_by": "null"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := defaults["sort_by"]; ok {
		t.Errorf("null sort_by retained: %v", defaults)
	}
	if defaults["sort_asc"] != true || defaults["limit"] != 0 {
		t.Errorf("default filter = %v", defaults)
	}
	filters := map[string]any{"status": "open"}
	parsed, err := parseListFilter(map[string]any{
		"filters":  filters,
		"sort_by":  "created_at",
		"sort_asc": false,
		"limit":    25,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(parsed["filters"], filters) || parsed["sort_by"] != "created_at" || parsed["sort_asc"] != false || parsed["limit"] != 25 {
		t.Fatalf("parsed filter = %v", parsed)
	}
}

func TestReleaseCoverageExtraCompanionFiles(t *testing.T) {
	valid := map[string]string{
		"references/guide.md": "guide",
		"scripts/run.sh":      "echo ok",
	}
	for _, path := range []string{"", "a\x00b", `dir\file.md`, "/abs.md", "C:/drive.md", "a//b.md", "a/./b.md", "../up.md", "dir/../b.md", "SKILL.md", "skill.md"} {
		if _, err := ValidateCompanionFilePath(path); err == nil {
			t.Errorf("path %q was accepted", path)
		}
	}
	if got, err := ValidateCompanionFilePath("references/guide.md"); err != nil || got != "references/guide.md" {
		t.Fatalf("valid companion path = %q, err %v", got, err)
	}

	if got, err := ExtractCompanionFiles(nil); err != nil || got != nil {
		t.Fatalf("nil object = %v, err %v", got, err)
	}
	if got, err := ExtractCompanionFiles(map[string]any{}); err != nil || got != nil {
		t.Fatalf("absent companion files = %v, err %v", got, err)
	}
	if got, err := ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: nil}); err != nil || got != nil {
		t.Fatalf("nil companion files = %v, err %v", got, err)
	}

	got, err := ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: valid})
	if err != nil || !reflect.DeepEqual(got, valid) {
		t.Fatalf("string map = %v, err %v", got, err)
	}
	got, err = ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: map[string]any{"references/guide.md": "guide"}})
	if err != nil || got["references/guide.md"] != "guide" {
		t.Fatalf("any map = %v, err %v", got, err)
	}
	got, err = ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: map[any]any{"scripts/run.sh": "echo ok"}})
	if err != nil || got["scripts/run.sh"] != "echo ok" {
		t.Fatalf("legacy map = %v, err %v", got, err)
	}

	for name, raw := range map[string]any{
		"empty string map": map[string]string{},
		"empty any map":    map[string]any{},
		"empty legacy map": map[any]any{},
	} {
		got, err := ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: raw})
		if err != nil || got != nil {
			t.Errorf("%s = %v, err %v", name, got, err)
		}
	}
	if _, err := ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: "text"}); err == nil || !strings.Contains(err.Error(), "must be a map") {
		t.Fatalf("non-map error = %v", err)
	}
	if _, err := ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: map[string]any{"a.md": 1}}); err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Fatalf("non-string content error = %v", err)
	}
	if _, err := ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: map[string]any{"../a.md": "x"}}); err == nil {
		t.Fatal("invalid path in any map should fail")
	}
	if _, err := ExtractCompanionFiles(map[string]any{FieldKeyCompanionFiles: map[string]string{"../a.md": "x"}}); err == nil {
		t.Fatal("invalid path in string map should fail")
	}
	if _, err := validateCompanionLegacyMap(map[any]any{1: "x"}); err == nil || !strings.Contains(err.Error(), "key must be a string") {
		t.Fatalf("non-string legacy key error = %v", err)
	}
	if _, err := validateCompanionLegacyMap(map[any]any{"a.md": 1}); err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Fatalf("non-string legacy content error = %v", err)
	}
	if _, err := validateCompanionLegacyMap(map[any]any{"../a.md": "x"}); err == nil {
		t.Fatal("invalid legacy path should fail")
	}
}

func TestReleaseCoverageExtraMutationCoercion(t *testing.T) {
	CoerceUpdateFields(KindBacklogItem, nil)
	CoerceMutationFields(KindBacklogItem, nil)

	requirement := map[string]any{
		"type":              "functional",
		"requirement_type":  "functional",
		"requirement_refs-": "REQ-1",
		"estimated_effort":  2,
		"actual_effort":     1,
		"goal_refs":         "GOAL-1, GOAL-2, GOAL-1",
	}
	CoerceUpdateFields(KindRequirement, requirement)
	for _, key := range []string{"type", "requirement_type", "requirement_refs-", "estimated_effort", "actual_effort"} {
		if _, ok := requirement[key]; ok {
			t.Errorf("requirement field %s was not removed", key)
		}
	}
	if got := requirement["goal_refs"]; !reflect.DeepEqual(got, []string{"GOAL-1", "GOAL-2"}) {
		t.Errorf("goal_refs = %#v", got)
	}

	testCase := map[string]any{"kind": KindTestCase, "goal_refs": []any{"GOAL-1"}, "requirement_refs-": "REQ-1"}
	CoerceUpdateFields("", testCase)
	if _, ok := testCase["goal_refs"]; ok {
		t.Error("test case goal_refs was not removed")
	}
	if _, ok := testCase["requirement_refs-"]; ok {
		t.Error("test case requirement_refs- was not removed")
	}

	persona := map[string]any{"kind": KindPersona, "name": "Reviewer"}
	CoerceUpdateFields("", persona)
	if persona[FieldKeyTitle] != "Reviewer" {
		t.Errorf("persona title = %v", persona[FieldKeyTitle])
	}
	if _, ok := persona["name"]; ok {
		t.Error("persona name was retained")
	}
	placeholder := map[string]any{"name": "required"}
	CoercePersonaTitleAndName(placeholder)
	if _, ok := placeholder[FieldKeyTitle]; ok {
		t.Error("placeholder persona name became the title")
	}
	CoercePersonaTitleAndName(nil)

	plan := map[string]any{
		FieldKeyRequirementRefs:   []string{"REQ-1"},
		"requirement_ref":         "REQ-2",
		FieldKeyRelatedObjectRefs: []string{"REQ-1", "GOAL-1"},
	}
	CoerceUpdateFields(KindPriorityPlan, plan)
	related, ok := plan[FieldKeyRelatedObjectRefs].([]string)
	if !ok || !reflect.DeepEqual(related, []string{"REQ-1", "GOAL-1", "REQ-2"}) {
		t.Errorf("priority plan related refs = %#v", plan[FieldKeyRelatedObjectRefs])
	}
	CoercePriorityPlanRefs(nil)

	backlog := map[string]any{"commit_refs": []string{"abc123"}}
	CoerceUpdateFields(KindBacklogItem, backlog)
	if _, ok := backlog["commit_refs"]; ok {
		t.Error("commit_refs was retained")
	}
	if !reflect.DeepEqual(backlog[FieldKeyCommitHashes], []string{"abc123"}) {
		t.Errorf("commit hashes = %#v", backlog[FieldKeyCommitHashes])
	}
	existing := map[string]any{"commit_refs": "new", FieldKeyCommitHashes: []string{"old"}}
	CoerceUpdateFields(KindBacklogItem, existing)
	if !reflect.DeepEqual(existing[FieldKeyCommitHashes], []string{"old"}) {
		t.Errorf("existing commit hashes changed: %#v", existing[FieldKeyCommitHashes])
	}

	mutation := map[string]any{
		"goal_ref":  " ",
		"parent_id": "",
		"owner_ref": "PER-1",
		"goal_refs": `["GOAL-1","GOAL-2"]`,
		"id":        "",
	}
	CoerceMutationFields(KindBacklogItem, mutation)
	if _, ok := mutation["goal_ref"]; ok {
		t.Error("blank goal_ref was retained")
	}
	if _, ok := mutation["parent_id"]; ok {
		t.Error("blank parent_id was retained")
	}
	if mutation["owner_ref"] != "PER-1" {
		t.Errorf("owner_ref = %v", mutation["owner_ref"])
	}
	if _, ok := mutation["id"]; !ok {
		t.Error("blank id was pruned")
	}
	if !reflect.DeepEqual(mutation["goal_refs"], []string{"GOAL-1", "GOAL-2"}) {
		t.Errorf("JSON goal_refs = %#v", mutation["goal_refs"])
	}

	lists := []struct {
		input any
		want  any
	}{
		{nil, nil},
		{[]string{"a", "a", "b"}, []string{"a", "b"}},
		{[]any{" a ", nil, 3, true}, []string{"a"}},
		{[]any{map[string]any{"id": "x"}}, []any{map[string]any{"id": "x"}}},
		{"a; b\nc", []string{"a", "b", "c"}},
		{"[invalid", []string{"[invalid"}},
		{"", []string{}},
		{7, 7},
	}
	for _, tc := range lists {
		if got := CoerceToStringList(tc.input); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("CoerceToStringList(%#v) = %#v, want %#v", tc.input, got, tc.want)
		}
	}

	if !FieldLooksLikeRefList("goal_refs", "GOAL-1") || !FieldLooksLikeRefList("items", []any{}) || !FieldLooksLikeRefList("items", []string{}) {
		t.Error("list fields were not recognized")
	}
	if FieldLooksLikeRefList("title", "text") {
		t.Error("scalar title was recognized as a list")
	}
	if got := AppendRefList("GOAL-1", []any{"GOAL-2", ""}); !reflect.DeepEqual(got, []string{"GOAL-1", "GOAL-2"}) {
		t.Errorf("AppendRefList = %#v", got)
	}

	if err := RequireCriteriaCategory(KindGoal, nil); err != nil {
		t.Errorf("non-criteria category error = %v", err)
	}
	if err := RequireCriteriaCategory(KindCriteria, map[string]any{}); err == nil || !strings.Contains(err.Error(), "requires category") {
		t.Errorf("missing category error = %v", err)
	}
	for _, category := range []string{"functional", "non-functional", "acceptance", "test", "performance", "security", "compliance", "refactor"} {
		if err := RequireCriteriaCategory(KindCriteria, map[string]any{FieldKeyCategory: category}); err != nil {
			t.Errorf("category %s error = %v", category, err)
		}
	}
	if err := RequireCriteriaCategory(KindCriteria, map[string]any{FieldKeyCategory: "other"}); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Errorf("invalid category error = %v", err)
	}
	if !isListFieldType(" String[] ") || isListFieldType("string") {
		t.Error("list field type classification is incorrect")
	}
}

func TestReleaseCoverageExtraParsedObjectFields(t *testing.T) {
	created := time.Date(2026, 12, 20, 1, 2, 3, 0, time.UTC)
	p := &ParsedObject{
		Raw: map[string]any{
			"custom":      "raw-value",
			FieldKeyTitle: "raw-title",
		},
		ID:              "BLI-1",
		Kind:            KindBacklogItem,
		NamespaceID:     "ns",
		Status:          "open",
		Title:           "typed-title",
		Category:        "feature",
		Priority:        "high",
		SchemaVersion:   "1",
		CreatedAt:       created,
		UpdatedAt:       created,
		GoalRefs:        []string{"GOAL-1"},
		MilestoneRefs:   []string{"MS-1"},
		RequirementRefs: []string{"REQ-1"},
		WorkstreamRefs:  []string{"WS-1"},
		BacklogItemRefs: []string{"BLI-2"},
		CriteriaRefs:    []string{"CRIT-1"},
		TestCaseRefs:    []string{"TC-1"},
		DocEntryRefs:    []string{"DOC-1"},
		StatusHistory:   []StatusHistoryEntry{{}},
		ChangeLog:       []ChangeLogEntry{{}},
		TargetKind:      "goal",
		TargetID:        "GOAL-1",
		Operation:       "update",
		Severity:        "high",
	}
	want := map[string]any{
		FieldKeyID:              "BLI-1",
		FieldKeyKind:            KindBacklogItem,
		FieldKeyNamespaceID:     "ns",
		FieldKeyStatus:          "open",
		FieldKeyTitle:           "typed-title",
		FieldKeyCategory:        "feature",
		FieldKeyPriority:        "high",
		FieldKeySchemaVersion:   "1",
		FieldKeyCreatedAt:       created,
		FieldKeyUpdatedAt:       created,
		FieldKeyGoalRefs:        []string{"GOAL-1"},
		FieldKeyMilestoneRefs:   []string{"MS-1"},
		FieldKeyRequirementRefs: []string{"REQ-1"},
		FieldKeyWorkstreamRefs:  []string{"WS-1"},
		FieldKeyBacklogItemRefs: []string{"BLI-2"},
		FieldKeyCriteriaRefs:    []string{"CRIT-1"},
		FieldKeyTestCaseRefs:    []string{"TC-1"},
		FieldKeyDocEntryRefs:    []string{"DOC-1"},
		FieldKeyDocumentRefs:    []string{"DOC-1"},
		FieldKeyTargetKind:      "goal",
		FieldKeyTargetID:        "GOAL-1",
		FieldKeyOperation:       "update",
		FieldKeySeverity:        "high",
		"custom":                "raw-value",
	}
	for name, expected := range want {
		got, ok := p.GetField(name)
		if !ok || !reflect.DeepEqual(got, expected) {
			t.Errorf("GetField(%q) = %#v, %v; want %#v", name, got, ok, expected)
		}
	}
	if _, ok := p.GetField(FieldKeyStatusHistory); !ok {
		t.Error("status history was not returned")
	}
	if _, ok := p.GetField(FieldKeyChangeLog); !ok {
		t.Error("change log was not returned")
	}
	if got, ok := p.GetField("missing"); ok || got != nil {
		t.Errorf("missing field = %#v, %v", got, ok)
	}

	empty := &ParsedObject{Raw: map[string]any{FieldKeyTitle: "fallback"}}
	if got, ok := empty.GetField(FieldKeyTitle); !ok || got != "fallback" {
		t.Errorf("raw title fallback = %#v, %v", got, ok)
	}

	minimal := ParseObjectMinimal(map[string]any{
		FieldKeyID:          "BLI-3",
		FieldKeyKind:        KindBacklogItem,
		FieldKeyNamespaceID: "ns",
		FieldKeyStatus:      "done",
		FieldKeyCreatedAt:   "2026-12-20T01:02:03Z",
	})
	if minimal.ID != "BLI-3" || minimal.Kind != KindBacklogItem || minimal.NamespaceID != "ns" || minimal.Status != "done" || !minimal.CreatedAt.Equal(created) {
		t.Errorf("minimal object = %+v", minimal)
	}

	mapped := p.ToMap()
	if mapped["custom"] != "raw-value" || !reflect.DeepEqual(mapped[FieldKeyGoalRefs], []string{"GOAL-1"}) {
		t.Errorf("ToMap = %v", mapped)
	}

	if got := extractStringList(map[string]any{}, "goal_refs"); len(got) != 0 {
		t.Errorf("missing list = %v", got)
	}
	if got := extractStringList(map[string]any{"goal_refs": []any{"GOAL-1", 2}}, "goal_refs"); !reflect.DeepEqual(got, []string{"GOAL-1"}) && !reflect.DeepEqual(got, []string{"GOAL-1", "2"}) {
		t.Errorf("mixed list = %v", got)
	}
	if got := extractStringList(map[string]any{"goal_refs": []string{"GOAL-2"}}, "goal_refs"); !reflect.DeepEqual(got, []string{"GOAL-2"}) {
		t.Errorf("string list = %v", got)
	}
	if got := extractStringList(map[string]any{"goal_refs": "GOAL-3"}, "goal_refs"); len(got) != 0 {
		t.Errorf("scalar value was treated as a list: %v", got)
	}
}
