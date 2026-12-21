package test

import (
	"context"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/storage"
)

func TestReleaseCoverageToTUIQAPayload(t *testing.T) {
	if got := toTUIQAPayload(nil); got != nil {
		t.Fatalf("nil payload converted to %+v", got)
	}
	if got := toTUILineageChain(nil); got != nil {
		t.Fatalf("nil lineage converted to %+v", got)
	}
	if got := toTUILineageNode(nil); got != nil {
		t.Fatalf("nil lineage node converted to %+v", got)
	}
	if got := toTUILineageNodes(nil); got != nil {
		t.Fatalf("empty lineage nodes converted to %+v", got)
	}

	lineage := &LineageChain{
		RootObject:   &LineageNode{ID: "GOAL-1", Kind: "goal", Status: "active", Title: "Goal"},
		Requirements: []*LineageNode{{ID: "REQ-1", Kind: "requirement", Status: "active", Title: "Requirement"}, nil},
		BacklogItems: []*LineageNode{{ID: "BLI-1", Kind: "backlog_item", Status: "active", Title: "Backlog"}},
		Milestones:   []*LineageNode{{ID: "MIL-1", Kind: "milestone", Status: "active", Title: "Milestone"}},
		IsIntact:     true,
	}
	satisfied := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	src := &DashboardLitePayload{
		TotalTestCases:    2,
		InFlightCount:     1,
		RegressionCount:   1,
		SatisfiedCriteria: 3,
		TotalCriteria:     4,
		IntactChains:      1,
		TestCaseOrder:     []string{"TC-1"},
		TestCases: map[string]*TestCaseModel{
			"nil": nil,
			"TC-1": {
				ID:              "TC-1",
				Title:           "Coverage",
				Status:          "passing",
				PathOrID:        "pkg/example",
				Scope:           "unit",
				Category:        "regression",
				Lineage:         lineage,
				RequirementRefs: []string{"REQ-1"},
				BacklogItemRefs: []string{"BLI-1"},
				GoalRefs:        []string{"GOAL-1"},
				Criteria: []*CriterionState{
					nil,
					{ID: "CRIT-1", Status: "satisfied", Description: "covered", LastSatisfied: satisfied},
				},
				RemainingOpenCount: 1,
				TotalCriteria:      2,
				CompletedCriteria:  1,
			},
		},
		UnboundTestCriteria: []*UnboundCriterionModel{
			nil,
			{ID: "CRIT-2", Title: "Unbound", Status: "open", Category: "test", ValidationMethod: "automated", Lineage: &LineageChain{BrokenReason: "missing requirement"}},
		},
		RecentEvents: []LifecycleEventSummary{{
			Timestamp:   satisfied,
			EventType:   "satisfied",
			CriterionID: "CRIT-1",
			ObjectID:    "TC-1",
			Kind:        "test_case",
			Scope:       map[string]string{"suite": "unit"},
			Message:     "criterion satisfied",
		}},
	}

	out := toTUIQAPayload(src)
	if out.TotalTestCases != 2 || out.InFlightCount != 1 || out.RegressionCount != 1 || out.SatisfiedCriteria != 3 || out.TotalCriteria != 4 || out.IntactChains != 1 {
		t.Fatalf("summary counters were not copied: %+v", out)
	}
	if len(out.TestCaseOrder) != 1 || out.TestCaseOrder[0] != "TC-1" {
		t.Fatalf("test case order = %v", out.TestCaseOrder)
	}
	if _, ok := out.TestCases["nil"]; ok {
		t.Fatal("nil test case should be omitted")
	}
	tc := out.TestCases["TC-1"]
	if tc == nil {
		t.Fatal("TC-1 missing from converted payload")
	}
	if tc.Title != "Coverage" || tc.Status != "passing" || tc.PathOrID != "pkg/example" || tc.Scope != "unit" || tc.Category != "regression" {
		t.Fatalf("test case fields = %+v", tc)
	}
	if tc.RemainingOpenCount != 1 || tc.TotalCriteria != 2 || tc.CompletedCriteria != 1 {
		t.Fatalf("criteria counters = %+v", tc)
	}
	if len(tc.Criteria) != 1 || tc.Criteria[0].ID != "CRIT-1" || !tc.Criteria[0].LastSatisfied.Equal(satisfied) {
		t.Fatalf("criteria = %+v", tc.Criteria)
	}
	if len(tc.RequirementRefs) != 1 || tc.RequirementRefs[0] != "REQ-1" || len(tc.BacklogItemRefs) != 1 || len(tc.GoalRefs) != 1 {
		t.Fatalf("references = %+v", tc)
	}
	if tc.Lineage == nil || !tc.Lineage.IsIntact || tc.Lineage.RootObject.ID != "GOAL-1" {
		t.Fatalf("lineage = %+v", tc.Lineage)
	}
	if len(tc.Lineage.Requirements) != 2 || tc.Lineage.Requirements[0].ID != "REQ-1" || tc.Lineage.Requirements[1] != nil {
		t.Fatalf("requirement lineage = %+v", tc.Lineage.Requirements)
	}
	if tc.Lineage.BacklogItems[0].ID != "BLI-1" || tc.Lineage.Milestones[0].ID != "MIL-1" {
		t.Fatalf("lineage children = %+v", tc.Lineage)
	}
	if len(out.UnboundTestCriteria) != 1 || out.UnboundTestCriteria[0].ID != "CRIT-2" || out.UnboundTestCriteria[0].Lineage.BrokenReason != "missing requirement" {
		t.Fatalf("unbound criteria = %+v", out.UnboundTestCriteria)
	}
	if len(out.RecentEvents) != 1 || out.RecentEvents[0].Message != "criterion satisfied" || out.RecentEvents[0].Scope["suite"] != "unit" {
		t.Fatalf("recent events = %+v", out.RecentEvents)
	}
}

func TestReleaseCoverageTUIPortLoadsEmptyProject(t *testing.T) {
	port := NewTUIPort()
	if port == nil {
		t.Fatal("NewTUIPort returned nil")
	}
	root := t.TempDir()
	sp := storage.NewNoopObjectStorage()

	loaded, err := port.LoadQADashboard(context.Background(), root, sp)
	if err != nil {
		t.Fatalf("LoadQADashboard: %v", err)
	}
	if loaded == nil {
		t.Fatal("LoadQADashboard returned nil payload")
	}
	if loaded.TotalTestCases != len(loaded.TestCases) {
		t.Fatalf("loaded total = %d, test cases = %d", loaded.TotalTestCases, len(loaded.TestCases))
	}

	rescanned, err := port.RescanQADashboard(context.Background(), root, sp)
	if err != nil {
		t.Fatalf("RescanQADashboard: %v", err)
	}
	if rescanned == nil {
		t.Fatal("RescanQADashboard returned nil payload")
	}
	if rescanned.TotalTestCases != len(rescanned.TestCases) {
		t.Fatalf("rescanned total = %d, test cases = %d", rescanned.TotalTestCases, len(rescanned.TestCases))
	}
}
