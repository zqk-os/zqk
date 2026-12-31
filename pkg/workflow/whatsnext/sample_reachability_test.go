package whatsnext

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestEvaluateSampleReachabilityAt_LowRateUnreachable(t *testing.T) {
	now := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	obj := map[string]any{
		objects.FieldKeyID:              "BAS-LOW-1",
		objects.FieldKeyKind:            objects.KindBaseMetric,
		objects.FieldKeyTitle:           "Low Rate Metric",
		objects.FieldKeyStatus:          "in_progress",
		objects.FieldKeySampleTarget:    100,
		objects.FieldKeyCollectionCount: 2,
		objects.FieldKeyFirstSeen:       now.Add(-24 * time.Hour).Format(time.RFC3339),
		objects.FieldKeyLastSeen:        now.Format(time.RFC3339),
		objects.FieldKeyDeadline:        now.Add(10 * 24 * time.Hour).Format(time.RFC3339),
	}

	sig, ok := EvaluateSampleReachabilityAt(obj, now)
	require.True(t, ok)
	assert.False(t, sig.Reachable)
	assert.InDelta(t, 2.0, sig.ObservedRatePerDay, 0.01)
	assert.Equal(t, SignalNotReachableByDeadline, sig.Signal)
	assert.Empty(t, sig.ExpectedDecisionDate)
}

func TestEvaluateSampleReachabilityAt_AdequateRateShowsDecisionDate(t *testing.T) {
	now := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	obj := map[string]any{
		objects.FieldKeyID:           "CRIT-OK-1",
		objects.FieldKeyKind:         objects.KindCriteria,
		objects.FieldKeyTitle:        "Adequate Rate Criterion",
		objects.FieldKeyStatus:       "in_progress",
		objects.FieldKeySampleTarget: 100,
		objects.FieldKeySampleCount:  20,
		objects.FieldKeyFirstSeen:    now.Add(-24 * time.Hour).Format(time.RFC3339),
		objects.FieldKeyLastSeen:     now.Format(time.RFC3339),
		objects.FieldKeyDeadline:     now.Add(10 * 24 * time.Hour).Format(time.RFC3339),
	}

	sig, ok := EvaluateSampleReachabilityAt(obj, now)
	require.True(t, ok)
	assert.True(t, sig.Reachable)
	assert.InDelta(t, 20.0, sig.ObservedRatePerDay, 0.01)
	assert.Equal(t, "2026-05-06", sig.ExpectedDecisionDate)
	assert.Contains(t, sig.Signal, "expected decision date: 2026-05-06")
}

func TestEvaluateSampleReachabilityAt_SkipsTerminalAndMissingFields(t *testing.T) {
	now := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	_, ok := EvaluateSampleReachabilityAt(map[string]any{
		objects.FieldKeyID:           "CRIT-DONE",
		objects.FieldKeyKind:         objects.KindCriteria,
		objects.FieldKeyStatus:       objects.ObjectStatusComplete,
		objects.FieldKeySampleTarget: 100,
		objects.FieldKeyDeadline:     "2026-05-12",
	}, now)
	assert.False(t, ok)

	_, ok = EvaluateSampleReachabilityAt(map[string]any{
		objects.FieldKeyID:           "BAS-NODEADLINE",
		objects.FieldKeyKind:         objects.KindBaseMetric,
		objects.FieldKeyStatus:       "in_progress",
		objects.FieldKeySampleTarget: 100,
	}, now)
	assert.False(t, ok)
}

func TestEvaluateSampleReachabilityFromStorage(t *testing.T) {
	now := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	lister := &mockStorageProvider{
		objects: map[string][]map[string]any{
			objects.KindBaseMetric: {
				{
					objects.FieldKeyID:              "BAS-1",
					objects.FieldKeyKind:            objects.KindBaseMetric,
					objects.FieldKeyStatus:          "in_progress",
					objects.FieldKeySampleTarget:    100,
					objects.FieldKeyCollectionCount: 1,
					objects.FieldKeyFirstSeen:       now.Add(-24 * time.Hour).Format(time.RFC3339),
					objects.FieldKeyDeadline:        "2026-05-10",
				},
			},
			objects.KindCriteria: {
				{
					objects.FieldKeyID:           "CRIT-1",
					objects.FieldKeyKind:         objects.KindCriteria,
					objects.FieldKeyStatus:       "in_progress",
					objects.FieldKeySampleTarget: 50,
					objects.FieldKeySampleCount:  25,
					objects.FieldKeyFirstSeen:    now.Add(-24 * time.Hour).Format(time.RFC3339),
					objects.FieldKeyDeadline:     "2026-05-10",
				},
			},
		},
	}

	sigs := EvaluateSampleReachabilityFromStorage(context.Background(), lister, now)
	require.Len(t, sigs, 2)
	assert.Equal(t, "BAS-1", sigs[0].ObjectID)
	assert.False(t, sigs[0].Reachable)
	assert.Equal(t, SignalNotReachableByDeadline, sigs[0].Signal)
	assert.Equal(t, "CRIT-1", sigs[1].ObjectID)
	assert.True(t, sigs[1].Reachable)
	assert.Equal(t, "2026-05-03", sigs[1].ExpectedDecisionDate)
}
