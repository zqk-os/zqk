package audit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestAuditSummaryAndSnapshot_Boundaries(t *testing.T) {
	// 1. Nil group guards on summary helpers
	assert.Equal(t, "", WindowString(nil))
	assert.Equal(t, "", OperationString(nil))
	assert.Nil(t, AggregatedSummaryMap("AUD-1", "k", "", nil, time.Now()))

	// 2. Populated group with default actor and samples
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	grp := &Group{
		Key:          "event_type:object_update",
		EventType:    EventTypeObjectUpdate,
		TargetKind:   "goal",
		Severity:     "info",
		Count:        3,
		FirstSeen:    now.Add(-time.Minute),
		LastSeen:     now,
		SampleEvents: []map[string]any{{"id": "AUD-0"}},
	}
	assert.Contains(t, OperationString(grp), "for goal")
	summary := AggregatedSummaryMap("AUD-99", grp.Key, "", grp, now)
	require.NotNil(t, summary)
	assert.Equal(t, ActorSystem, summary[objects.FieldKeyCreatedBy])
	assert.Equal(t, grp.SampleEvents, summary[objects.FieldKeyPreservedSamples])

	// 3. ClassifyEventType across all buckets
	assert.Equal(t, BucketCreation, ClassifyEventType(EventTypeObjectCreation))
	assert.Equal(t, BucketUpdate, ClassifyEventType(EventTypeObjectUpdate))
	assert.Equal(t, BucketDelete, ClassifyEventType(EventTypeObjectDeletion))
	assert.Equal(t, BucketBulk, ClassifyEventType(EventTypeBulkOperation))
	assert.Equal(t, BucketSystem, ClassifyEventType(EventTypeSystemConfigChange))
	assert.Equal(t, BucketSystem, ClassifyEventType(EventTypeCacheRefresh))
	assert.Equal(t, BucketOther, ClassifyEventType("custom_other"))

	// 4. AttachCommandMetricMetadata nil guard, fresh map, and existing metadata map
	AttachCommandMetricMetadata(nil, MetricsSnapshot{}, 3600)
	metricObj := map[string]any{}
	AttachCommandMetricMetadata(metricObj, MetricsSnapshot{EventsCreated: 4, EventsFailed: 1, TotalCreationTime: 400 * time.Millisecond}, 3600)
	meta, ok := metricObj[objects.FieldKeyMetadata].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(3600), meta[MetaMeasurementPeriod])
	AttachCommandMetricMetadata(metricObj, MetricsSnapshot{EventsCreated: 2}, 60)
	assert.Equal(t, float64(60), meta[MetaMeasurementPeriod])
}

