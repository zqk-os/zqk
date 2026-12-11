package test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestAppendUniqueRef_EdgeCases(t *testing.T) {
	var refs []string
	if !appendUniqueRef(&refs, "REQ-EDGE-001") {
		t.Fatal("expected first insert to return true")
	}
	if appendUniqueRef(&refs, "REQ-EDGE-001") {
		t.Fatal("expected duplicate insert to return false")
	}
	if !appendUniqueRef(&refs, "REQ-EDGE-002") {
		t.Fatal("expected second distinct insert to return true")
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 unique refs, got %d", len(refs))
	}
}

func TestAppendRecentEvent_CapsAtTen(t *testing.T) {
	s := NewDashboardState()
	for i := 1; i <= 12; i++ {
		s.appendRecentEvent(LifecycleEventSummary{
			Message: fmt.Sprintf("event-%d", i),
		})
	}
	if len(s.RecentEvents) != 10 {
		t.Fatalf("expected 10 recent events after cap, got %d", len(s.RecentEvents))
	}
	if s.RecentEvents[0].Message != "event-3" {
		t.Fatalf("expected oldest retained event to be event-3, got %q", s.RecentEvents[0].Message)
	}
	if s.RecentEvents[9].Message != "event-12" {
		t.Fatalf("expected newest retained event to be event-12, got %q", s.RecentEvents[9].Message)
	}
}

func TestSeedRecentEventsFromWAL_ReplaysRelevantEvents(t *testing.T) {
	projectRoot := t.TempDir()
	wal, err := lifecycle.GetOrCreateLifecycleWAL(projectRoot)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL failed: %v", err)
	}
	t.Cleanup(func() {
		_ = wal.Close()
	})

	events := []*lifecycle.LifecycleEvent{
		{
			EventType:   lifecycle.EventTypeCriterionSatisfied,
			CriterionID: "CRIT-EDGE-001",
			Scope:       map[string]string{"pkg": "cmd/zqk/test"},
			Ts:          time.Now().UTC(),
		},
		{
			EventType:  lifecycle.EventTypeStatusTransition,
			Kind:       objects.KindCriteria,
			ID:         "CRIT-EDGE-001",
			FromStatus: objects.ObjectStatusInProgress,
			ToStatus:   objects.ObjectStatusComplete,
			Ts:         time.Now().UTC(),
		},
		{
			EventType:  lifecycle.EventTypeStatusTransition,
			Kind:       objects.KindTestCase,
			ID:         "TST-EDGE-001",
			FromStatus: objects.ObjectStatusInProgress,
			ToStatus:   objects.ObjectStatusComplete,
			Ts:         time.Now().UTC(),
		},
		{
			EventType:  lifecycle.EventTypeStatusTransition,
			Kind:       objects.KindGoal,
			ID:         "GOAL-EDGE-001",
			FromStatus: objects.ObjectStatusOriginated,
			ToStatus:   objects.ObjectStatusInProgress,
			Ts:         time.Now().UTC(),
		},
	}
	for _, ev := range events {
		if err := wal.Append(ev); err != nil {
			t.Fatalf("wal.Append failed: %v", err)
		}
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("wal.Sync failed: %v", err)
	}

	s := NewDashboardState()
	tc := &TestCaseModel{
		ID:            "TST-EDGE-001",
		Title:         "Edge Test Case",
		Status:        objects.ObjectStatusInProgress,
		TotalCriteria: 1,
		Criteria: []*CriterionState{
			{ID: "CRIT-EDGE-001", Status: objects.ObjectStatusInProgress},
		},
		Lineage: &LineageChain{IsIntact: true},
	}
	s.TestCases[tc.ID] = tc
	s.CriteriaIndex["CRIT-EDGE-001"] = []*TestCaseModel{tc}

	s.seedRecentEventsFromWAL(projectRoot)

	if len(s.RecentEvents) < 3 {
		t.Fatalf("expected at least 3 seeded events from WAL, got %d", len(s.RecentEvents))
	}
	if tc.Status != objects.ObjectStatusComplete {
		t.Fatalf("expected test case status %q, got %q", objects.ObjectStatusComplete, tc.Status)
	}
}

