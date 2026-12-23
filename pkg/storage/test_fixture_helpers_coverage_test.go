package storage

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func containsAny(values []any, want any) bool {
	for _, v := range values {
		if reflect.DeepEqual(v, want) {
			return true
		}
	}
	return false
}

func TestExtractMinMaxLengths_AcceptsIntegerAndFloatBounds(t *testing.T) {
	minLength, maxLength := extractMinMaxLengths(map[string]any{"min_length": 2, "max_length": 8.0})
	if minLength != 2 || maxLength != 8 {
		t.Fatalf("bounds = (%d, %d), want (2, 8)", minLength, maxLength)
	}
	minLength, maxLength = extractMinMaxLengths(map[string]any{"min_length": 3.0, "max_length": 9, "ignored": "x"})
	if minLength != 3 || maxLength != 9 {
		t.Fatalf("float/int bounds = (%d, %d), want (3, 9)", minLength, maxLength)
	}
	minLength, maxLength = extractMinMaxLengths(map[string]any{"min_length": "2"})
	if minLength != 0 || maxLength != 0 {
		t.Fatalf("non-numeric bounds = (%d, %d), want (0, 0)", minLength, maxLength)
	}
}

func TestGenerateStringBoundaryValues_HonorsEnumPatternAndLength(t *testing.T) {
	enum := generateStringBoundaryValues("status", map[string]any{
		"enum": []any{"planned", 3, "active"},
	}, true)
	if !reflect.DeepEqual(enum, []any{"planned", "active"}) {
		t.Fatalf("enum values = %#v", enum)
	}

	patterns := generateStringBoundaryValues("field", map[string]any{
		"pattern": ConstStreamD4D2D2 + "|" + ConstStreamTD2D2D2Z + "|" + ConstStreamDDD + `|^[A-Z]+-\d|account:`,
	}, true)
	for _, want := range []any{testDateFixed, testDateTimeFixed, objects.DefaultSchemaVersion, "TEST-001", "ACC-TEST"} {
		if !containsAny(patterns, want) {
			t.Errorf("pattern values %#v missing %#v", patterns, want)
		}
	}

	bounded := generateStringBoundaryValues("title", map[string]any{"min_length": 2, "max_length": 6}, true)
	for _, want := range []string{"aa", "aaaaaa", "aaaa"} {
		if !containsAny(bounded, want) {
			t.Errorf("length boundary values %#v missing %q", bounded, want)
		}
	}
	if !containsAny(bounded, fmt.Sprintf(ConstStreamTestValueIntAbc, 3)) {
		t.Errorf("length boundary values %#v missing the alphanumeric sample", bounded)
	}

	long := generateStringBoundaryValues("title", map[string]any{"max_length": 200}, true)
	if !containsAny(long, strings.Repeat("a", 200)) {
		t.Errorf("max length value missing from %#v", long)
	}

	optional := generateStringBoundaryValues("note", map[string]any{}, false)
	if !containsAny(optional, "") || !containsAny(optional, "test") {
		t.Errorf("optional unconstrained values = %#v", optional)
	}
	required := generateStringBoundaryValues("note", map[string]any{}, true)
	if containsAny(required, "") {
		t.Errorf("required unconstrained values include empty string: %#v", required)
	}
}

