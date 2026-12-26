package audit

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
)

type failingEventBuilder struct {
	instance_builders.InstanceBuilder
	err error
}

func (f *failingEventBuilder) Build() (map[string]any, error) {
	return nil, f.err
}

type errCASIDIndex struct {
	err error
}

func (e errCASIDIndex) ListIDs() ([]string, error) {
	return nil, e.err
}

func TestAuditBufferOpsBuildAndPopulate_Boundaries(t *testing.T) {
	t.Parallel()

	// 1. ExtractGroup nil buffer and nil entry guards
	assert.Nil(t, ExtractGroup(nil, "missing"))
	assert.Nil(t, ExtractGroup(map[string]*Group{"k": nil}, "k"))

	// 2. PopulateEvent nil builder / nil options guards
	PopulateEvent(nil, "AUD-1", t.TempDir(), "system", "2026-01-01T00:00:00Z", &EventOptions{})
	b, err := NewEventBuilder()
	require.NoError(t, err)
	PopulateEvent(b, "AUD-1", t.TempDir(), "system", "2026-01-01T00:00:00Z", nil)

	// 3. PopulateEvent with relative TargetPath and optional fields
	root := t.TempDir()
	targetInside := filepath.Join(root, "sub", "item.yaml")
	PopulateEvent(b, "AUD-2", root, "system", "2026-01-01T00:00:00Z", &EventOptions{
		EventType:      EventTypeObjectUpdate,
		Operation:      "recover",
		Severity:       SeverityLow,
		TargetPath:     targetInside,
		OriginalValue:  "old-val",
		NewValue:       "new-val",
		RecoveryMethod: "checksum",
		Reason:         map[string]any{"why": "drift"},
	})
	built, err := b.Build()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("sub", "item.yaml"), built[FieldTargetPath])
	assert.Equal(t, "old-val", built[FieldOriginalValue])
	assert.Equal(t, "new-val", built[FieldNewValue])
	assert.Equal(t, "checksum", built[FieldRecoveryMethod])
	assert.NotNil(t, built[FieldReason])

	// 4. PopulateEvent when filepath.Rel fails (relative base vs absolute target)
	bRelErr, err := NewEventBuilder()
	require.NoError(t, err)
	absTarget := filepath.Join(root, "abs.yaml")
	PopulateEvent(bRelErr, "AUD-3", "relative/base", "system", "2026-01-01T00:00:00Z", &EventOptions{
		EventType:  EventTypeObjectUpdate,
		Operation:  "update",
		Severity:   SeverityLow,
		TargetPath: absTarget,
	})
	builtRelErr, err := bRelErr.Build()
	require.NoError(t, err)
	assert.Equal(t, absTarget, builtRelErr[FieldTargetPath])
}

