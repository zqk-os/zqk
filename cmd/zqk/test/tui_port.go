package test

import (
	"context"

	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/tui"
)

type tuiQAPort struct{}

// NewTUIPort returns a QADashboardPort adapter backed by cmd/zqk/test.
func NewTUIPort() tui.QADashboardPort {
	return tuiQAPort{}
}

func (tuiQAPort) LoadQADashboard(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) (*tui.QADashboardPayload, error) {
	dState := NewDashboardStateWithProjectRoot(projectRoot)
	loaded, err := dState.LoadFromLiteFile(projectRoot)
	hasBrokenData := false
	if loaded && err == nil && len(dState.TestCases) > 0 {
		for _, tc := range dState.TestCases {
			if tc.Title == "" && tc.Lineage == nil {
				hasBrokenData = true
				break
			}
		}
	}
	if !loaded || err != nil || len(dState.TestCases) == 0 || hasBrokenData {
		if sp == nil && projectRoot != "" {
			if factory, fErr := storage.NewStorageFactory(ctx, projectRoot); fErr == nil {
				sp = factory.GetStorage()
			}
		}
		if sp != nil {
			_ = dState.ScanFromStorage(ctx, sp)
			if len(dState.TestCases) > 0 {
				_ = dState.SaveToLiteFile(projectRoot)
			}
		}
	}
	return toTUIQAPayload(dState.BuildPayload()), nil
}

func (tuiQAPort) RescanQADashboard(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) (*tui.QADashboardPayload, error) {
	if sp == nil && projectRoot != "" {
		if factory, fErr := storage.NewStorageFactory(ctx, projectRoot); fErr == nil {
			sp = factory.GetStorage()
		}
	}
	dState := NewDashboardStateWithProjectRoot(projectRoot)
	if sp != nil {
		if err := dState.ScanFromStorage(ctx, sp); err == nil && len(dState.TestCases) > 0 {
			_ = dState.SaveToLiteFile(projectRoot)
		}
	}
	return toTUIQAPayload(dState.BuildPayload()), nil
}

func toTUIQAPayload(src *DashboardLitePayload) *tui.QADashboardPayload {
	if src == nil {
		return nil
	}
	out := &tui.QADashboardPayload{
		TotalTestCases:    src.TotalTestCases,
		InFlightCount:     src.InFlightCount,
		RegressionCount:   src.RegressionCount,
		SatisfiedCriteria: src.SatisfiedCriteria,
		TotalCriteria:     src.TotalCriteria,
		IntactChains:      src.IntactChains,
		TestCaseOrder:     src.TestCaseOrder,
		TestCases:         make(map[string]*tui.TestCaseModel, len(src.TestCases)),
	}
	for id, tc := range src.TestCases {
		if tc == nil {
			continue
		}
		criteria := make([]*tui.CriterionState, 0, len(tc.Criteria))
		for _, cr := range tc.Criteria {
			if cr == nil {
				continue
			}
			criteria = append(criteria, &tui.CriterionState{
				ID:            cr.ID,
				Status:        cr.Status,
				Description:   cr.Description,
				LastSatisfied: cr.LastSatisfied,
			})
		}
		out.TestCases[id] = &tui.TestCaseModel{
			ID:                 tc.ID,
			Title:              tc.Title,
			Status:             tc.Status,
			PathOrID:           tc.PathOrID,
			Scope:              tc.Scope,
			Category:           tc.Category,
			Lineage:            toTUILineageChain(tc.Lineage),
			RequirementRefs:    tc.RequirementRefs,
			BacklogItemRefs:    tc.BacklogItemRefs,
			GoalRefs:           tc.GoalRefs,
			Criteria:           criteria,
			RemainingOpenCount: tc.RemainingOpenCount,
			TotalCriteria:      tc.TotalCriteria,
			CompletedCriteria:  tc.CompletedCriteria,
		}
	}
	for _, uc := range src.UnboundTestCriteria {
		if uc == nil {
			continue
		}
		out.UnboundTestCriteria = append(out.UnboundTestCriteria, &tui.UnboundCriterionModel{
			ID:               uc.ID,
			Title:            uc.Title,
			Status:           uc.Status,
			Category:         uc.Category,
			ValidationMethod: uc.ValidationMethod,
			Lineage:          toTUILineageChain(uc.Lineage),
		})
	}
	for _, ev := range src.RecentEvents {
		out.RecentEvents = append(out.RecentEvents, tui.LifecycleEventSummary{
			Timestamp:   ev.Timestamp,
			EventType:   ev.EventType,
			CriterionID: ev.CriterionID,
			ObjectID:    ev.ObjectID,
			Kind:        ev.Kind,
			Scope:       ev.Scope,
			Message:     ev.Message,
		})
	}
	return out
}

func toTUILineageChain(src *LineageChain) *tui.LineageChain {
	if src == nil {
		return nil
	}
	return &tui.LineageChain{
		RootObject:   toTUILineageNode(src.RootObject),
		Requirements: toTUILineageNodes(src.Requirements),
		BacklogItems: toTUILineageNodes(src.BacklogItems),
		Milestones:   toTUILineageNodes(src.Milestones),
		IsIntact:     src.IsIntact,
		BrokenReason: src.BrokenReason,
	}
}

func toTUILineageNodes(src []*LineageNode) []*tui.LineageNode {
	if len(src) == 0 {
		return nil
	}
	out := make([]*tui.LineageNode, 0, len(src))
	for _, n := range src {
		out = append(out, toTUILineageNode(n))
	}
	return out
}

func toTUILineageNode(src *LineageNode) *tui.LineageNode {
	if src == nil {
		return nil
	}
	return &tui.LineageNode{
		ID:     src.ID,
		Kind:   src.Kind,
		Status: src.Status,
		Title:  src.Title,
	}
}