func TestGenerateIntegerBoundaryValues_CoversBoundCombinations(t *testing.T) {
	both := generateIntegerBoundaryValues(map[string]any{"min": 2, "max": 10.0}, true)
	for _, want := range []int{2, 10, 6, 3, 9} {
		if !containsAny(both, want) {
			t.Errorf("bounded integers %#v missing %d", both, want)
		}
	}

	onlyMin := generateIntegerBoundaryValues(map[string]any{"min": 5.0}, true)
	if !reflect.DeepEqual(onlyMin, []any{5, 6, 15}) {
		t.Errorf("minimum-only integers = %#v", onlyMin)
	}

	onlyMax := generateIntegerBoundaryValues(map[string]any{"min": -1, "max": 8}, true)
	if !reflect.DeepEqual(onlyMax, []any{8, 7, 4}) {
		t.Errorf("maximum-only integers = %#v", onlyMax)
	}

	unconstrainedOptional := generateIntegerBoundaryValues(map[string]any{}, false)
	if !reflect.DeepEqual(unconstrainedOptional, []any{1, 0, 42, 100}) {
		t.Errorf("unconstrained optional integers = %#v, want %#v", unconstrainedOptional, []any{1, 0, 42, 100})
	}
	unconstrainedRequired := generateIntegerBoundaryValues(map[string]any{}, true)
	if !reflect.DeepEqual(unconstrainedRequired, []any{1, 42, 100}) {
		t.Errorf("unconstrained required integers = %#v, want %#v", unconstrainedRequired, []any{1, 42, 100})
	}
	optional := generateIntegerBoundaryValues(map[string]any{"min": -1}, false)
	if !containsAny(optional, 0) {
		t.Errorf("optional unconstrained integers omit zero: %#v", optional)
	}
	required := generateIntegerBoundaryValues(map[string]any{"min": -1}, true)
	if containsAny(required, 0) || !containsAny(required, 42) {
		t.Errorf("required unconstrained integers = %#v", required)
	}
}

func TestGenerateNumberBoundaryValues_CoversBoundCombinations(t *testing.T) {
	both := generateNumberBoundaryValues(map[string]any{"min": 2.0, "max": 10}, true)
	for _, want := range []float64{2, 10, 6, 2.1, 9.9} {
		if !containsAny(both, want) {
			t.Errorf("bounded numbers %#v missing %v", both, want)
		}
	}

	onlyMin := generateNumberBoundaryValues(map[string]any{"min": 5}, true)
	if !reflect.DeepEqual(onlyMin, []any{5.0, 6.0, 15.0}) {
		t.Errorf("minimum-only numbers = %#v", onlyMin)
	}

	onlyMax := generateNumberBoundaryValues(map[string]any{"min": -1.0, "max": 8.0}, true)
	if !reflect.DeepEqual(onlyMax, []any{8.0, 7.0, 4.0}) {
		t.Errorf("maximum-only numbers = %#v", onlyMax)
	}

	// Unconstrained fields (min <= 0, max <= 0) emit non-integer float defaults first
	// for unambiguous YAML round-tripping, omitting zero for required fields.
	unconstrainedOptional := generateNumberBoundaryValues(map[string]any{}, false)
	if !reflect.DeepEqual(unconstrainedOptional, []any{1.5, 0.0, 42.5, 100.0}) {
		t.Errorf("unconstrained optional numbers = %#v, want %#v", unconstrainedOptional, []any{1.5, 0.0, 42.5, 100.0})
	}
	unconstrainedRequired := generateNumberBoundaryValues(map[string]any{}, true)
	if !reflect.DeepEqual(unconstrainedRequired, []any{1.5, 42.5, 100.0}) {
		t.Errorf("unconstrained required numbers = %#v, want %#v", unconstrainedRequired, []any{1.5, 42.5, 100.0})
	}
	negativeMin := generateNumberBoundaryValues(map[string]any{"min": -2.0}, false)
	if !containsAny(negativeMin, 1.5) || !containsAny(negativeMin, 0.0) || !containsAny(negativeMin, 42.5) {
		t.Errorf("optional numbers with a negative minimum = %#v", negativeMin)
	}
	required := generateNumberBoundaryValues(map[string]any{"min": -2.0}, true)
	if containsAny(required, 0.0) || !containsAny(required, 1.5) || !containsAny(required, 42.5) {
		t.Errorf("required numbers with a negative minimum = %#v", required)
	}
}

