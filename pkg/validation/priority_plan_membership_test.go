package validation

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestLinkedBacklogItemsAllTerminal(t *testing.T) {
	tests := []struct {
		name          string
		planID        string
		childStatuses map[string]string
		want          bool
	}{
		{
			name:   "all complete children",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusComplete,
				"BLI-002": objects.ObjectStatusComplete,
			},
			want: true,
		},
		{
			name:   "mixed complete and archived children",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusComplete,
				"BLI-002": objects.ObjectStatusArchived,
			},
			want: true,
		},
		{
			name:   "has deferred child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusComplete,
				"BLI-002": objects.ObjectStatusDeferred,
			},
			want: false,
		},
		{
			name:   "has roadmap child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusComplete,
				"BLI-002": objects.ObjectStatusRoadmap,
			},
			want: false,
		},
		{
			name:   "has in_progress child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusComplete,
				"BLI-002": objects.ObjectStatusInProgress,
			},
			want: false,
		},
		{
			name:   "has planned child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusComplete,
				"BLI-002": objects.ObjectStatusPlanned,
			},
			want: false,
		},
		{
			name:   "has exploring child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusComplete,
				"BLI-002": objects.ObjectStatusExploring,
			},
			want: false,
		},
		{
			name:          "no children (fail-closed false)",
			planID:        "PRI-TEST-001",
			childStatuses: map[string]string{},
			want:          false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := make([]string, 0, len(tt.childStatuses))
			for id := range tt.childStatuses {
				deps = append(deps, id)
			}
			opts := &ValidationOptions{
				DependentsLookup: func(id string) []string {
					if id == tt.planID {
						return deps
					}
					return nil
				},
				ObjectStatusLookup: func(id string) (string, error) {
					return tt.childStatuses[id], nil
				},
				ObjectLookup: func(id string) (map[string]any, error) {
					return map[string]any{
						objects.FieldKeyID:              id,
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyStatus:          tt.childStatuses[id],
						objects.FieldKeyPriorityPlanRef: tt.planID,
					}, nil
				},
			}
			got := LinkedBacklogItemsAllTerminal(tt.planID, opts, func(id string) string {
				return objects.KindBacklogItem
			})
			if got != tt.want {
				t.Errorf("LinkedBacklogItemsAllTerminal() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLinkedBacklogItemsAllReadyOrLater(t *testing.T) {
	tests := []struct {
		name          string
		planID        string
		childStatuses map[string]string
		want          bool
	}{
		{
			name:   "all planned children",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusPlanned,
				"BLI-002": objects.ObjectStatusPlanned,
			},
			want: true,
		},
		{
			name:   "mixed planned and in_progress children",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusPlanned,
				"BLI-002": objects.ObjectStatusInProgress,
			},
			want: true,
		},
		{
			name:   "mixed planned and complete children",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusPlanned,
				"BLI-002": objects.ObjectStatusComplete,
			},
			want: true,
		},
		{
			name:   "has deferred child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusPlanned,
				"BLI-002": objects.ObjectStatusDeferred,
			},
			want: false,
		},
		{
			name:   "has roadmap child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusPlanned,
				"BLI-002": objects.ObjectStatusRoadmap,
			},
			want: false,
		},
		{
			name:   "has exploring child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusPlanned,
				"BLI-002": objects.ObjectStatusExploring,
			},
			want: false,
		},
		{
			name:   "has validated child",
			planID: "PRI-TEST-001",
			childStatuses: map[string]string{
				"BLI-001": objects.ObjectStatusPlanned,
				"BLI-002": objects.ObjectStatusValidated,
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := make([]string, 0, len(tt.childStatuses))
			for id := range tt.childStatuses {
				deps = append(deps, id)
			}
			opts := &ValidationOptions{
				DependentsLookup: func(id string) []string {
					if id == tt.planID {
						return deps
					}
					return nil
				},
				ObjectStatusLookup: func(id string) (string, error) {
					return tt.childStatuses[id], nil
				},
				ObjectLookup: func(id string) (map[string]any, error) {
					return map[string]any{
						objects.FieldKeyID:              id,
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyStatus:          tt.childStatuses[id],
						objects.FieldKeyPriorityPlanRef: tt.planID,
					}, nil
				},
			}
			got := LinkedBacklogItemsAllReadyOrLater(tt.planID, opts, func(id string) string {
				return objects.KindBacklogItem
			})
			if got != tt.want {
				t.Errorf("LinkedBacklogItemsAllReadyOrLater() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLinkedBacklogItemsAllTerminal_NonEmptyBoundaries(t *testing.T) {
	t.Parallel()
	const planID = "PRI-BOUNDARY-1"

	cases := []struct {
		name string
		opts *ValidationOptions
		want bool
	}{
		{
			name: "only non-backlog dependents fails closed",
			opts: &ValidationOptions{
				DependentsLookup: func(string) []string { return []string{"GOAL-1", "REQ-1"} },
				ObjectStatusLookup: func(string) (string, error) {
					return objects.ObjectStatusComplete, nil
				},
			},
			want: false,
		},
		{
			name: "only stale unlinked backlog dependent fails closed",
			opts: &ValidationOptions{
				DependentsLookup: func(string) []string { return []string{"BLI-STALE-1"} },
				ObjectStatusLookup: func(string) (string, error) {
					return objects.ObjectStatusComplete, nil
				},
				ObjectLookup: func(id string) (map[string]any, error) {
					return map[string]any{
						objects.FieldKeyID:              id,
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyPriorityPlanRef: "PRI-OTHER",
					}, nil
				},
			},
			want: false,
		},
		{
			name: "only ghost deleted backlog dependent fails closed",
			opts: &ValidationOptions{
				DependentsLookup: func(string) []string { return []string{"BLI-GHOST-1"} },
				ObjectStatusLookup: func(string) (string, error) {
					return "", errors.New("not found")
				},
			},
			want: false,
		},
		{
			name: "terminal backlog dependent plus ghost passes",
			opts: &ValidationOptions{
				DependentsLookup: func(string) []string { return []string{"BLI-GHOST-1", "BLI-DONE-1"} },
				ObjectStatusLookup: func(id string) (string, error) {
					if id == "BLI-DONE-1" {
						return objects.ObjectStatusComplete, nil
					}
					return "", errors.New("not found")
				},
				ObjectLookup: func(id string) (map[string]any, error) {
					if id == "BLI-DONE-1" {
						return map[string]any{
							objects.FieldKeyID:              id,
							objects.FieldKeyKind:            objects.KindBacklogItem,
							objects.FieldKeyPriorityPlanRef: planID,
						}, nil
					}
					return nil, errors.New("not found")
				},
			},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := LinkedBacklogItemsAllTerminal(planID, tc.opts, nil)
			if got != tc.want {
				t.Fatalf("LinkedBacklogItemsAllTerminal() = %v, want %v", got, tc.want)
			}
		})
	}
}

func newPriorityPlanMembershipTestValidator(t *testing.T) *GoValidator {
	t.Helper()
	lifecyclesDir := filepath.Join("..", "..", paths.ProcessInternalLifecyclesDir)
	loader := objects.NewLifecycleLoader(lifecyclesDir)
	if _, err := loader.LoadLifecycle(objects.KindPriorityPlan); err != nil {
		t.Fatalf("load priority_plan lifecycle: %v", err)
	}
	return NewGoValidatorWithLoaders(nil, loader)
}

func makePriorityPlanCompleteProbe(planID string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:     planID,
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
		objects.FieldKeyTitle:  "Empty plan completion boundary",
	}
}

func TestPriorityPlanComplete_EmptyPlanFailsClosed(t *testing.T) {
	t.Parallel()
	const planID = "PRI-EMPTY-COMPLETE-1"
	gv := newPriorityPlanMembershipTestValidator(t)
	planObj := makePriorityPlanCompleteProbe(planID)

	for _, fromState := range []string{
		objects.ObjectStatusGrooming,
		objects.ObjectStatusActive,
		objects.ObjectStatusInProgress,
	} {
		t.Run("from_"+fromState, func(t *testing.T) {
			t.Parallel()
			opts := &ValidationOptions{
				CurrentState:       fromState,
				ValidateLifecycle:  true,
				DependentsLookup:   func(string) []string { return []string{} },
				ObjectStatusLookup: func(string) (string, error) { return "", errors.New("not found") },
			}
			errs, warnings := gv.ValidateLifecycleState(t.Context(), objects.KindPriorityPlan, objects.ObjectStatusComplete, fromState, planObj, opts)
			_ = warnings
			if len(errs) == 0 {
				t.Fatalf("expected %s->complete with 0 linked BLIs to fail closed", fromState)
			}
			foundPrecond := false
			foundDetail := false
			for _, e := range errs {
				if strings.Contains(e.Message, PrecondLinkedBacklogAllTerminal) {
					foundPrecond = true
				}
				if strings.Contains(e.Message, ExplanationLinkedBacklogEmptyPlan) {
					foundDetail = true
				}
			}
			if !foundPrecond || !foundDetail {
				t.Fatalf("expected empty-plan precondition detail, got %+v", errs)
			}
		})
	}
}

func TestPriorityPlanComplete_GroomingWithChildren(t *testing.T) {
	t.Parallel()
	const planID = "PRI-GROOM-COMPLETE-1"
	gv := newPriorityPlanMembershipTestValidator(t)
	planObj := makePriorityPlanCompleteProbe(planID)

	makeOpts := func(statuses map[string]string) *ValidationOptions {
		deps := make([]string, 0, len(statuses))
		for id := range statuses {
			deps = append(deps, id)
		}
		return &ValidationOptions{
			CurrentState:      objects.ObjectStatusGrooming,
			ValidateLifecycle: true,
			DependentsLookup: func(id string) []string {
				if id == planID {
					return deps
				}
				return nil
			},
			ObjectStatusLookup: func(id string) (string, error) {
				return statuses[id], nil
			},
			ObjectLookup: func(id string) (map[string]any, error) {
				return map[string]any{
					objects.FieldKeyID:              id,
					objects.FieldKeyKind:            objects.KindBacklogItem,
					objects.FieldKeyPriorityPlanRef: planID,
				}, nil
			},
		}
	}

	t.Run("terminal linked BLIs succeed", func(t *testing.T) {
		t.Parallel()
		opts := makeOpts(map[string]string{
			"BLI-TERM-1": objects.ObjectStatusComplete,
			"BLI-TERM-2": objects.ObjectStatusArchived,
		})
		errs, warnings := gv.ValidateLifecycleState(t.Context(), objects.KindPriorityPlan, objects.ObjectStatusComplete, objects.ObjectStatusGrooming, planObj, opts)
		_ = warnings
		if len(errs) != 0 {
			t.Fatalf("expected grooming->complete with terminal linked BLIs to pass, got %+v", errs)
		}
	})

	t.Run("mixed terminal and planned BLI fails closed", func(t *testing.T) {
		t.Parallel()
		opts := makeOpts(map[string]string{
			"BLI-TERM-1": objects.ObjectStatusComplete,
			"BLI-OPEN-1": objects.ObjectStatusPlanned,
		})
		errs, warnings := gv.ValidateLifecycleState(t.Context(), objects.KindPriorityPlan, objects.ObjectStatusComplete, objects.ObjectStatusGrooming, planObj, opts)
		_ = warnings
		if len(errs) == 0 {
			t.Fatal("expected grooming->complete with open BLI to fail closed")
		}
	})
}
