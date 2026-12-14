// Package strategicalign classifies goal-work alignment over the active strategic set.
package strategicalign

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
)

// WorkClass is how a backlog item relates to the active goal set.
type WorkClass string

const (
	// WorkAligned traces to at least one goal in the scoring set.
	WorkAligned WorkClass = "aligned"
	// WorkParked traces only to goals outside the scoring set (inactive / other vision).
	WorkParked WorkClass = "parked"
	// WorkGap has no goal lineage at all.
	WorkGap WorkClass = "gap"
)

// Options control which goals participate in alignment scoring.
type Options struct {
	// IncludeInactive scores against every non-archived goal (labels inactive separately).
	IncludeInactive bool
	// VisionID scopes scoring to goals belonging to that vision (active or not).
	VisionID string
}

// GoalInfo is a minimal goal census row used for active-set filtering.
type GoalInfo struct {
	ID        string
	Status    string
	VisionRef string
}

// VisionInfo is a minimal vision census row.
type VisionInfo struct {
	ID     string
	Status string
}

// ActiveVisionID returns the first active vision id (sorted for stability when multiple).
func ActiveVisionID(visions []VisionInfo) string {
	var active []string
	for _, v := range visions {
		if strings.EqualFold(strings.TrimSpace(v.Status), objects.ObjectStatusActive) {
			if id := strings.TrimSpace(v.ID); id != "" {
				active = append(active, id)
			}
		}
	}
	if len(active) == 0 {
		return ""
	}
	// Prefer lexicographically smallest for deterministic reporting when invariants break.
	best := active[0]
	for _, id := range active[1:] {
		if id < best {
			best = id
		}
	}
	return best
}

// ScoringGoalIDs returns the goal id set used for alignment scoring.
// Default: status == active. With VisionID: goals whose vision_ref matches (or goals
// listed under that vision when VisionRef empty is excluded unless IncludeInactive).
// With IncludeInactive: all non-archived goals (caller should already exclude archived).
func ScoringGoalIDs(goals []GoalInfo, opts Options) map[string]bool {
	out := make(map[string]bool)
	visionFilter := strings.TrimSpace(opts.VisionID)
	for _, g := range goals {
		id := strings.TrimSpace(g.ID)
		if id == "" {
			continue
		}
		status := strings.TrimSpace(g.Status)
		if strings.EqualFold(status, objects.ObjectStatusArchived) {
			continue
		}
		if visionFilter != "" {
			if strings.TrimSpace(g.VisionRef) != visionFilter {
				continue
			}
			if opts.IncludeInactive || strings.EqualFold(status, objects.ObjectStatusActive) {
				out[id] = true
			}
			continue
		}
		if opts.IncludeInactive {
			out[id] = true
			continue
		}
		if strings.EqualFold(status, objects.ObjectStatusActive) {
			out[id] = true
		}
	}
	return out
}

// ClassifyRefs places a work item into aligned / parked / gap given its resolved goal refs.
func ClassifyRefs(refs map[string]bool, scoringGoals map[string]bool) WorkClass {
	if len(refs) == 0 {
		return WorkGap
	}
	for g := range refs {
		if scoringGoals[g] {
			return WorkAligned
		}
	}
	return WorkParked
}

// InactiveGoalIDs returns non-archived goals that are not in the scoring set.
func InactiveGoalIDs(goals []GoalInfo, scoringGoals map[string]bool) map[string]bool {
	out := make(map[string]bool)
	for _, g := range goals {
		id := strings.TrimSpace(g.ID)
		if id == "" || scoringGoals[id] {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(g.Status), objects.ObjectStatusArchived) {
			continue
		}
		out[id] = true
	}
	return out
}

// IsStrategicKind reports whether activate/deactivate apply to this object kind.
func IsStrategicKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case objects.KindVision, objects.KindMission, objects.KindGoal:
		return true
	default:
		return false
	}
}

// DeactivateStatus returns the reversible inactive status for a strategic kind.
func DeactivateStatus(kind string) string {
	switch strings.TrimSpace(kind) {
	case objects.KindGoal:
		return objects.ObjectStatusProposed
	default:
		return objects.ObjectStatusDraft
	}
}

// ActivateStatus returns the active lifecycle status for strategic kinds.
func ActivateStatus() string {
	return objects.ObjectStatusActive
}