func TestHandleReferenceLinkedLocked_AndLineageGuards(t *testing.T) {
	s := NewDashboardState()
	ts := time.Now().UTC()

	// Non-test-case event is ignored.
	s.handleReferenceLinkedLocked(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeReferenceLinked,
		Kind:       objects.KindRequirement,
		ID:         "REQ-EDGE-001",
		TargetKind: objects.KindCriteria,
		TargetID:   "CRIT-EDGE-001",
	}, ts)
	if len(s.RecentEvents) != 0 {
		t.Fatalf("expected non-test-case event to be ignored, got %d events", len(s.RecentEvents))
	}

	// Unknown / empty test case ID returns nil from getOrHydrateTestCaseLocked.
	if got := s.getOrHydrateTestCaseLocked(""); got != nil {
		t.Fatalf("expected nil for empty tcID, got %+v", got)
	}
	s.handleReferenceLinkedLocked(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeReferenceLinked,
		Kind:       objects.KindTestCase,
		ID:         "TST-MISSING-999",
		TargetKind: objects.KindCriteria,
		TargetID:   "CRIT-EDGE-001",
	}, ts)

	// Guard paths on refreshLineageLocked.
	s.refreshLineageLocked(nil)

	tc := &TestCaseModel{
		ID:      "TST-EDGE-002",
		Title:   "Linked Edge TC",
		Status:  objects.ObjectStatusInProgress,
		Lineage: &LineageChain{IsIntact: true},
	}
	s.TestCases[tc.ID] = tc
	s.refreshLineageLocked(tc) // empty projectRoot early return

	// Link criteria (new + duplicate).
	s.handleReferenceLinkedLocked(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeReferenceLinked,
		Kind:       objects.KindTestCase,
		ID:         tc.ID,
		TargetKind: objects.KindCriteria,
		TargetID:   "CRIT-EDGE-002",
	}, ts)
	s.handleReferenceLinkedLocked(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeReferenceLinked,
		Kind:       objects.KindTestCase,
		ID:         tc.ID,
		TargetKind: objects.KindCriteria,
		TargetID:   "CRIT-EDGE-002",
	}, ts)
	if tc.TotalCriteria != 1 {
		t.Fatalf("expected 1 unique criterion linked, got %d", tc.TotalCriteria)
	}

	// Link backlog item and requirement (with valid projectRoot so refreshLineageLocked runs).
	s.projectRoot = t.TempDir()
	t.Cleanup(func() {
		var fs *storage.FileObjectStorage
		if concrete, ok := s.storage.(*storage.FileObjectStorage); ok {
			fs = concrete
		}
		if err := testkit.RunStandardTeardown(testkit.TempProjectTeardown(s.projectRoot, fs)); err != nil {
			t.Logf("storage teardown: %v", err)
		}
	})
	s.handleReferenceLinkedLocked(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeReferenceLinked,
		Kind:       objects.KindTestCase,
		ID:         tc.ID,
		TargetKind: objects.KindBacklogItem,
		TargetID:   "BLI-EDGE-001",
	}, ts)
	s.handleReferenceLinkedLocked(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeReferenceLinked,
		Kind:       objects.KindTestCase,
		ID:         tc.ID,
		TargetKind: objects.KindRequirement,
		TargetID:   "REQ-EDGE-001",
	}, ts)
	if len(tc.BacklogItemRefs) != 1 || tc.BacklogItemRefs[0] != "BLI-EDGE-001" {
		t.Fatalf("expected BLI-EDGE-001 linked, got %v", tc.BacklogItemRefs)
	}
	if len(tc.RequirementRefs) != 1 || tc.RequirementRefs[0] != "REQ-EDGE-001" {
		t.Fatalf("expected REQ-EDGE-001 linked, got %v", tc.RequirementRefs)
	}
}

func TestSubscribeWAL_CanceledContextExitsCleanly(t *testing.T) {
	projectRoot := t.TempDir()
	s := NewDashboardState()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	updateCh := make(chan struct{}, 1)
	s.SubscribeWAL(ctx, projectRoot, updateCh)
}

func TestResolveRequirementsFromCriteria_EdgeGuards(t *testing.T) {
	ctx := context.Background()
	if got := resolveRequirementsFromCriteria(ctx, nil, nil, []string{"CRIT-EDGE-001"}); got != nil {
		t.Fatalf("expected nil when storage provider is nil, got %v", got)
	}
	if got := resolveRequirementsFromCriteria(ctx, nil, nil, nil); got != nil {
		t.Fatalf("expected nil when criteriaRefs is empty, got %v", got)
	}
}