func TestAuditCompressIDsAndWindows_Boundaries(t *testing.T) {
	t.Parallel()

	// 1. ExtractIDNumber malformed inputs
	assert.Equal(t, 0, ExtractIDNumber("NODASH"))
	assert.Equal(t, 0, ExtractIDNumber("AUD-"))
	assert.Equal(t, 0, ExtractIDNumber("AUD-abc"))
	assert.Equal(t, 42, ExtractIDNumber("AUD-42"))

	// 2. CompareID equal, greater, and less
	assert.Equal(t, 0, CompareID("AUD-5", "AUD-5"))
	assert.Equal(t, 1, CompareID("AUD-10", "AUD-2"))
	assert.Equal(t, -1, CompareID("AUD-2", "AUD-10"))

	// 3. CompressEventIDs count == 2 branch
	pair := CompressEventIDs("AUD-", "..", []map[string]any{
		{objects.FieldKeyID: "AUD-1"},
		{objects.FieldKeyID: "AUD-2"},
	})
	assert.Equal(t, []string{"AUD-1", "AUD-2"}, pair)

	// 4. ListNumericPrefixedIDs nil index and index-error guards
	ids, err := ListNumericPrefixedIDs(nil, "AUD")
	require.NoError(t, err)
	assert.Nil(t, ids)

	ids, err = ListNumericPrefixedIDs(errCASIDIndex{err: errors.New("index io failure")}, "AUD")
	require.NoError(t, err)
	assert.Nil(t, ids)

	// 5. ExpandIDRange malformed and out-of-bounds inputs
	badRanges := []string{
		"AUD-1..AUD-2..AUD-3",
		"AUD-abc..AUD-5",
		"AUD-1..AUD-xyz",
		"AUD--1..AUD-5",
		"AUD-10..AUD-2",
		"AUD-1..AUD-60000",
	}
	for _, r := range badRanges {
		assert.Equal(t, []string{r}, ExpandIDRange("AUD-", "..", r))
	}

	// 6. FirstOverlappingID skipping missing, malformed, and ID-less entries
	wStart := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	wEnd := time.Date(2026, 5, 1, 11, 0, 0, 0, time.UTC)
	objs := []map[string]any{
		{objects.FieldKeyID: "AUD-NO-WINDOW"},
		{
			objects.FieldKeyID:                     "AUD-BAD-TIME",
			objects.FieldKeyAggregationWindowStart: "not-a-time",
			objects.FieldKeyAggregationWindowEnd:   "also-bad",
		},
		{
			objects.FieldKeyAggregationWindowStart: "2026-05-01T10:15:00Z",
			objects.FieldKeyAggregationWindowEnd:   "2026-05-01T10:45:00Z",
		},
		{
			objects.FieldKeyID:                     "AUD-77",
			objects.FieldKeyAggregationWindowStart: "2026-05-01T10:30:00Z",
			objects.FieldKeyAggregationWindowEnd:   "2026-05-01T11:30:00Z",
		},
	}
	assert.Equal(t, "AUD-77", FirstOverlappingID(objs, wStart, wEnd))
}

func TestAuditDispatchPersistAndRecorder_Boundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Dispatch nil guards
	assert.Equal(t, DispatchResult{}, Dispatch(ctx, nil, nil, "AUD-1", &EventOptions{}, DispatchDeps{}))
	assert.Equal(t, DispatchResult{}, Dispatch(ctx, nil, testBuilder(t, "AUD-1"), "AUD-1", nil, DispatchDeps{}))

	// 2. Dispatch build errors (buffer path & immediate path) + OnBuffered callback
	buildBoom := errors.New("build failed")
	failBldr := &failingEventBuilder{err: buildBoom}
	opts := &EventOptions{EventType: EventTypeCacheInvalidation, Severity: SeverityLow}
	resBufErr := Dispatch(ctx, nil, failBldr, "AUD-1", opts, DispatchDeps{Buffer: &fakeBuffer{aggregate: true}})
	assert.ErrorIs(t, resBufErr.BufferBuildErr, buildBoom)

	resImmErr := Dispatch(ctx, nil, failBldr, "AUD-1", opts, DispatchDeps{})
	assert.ErrorIs(t, resImmErr.ImmediateBuildErr, buildBoom)

	bufferedCalled := false
	optsWithCB := &EventOptions{
		EventType:  EventTypeCacheInvalidation,
		Severity:   SeverityLow,
		OnBuffered: func() { bufferedCalled = true },
	}
	resBufOK := Dispatch(ctx, nil, testBuilder(t, "AUD-1"), "AUD-1", optsWithCB, DispatchDeps{
		Buffer: &fakeBuffer{aggregate: true},
	})
	assert.True(t, resBufOK.Buffered)
	assert.True(t, bufferedCalled)

	// 3. retryInstanceWithNewID nil, same-ID, and allocator-error paths
	gotNil, err := retryInstanceWithNewID(nil, nil, "AUD-1")()
	assert.NoError(t, err)
	assert.Nil(t, gotNil)

	gotSame, err := retryInstanceWithNewID(map[string]any{FieldID: "AUD-1"}, &fakeIDs{ids: []string{"AUD-1"}}, "AUD-1")()
	assert.NoError(t, err)
	assert.Nil(t, gotSame)

	gotErr, err := retryInstanceWithNewID(map[string]any{FieldID: "AUD-1"}, &fakeIDs{}, "AUD-1")()
	assert.Error(t, err)
	assert.Nil(t, gotErr)

	// 4. IsAlreadyExists nil/needle & PersistWithIDRetry nil/retry-error guards
	assert.False(t, IsAlreadyExists(nil, errExists, "exists"))
	assert.True(t, IsAlreadyExists(errors.New("duplicate key found"), nil, "duplicate key"))
	assert.Nil(t, PersistWithIDRetry(ctx, nil, nil, nil, nil, nil).Instance)

	dupNoRetry := PersistWithIDRetry(ctx, &fakeStore{errs: []error{errExists}}, nil, map[string]any{FieldID: "AUD-1"}, existsPred, nil)
	assert.True(t, dupNoRetry.AlreadyExists)
	assert.False(t, dupNoRetry.Retried)

	dupNilRetry := PersistWithIDRetry(ctx, &fakeStore{errs: []error{errExists}}, nil, map[string]any{FieldID: "AUD-1"}, existsPred, func() (map[string]any, error) {
		return nil, errors.New("alloc failed")
	})
	assert.True(t, dupNilRetry.AlreadyExists)
	assert.False(t, dupNilRetry.Retried)

	// 5. Nil recorder guards across recorder & flush helpers
	RecordBuffered(ctx, nil, EventTypeObjectUpdate)
	RecordPersistOutcome(ctx, nil, EventTypeObjectUpdate, false, time.Millisecond, PersistResult{})
	RecordFlushWrite(ctx, nil, false, time.Millisecond, true, true)
}