func TestAuditGroupTallyFilterMergeAndContext_Boundaries(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// 1. FirstMatchingRule: match and miss
	rules := []Rule{{EventTypes: []string{EventTypeObjectUpdate}, Severities: []string{"info"}}}
	ev := map[string]any{
		objects.FieldKeyEventType:  EventTypeObjectUpdate,
		objects.FieldKeyTargetKind: "goal",
		objects.FieldKeySeverity:   "info",
		objects.FieldKeyMetadata:   map[string]any{objects.FieldKeyJobType: "nightly"},
	}
	matched := FirstMatchingRule(rules, ev)
	require.NotNil(t, matched)
	assert.Nil(t, FirstMatchingRule(rules, map[string]any{objects.FieldKeyEventType: "other"}))

	// 2. AggregationKey across event_type, target_kind, severity, job_type, unknown field
	key := AggregationKey(ev, []string{
		objects.FieldKeyEventType,
		objects.FieldKeyTargetKind,
		objects.FieldKeySeverity,
		objects.FieldKeyJobType,
		"nonexistent_field",
	})
	assert.Contains(t, key, "job_type:nightly")
	assert.Contains(t, key, "nonexistent_field:unknown")

	// 3. NewGroup with TargetKind and AppendEvent nil guard
	grp := NewGroup(key, EventTypeObjectUpdate, "info", ev, 1, now)
	assert.Equal(t, "goal", grp.TargetKind)
	assert.False(t, AppendEvent(nil, ev, 1, 2, now))

	// 4. EventTally count accessors (non-empty and empty)
	tally := EventTally{
		EventCount:       2,
		ObjectKindCounts: map[string]int{"goal": 2},
		OperationCounts:  map[string]int{"update": 2},
		StatusCounts:     map[string]int{"completed": 2},
	}
	assert.Equal(t, 2, tally.ObjectKindCountsAny()["goal"])
	assert.Equal(t, 2, tally.OperationCountsAny()["update"])
	assert.Equal(t, 2, tally.StatusCountsAny()["completed"])
	assert.Empty(t, (EventTally{}).ObjectKindCountsAny())

	// 5. StatusNe & WithStatusIn nil map / empty slice
	ne := StatusNe("archived")
	assert.Equal(t, map[string]any{FilterOpNe: "archived"}, ne[objects.FieldKeyStatus])
	assert.Nil(t, WithStatusIn(nil, nil))
	inMap := WithStatusIn(nil, []string{"completed"})
	assert.Equal(t, map[string]any{FilterOpIn: []string{"completed"}}, inMap[objects.FieldKeyStatus])

	// 6. IntFromAny across nil, int, int64, float64, unknown
	assert.Equal(t, 0, IntFromAny(nil))
	assert.Equal(t, 7, IntFromAny(7))
	assert.Equal(t, 8, IntFromAny(int64(8)))
	assert.Equal(t, 9, IntFromAny(float64(9.5)))
	assert.Equal(t, 0, IntFromAny("not-a-number"))

	// 7. BuildEventMap nil options & BufferCheckMap nil + full options
	gotNil, err := BuildEventMap("AUD-1", t.TempDir(), nil, nil, now, nil, "")
	require.NoError(t, err)
	assert.Nil(t, gotNil)
	assert.Nil(t, BufferCheckMap(nil))
	chk := BufferCheckMap(&EventOptions{
		EventType:  EventTypeObjectUpdate,
		Severity:   "info",
		TargetKind: "goal",
		TargetID:   "G-1",
		Metadata:   map[string]any{"k": "v"},
	})
	assert.Equal(t, "G-1", chk[FieldTargetID])

	// 8. MergeMetrics with nil/populated kind & op counts, lastSeen2 > lastSeen1, and error_rate
	m1 := map[string]any{
		MergeKeyEventCount:       2,
		MergeKeyStatusCounts:     map[string]any{"failed": 1, "completed": 1},
		MergeKeyObjectKindCounts: map[string]int{"goal": 2},
		MergeKeyLastSeen:         "2026-12-06T10:00:00Z",
	}
	m2 := map[string]any{
		MergeKeyEventCount:      2,
		MergeKeyStatusCounts:    map[string]any{"error": 1, "completed": 1},
		MergeKeyOperationCounts: map[string]int{"update": 2},
		MergeKeyLastSeen:        "2026-12-06T11:00:00Z",
	}
	merged := MergeMetrics(Prefix, RangeSeparator, m1, m2)
	assert.Equal(t, 4, merged[MergeKeyEventCount])
	assert.Equal(t, 2, merged[MergeKeyErrorEventCount])
	assert.Equal(t, 0.5, merged[MergeKeyErrorRate])
	assert.Equal(t, "2026-12-06T11:00:00Z", merged[MergeKeyLastSeen])

	// 9. Context helpers with nil context fallback
	assert.False(t, HasDeferEvents(nil))                       //nolint:staticcheck // intentionally testing nil context fallback
	assert.True(t, HasDeferEvents(WithDeferEvents(nil)))       //nolint:staticcheck // intentionally testing nil context fallback
	assert.True(t, IsCLIOperation(WithCLIOperation(nil), nil)) //nolint:staticcheck // intentionally testing nil context fallback
	assert.NotNil(t, WithCreatingEvent(nil))                   //nolint:staticcheck // intentionally testing nil context fallback
	assert.False(t, IsCLIOperation(context.Background(), nil))
	assert.False(t, IsCreatingEvent())

	// 10. FlushMetricTags nil guard, ValidateSummary nil/invalid, and BuildEventMap full options
	assert.Empty(t, FlushMetricTags(nil))
	assert.False(t, ValidateSummary(context.Background(), nil).OK)
	invalidRes := ValidateSummary(context.Background(), map[string]any{"id": "AUD-BAD"})
	assert.False(t, invalidRes.OK)
	built, err := BuildEventMap("AUD-100", t.TempDir(), nil, &EventOptions{
		EventType:            EventTypeObjectUpdate,
		Operation:            "update",
		TargetKind:           "goal",
		TargetID:             "G-1",
		Severity:             "info",
		SessionID:            "SESS-1",
		OccurrenceCount:      3,
		OccurrenceTimestamps: []string{now.Format(time.RFC3339)},
		Metadata:             map[string]any{"source": "test"},
	}, now, nil, EventTypeObjectUpdate)
	require.NoError(t, err)
	require.NotNil(t, built)
	assert.Equal(t, "AUD-100", built[objects.FieldKeyID])
}