func TestGenerateListBoundaryValues_CoversLengthBounds(t *testing.T) {
	bounded := generateListBoundaryValues(map[string]any{"min_length": 1, "max_length": 3}, true)
	lengths := map[int]bool{}
	for _, v := range bounded {
		list, ok := v.([]string)
		if !ok {
			t.Fatalf("list boundary value %#v is not []string", v)
		}
		lengths[len(list)] = true
	}
	for _, want := range []int{1, 2, 3} {
		if !lengths[want] {
			t.Errorf("bounded lists %#v missing length %d", bounded, want)
		}
	}

	optional := generateListBoundaryValues(map[string]any{}, false)
	if !containsAny(optional, []string{}) {
		t.Errorf("optional lists omit empty list: %#v", optional)
	}
	required := generateListBoundaryValues(map[string]any{}, true)
	if containsAny(required, []string{}) {
		t.Errorf("required lists include empty list: %#v", required)
	}
}

func TestSetRequiredFieldsForTest_PopulatesKindRequirements(t *testing.T) {
	cases := []struct {
		kind string
		id   string
		want map[string]any
	}{
		{objects.KindRequirement, "REQ-1", map[string]any{objects.FieldKeyGoalRefs: []string{"GOL-999"}, objects.FieldKeyCriteriaRefs: []string{"CRIT-999"}}},
		{objects.KindBaseMetric, "BM-1", map[string]any{objects.FieldKeyMetricType: testMetricTypePerf, objects.FieldKeyCollectionCount: 1.0}},
		{objects.KindWorkstream, "WS-1", map[string]any{objects.FieldKeyOwnerRef: ConstStreamAccountTestuser, objects.FieldKeyEntryPoint: "docs/workstreams/test.md"}},
		{objects.KindAccount, "ACC-1", map[string]any{objects.FieldKeyUsername: "testuser"}},
		{objects.KindCriteria, "CRIT-1", map[string]any{objects.FieldKeyCategory: "functional"}},
		{objects.KindAuditEvent, "AUD-1", map[string]any{objects.FieldKeyEventType: ConstStreamSystemConfigChange, objects.FieldKeyStatus: objects.ObjectStatusCompleted}},
		{objects.KindChangeJournalEntry, "CJE-1", map[string]any{objects.FieldKeyObjectRef: objects.KindGoal + ":GOL-999", objects.FieldKeyChangeType: testChangeTypeCreate}},
		{objects.KindDocEntry, "DOC-1", map[string]any{objects.FieldKeyPath: "docs/test.md", objects.FieldKeyStatus: testStatusDraft}},
		{objects.KindAuditAggregationMetric, "AUD-7", map[string]any{objects.FieldKeyID: "AAM-7", objects.FieldKeyMetricType: "system", objects.FieldKeyEventCount: 10.0}},
		{objects.KindCommandMetric, "COM-7", map[string]any{objects.FieldKeyID: "CMD-7", objects.FieldKeyCommand: "test_command", objects.FieldKeySuccessCount: 1.0}},
		{objects.KindSynonym, "KIN-7", map[string]any{objects.FieldKeyID: "SYN-7", objects.FieldKeySynonym: "bli_test", objects.FieldKeySourceType: "built-in"}},
		{objects.KindMission, "MIS-1", map[string]any{objects.FieldKeyMissionStatement: ConstStreamTestMissionStatement}},
		{objects.KindVision, "VIS-1", map[string]any{objects.FieldKeyNarrative: ConstStreamTestVisionNarrative}},
		{objects.KindQuestion, "QUE-1", map[string]any{objects.FieldKeyQuestionText: ConstStreamTestQuestion}},
	}
	for _, tc := range cases {
		obj := map[string]any{objects.FieldKeyID: tc.id, objects.FieldKeyKind: tc.kind}
		setRequiredFieldsForTest(obj, tc.kind)
		for field, want := range tc.want {
			if !reflect.DeepEqual(obj[field], want) {
				t.Errorf("%s field %s = %#v, want %#v", tc.kind, field, obj[field], want)
			}
		}
	}

	unchanged := map[string]any{objects.FieldKeyID: "BLI-1"}
	setRequiredFieldsForTest(unchanged, objects.KindBacklogItem)
	if len(unchanged) != 1 {
		t.Errorf("backlog item fixture gained unexpected fields: %#v", unchanged)
	}
}