func TestAuditMatchMergeSnapshotAndFlush_Boundaries(t *testing.T) {
	t.Parallel()

	// 1. RuleMatches severity mismatch and non-empty target_id rejection
	rule := Rule{EventTypes: []string{EventTypeObjectUpdate}, Severities: []string{SeverityLow}}
	assert.False(t, RuleMatches(rule, map[string]any{
		objects.FieldKeyEventType: EventTypeObjectUpdate,
		objects.FieldKeySeverity:  "high",
	}))
	assert.False(t, RuleMatches(rule, map[string]any{
		objects.FieldKeyEventType: EventTypeObjectUpdate,
		objects.FieldKeySeverity:  SeverityLow,
		objects.FieldKeyTargetID:  "OBJ-1",
	}))

	// 2. MergeMetrics with aggregated_event_ids ranges and zero-event error rate
	m1 := map[string]any{
		MergeKeyEventCount:         0,
		MergeKeyAggregatedEventIDs: []string{"AUD-1..AUD-3"},
	}
	m2 := map[string]any{
		MergeKeyEventCount:         0,
		MergeKeyAggregatedEventIDs: []string{"AUD-4"},
	}
	merged := MergeMetrics(Prefix, RangeSeparator, m1, m2)
	assert.Equal(t, []string{"AUD-1..AUD-4"}, merged[MergeKeyAggregatedEventIDs])
	assert.Equal(t, float64(0), merged[MergeKeyErrorRate])

	// 3. DurationSeconds with positive MaxCreationTime
	snap := MetricsSnapshot{
		EventsCreated:     2,
		TotalCreationTime: 200 * time.Millisecond,
		MaxCreationTime:   150 * time.Millisecond,
	}
	dur := snap.DurationSeconds()
	assert.InDelta(t, 0.1, dur.Avg, 1e-9)
	assert.InDelta(t, 0.15, dur.Slowest, 1e-9)

	// 4. ValidateSummary with a valid built event map
	b, err := NewEventBuilder()
	require.NoError(t, err)
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	PopulateEvent(b, "AUD-900", t.TempDir(), ActorSystem, now.Format(time.RFC3339), &EventOptions{
		EventType: EventTypeAggregatedSummary,
		Operation: "Aggregated 2 events",
		Severity:  SeverityLow,
	})
	validEv, err := b.Build()
	require.NoError(t, err)
	validEv[objects.FieldKeyDescription] = "Aggregated 2 events"
	res := ValidateSummary(context.Background(), validEv)
	assert.NoError(t, res.Err)
	assert.True(t, res.OK)

	// 5. Nested BeginEventCreation re-entrant depth decrement
	doneOuter := BeginEventCreation()
	doneInner := BeginEventCreation()
	assert.True(t, IsCreatingEvent())
	doneInner()
	assert.True(t, IsCreatingEvent())
	doneOuter()
	assert.False(t, IsCreatingEvent())
}
