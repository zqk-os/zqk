package storage

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	testStatusDraft      = "draft"
	testStatusPending    = objects.ObjectStatusPending
	testStatusActive     = objects.ObjectStatusActive
	testItemPrefix       = "item"
	testItemFmt          = "item%d"
	testValueDefault     = "test_value"
	testValueNumbered    = "test_value_123"
	testDateTimeStart    = "2025-01-01T00:00:00Z"
	testDateTimeEnd      = "2025-01-02T00:00:00Z"
	testDateTimeFixed    = "2025-12-26T00:00:00Z"
	testDateFixed        = "2025-12-26"
	testMetricTypePerf   = "performance"
	testChangeTypeCreate = "create"
)

// Helper functions

func getFieldNames(fields map[string]any) []string {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	return names
}

// getInitialStatus returns a valid initial status for a given kind from its lifecycle definition.
func getInitialStatus(kind string) string {
	return getInitialStatusForKind(kind)
}

// generateDateTimeValue generates a datetime value respecting constraints
func setRequiredFieldsForTest(obj map[string]any, kind string) {
	switch kind {
	case objects.KindRequirement:
		// Requirement requires non-empty goal_refs and criteria_refs (minCount: 1)
		// Use GOL-999 and CRIT-999 to match the referenced objects created in setup
		obj[objects.FieldKeyGoalRefs] = []string{"GOL-999"}
		obj[objects.FieldKeyCriteriaRefs] = []string{"CRIT-999"}
	case objects.KindBaseMetric:
		obj[objects.FieldKeyMetricType] = testMetricTypePerf
		obj[objects.FieldKeyFirstSeen] = testDateTimeStart
		obj[objects.FieldKeyLastSeen] = testDateTimeEnd
		obj[objects.FieldKeyCollectionCount] = 1.0
	case objects.KindWorkstream:
		obj[objects.FieldKeyOwnerRef] = ConstStreamAccountTestuser // Use valid username that matches validation pattern
		obj[objects.FieldKeyEntryPoint] = "docs/workstreams/test.md"
	case objects.KindAccount:
		obj[objects.FieldKeyUsername] = "testuser"
	case objects.KindCriteria:
		obj[objects.FieldKeyCategory] = "functional"
	case objects.KindAuditEvent:
		obj[objects.FieldKeyEventType] = ConstStreamSystemConfigChange // Use valid enum value
		obj[objects.FieldKeyOperation] = ConstStreamTestOperation
		obj[objects.FieldKeyStatus] = objects.ObjectStatusCompleted // Override initial status to valid enum
	case objects.KindChangeJournalEntry:
		// Change journal entry requires object_ref (format: "kind:id") and change_type
		obj[objects.FieldKeyObjectRef] = objects.KindGoal + ":GOL-999" // Use "kind:id" format
		obj[objects.FieldKeyChangeType] = testChangeTypeCreate
		obj[objects.FieldKeyStatus] = testStatusPending // Override to valid initial status
	case objects.KindDocEntry:
		// Doc entry requires path and summary
		obj[objects.FieldKeyPath] = "docs/test.md"
		obj[objects.FieldKeySummary] = ConstStreamTestDocumentEntry
		obj[objects.FieldKeyStatus] = testStatusDraft // Override to valid initial status
	case objects.KindAuditAggregationMetric:
		// Use correct ID format (AAM- not AUD-)
		if id := objects.GetString(obj, objects.FieldKeyID); strings.HasPrefix(id, "AUD-") {
			obj[objects.FieldKeyID] = strings.Replace(id, "AUD-", "AAM-", 1)
		}
		obj[objects.FieldKeyStatus] = objects.ObjectStatusCompleted // Override initial status to valid lifecycle status
		obj[objects.FieldKeyMetricType] = "system"
		obj[objects.FieldKeyAggregationWindowStart] = testDateTimeStart
		obj[objects.FieldKeyAggregationWindowEnd] = testDateTimeEnd
		obj[objects.FieldKeyFirstSeen] = testDateTimeStart
		obj[objects.FieldKeyLastSeen] = testDateTimeEnd
		obj[objects.FieldKeyCollectionCount] = 1.0
		obj[objects.FieldKeyEventCount] = 10.0
		obj[objects.FieldKeyEventTypeCounts] = map[string]any{testChangeTypeCreate: 5, "update": 5}
	case objects.KindCommandMetric:
		// Use correct ID format (CMD- not COM-)
		if id := objects.GetString(obj, objects.FieldKeyID); strings.HasPrefix(id, "COM-") {
			obj[objects.FieldKeyID] = strings.Replace(id, "COM-", "CMD-", 1)
		}
		obj[objects.FieldKeyCommand] = "test_command"
		obj[objects.FieldKeyNormalizedCmd] = "test_command"
		obj[objects.FieldKeyInvocationCount] = 1.0
		obj[objects.FieldKeySuccessCount] = 1.0
		obj[objects.FieldKeyFailureCount] = 0.0
		obj[objects.FieldKeyTimeoutCount] = 0.0
		obj[objects.FieldKeyAvgDurationSeconds] = 0.5
		obj[objects.FieldKeyFastestDurationSeconds] = 0.1
		obj[objects.FieldKeySlowestDurationSeconds] = 1.0
		obj[objects.FieldKeyBaselineDurationSeconds] = 0.5
		obj[objects.FieldKeyErrorRate] = 0.0
		obj[objects.FieldKeyTimeoutRate] = 0.0
		obj[objects.FieldKeyMetricType] = testMetricTypePerf
		obj[objects.FieldKeyFirstSeen] = testDateTimeStart
		obj[objects.FieldKeyLastSeen] = testDateTimeEnd
		obj[objects.FieldKeyCollectionCount] = 1.0
	case objects.KindSynonym:
		// Use correct ID format (SYN- not KIN-)
		if id := objects.GetString(obj, objects.FieldKeyID); strings.HasPrefix(id, "KIN-") {
			obj[objects.FieldKeyID] = strings.Replace(id, "KIN-", "SYN-", 1)
		}
		obj[objects.FieldKeyStatus] = testStatusActive // Override initial status to valid lifecycle status
		obj["kind_name"] = objects.KindBacklogItem
		obj[objects.FieldKeySynonym] = "bli_test"
		obj[objects.FieldKeySourceType] = "built-in"
	case objects.KindMission:
		obj[objects.FieldKeyMissionStatement] = ConstStreamTestMissionStatement
	case objects.KindVision:
		obj[objects.FieldKeyNarrative] = ConstStreamTestVisionNarrative
	case objects.KindQuestion:
		obj[objects.FieldKeyQuestionText] = ConstStreamTestQuestion
	}
}

// normalizeValue normalizes values for comparison (handles []string vs []any)
func normalizeValue(v any) any {
	if v == nil {
		return nil
	}
	switch

	// Handle slices - convert []any to []string if all elements are strings
	v := v.(type) {
	case []any:
		result := make([]string, 0, len(v))
		allStrings := true
		for _, item := range v {
			if str, ok := item.(string); ok {
				result = append(result, str)
			} else {
				allStrings = false
				break
			}
		}
		if allStrings {
			return result
		}
		return v
	}

	// Handle []string - keep as is

	return v
}