func TestSetKindSpecificFields_PopulatesFixtureFields(t *testing.T) {
	cases := []struct {
		kind  string
		index int
		want  map[string]any
	}{
		{objects.KindGoal, 1, map[string]any{objects.FieldKeyTarget: "110", objects.FieldKeyMetric: "count"}},
		{objects.KindAccount, 1, map[string]any{objects.FieldKeyUsername: "testuser2", objects.FieldKeyPriorityTier: "P1"}},
		{objects.KindAuditEvent, 0, map[string]any{objects.FieldKeyEventType: ConstStreamSystemConfigChange}},
		{objects.KindAuditAggregationMetric, 0, map[string]any{objects.FieldKeyMetricType: testMetricTypeSystem, objects.FieldKeyEventCount: 10.0}},
		{objects.KindBaseMetric, 0, map[string]any{objects.FieldKeyMetricType: testCategoryPerf, objects.FieldKeyCollectionCount: 1.0}},
		{objects.KindChangeJournalEntry, 2, map[string]any{objects.FieldKeyObjectRef: "GOAL-003", objects.FieldKeyChangeType: compTestChangeTypeCreate}},
		{objects.KindCodeReference, 1, map[string]any{objects.FieldKeyFilePath: "test/file_2.go", objects.FieldKeyLineStart: 1.0}},
		{objects.KindCommandMetric, 0, map[string]any{objects.FieldKeyMetricType: testMetricTypeCommand, objects.FieldKeyInvocationCount: 1.0}},
		{objects.KindComponent, 2, map[string]any{objects.FieldKeyComponentType: "test_type", objects.FieldKeyDomain: "api"}},
		{objects.KindContextRefreshSchedule, 0, map[string]any{objects.FieldKeyTarget: "test_target", objects.FieldKeyCadence: "daily"}},
		{objects.KindWorkstream, 1, map[string]any{objects.FieldKeyOwnerRef: ConstStreamAccountAcc001, objects.FieldKeyEntryPoint: "docs/workstreams/test_2.md", objects.FieldKeyPriorityTier: "P1", objects.FieldKeyStageType: "development"}},
		{objects.KindDisplay, 0, map[string]any{objects.FieldKeyDomain: testDomainVisualization, objects.FieldKeyDisplayType: "dashboard"}},
	}
	for _, tc := range cases {
		obj := map[string]any{}
		setKindSpecificFields(obj, tc.kind, tc.index)
		for field, want := range tc.want {
			if !reflect.DeepEqual(obj[field], want) {
				t.Errorf("%s field %s = %#v, want %#v", tc.kind, field, obj[field], want)
			}
		}
	}

	milestone := map[string]any{"title": "keep"}
	setKindSpecificFields(milestone, objects.KindMilestone, 0)
	if !reflect.DeepEqual(milestone, map[string]any{"title": "keep"}) {
		t.Errorf("milestone fixture changed unexpectedly: %#v", milestone)
	}
}

func TestNormalizeValue_ConvertsStringSlices(t *testing.T) {
	if normalizeValue(nil) != nil {
		t.Error("nil should remain nil")
	}
	if got := normalizeValue([]any{"a", "b"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("string slice = %#v", got)
	}
	mixed := []any{"a", 1}
	if got := normalizeValue(mixed); !reflect.DeepEqual(got, mixed) {
		t.Errorf("mixed slice = %#v", got)
	}
	if got := normalizeValue("text"); got != "text" {
		t.Errorf("scalar = %#v", got)
	}
}
