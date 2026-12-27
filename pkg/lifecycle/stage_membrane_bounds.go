package lifecycle

import (
	"fmt"
	"slices"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
)

// Boundary reasons reported on MembraneHopPlan.Boundaries.
const (
	// MembraneBoundaryLineageHub marks a shared hub kind the walk never traverses through.
	MembraneBoundaryLineageHub = "lineage_hub"
	// MembraneBoundarySharedOwner marks a story object a live owner outside the hop still references.
	MembraneBoundarySharedOwner = "shared_with_live_owner"
)

// DefaultMembraneClusterLimit is the applied-member count above which callers
// such as object park refuse a hop unless the operator explicitly confirms it.
const DefaultMembraneClusterLimit = 100

// MembraneBoundary is an object the walk reached but stopped at: it stays on its
// current membrane and nothing behind it joins the hop.
type MembraneBoundary struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Reason  string `json:"reason"`
	OwnerID string `json:"owner_id,omitempty"`
}

// MembraneClusterLimitError refuses a hop whose applied-member count exceeds Limit.
type MembraneClusterLimitError struct {
	Size        int
	Limit       int
	ToStatus    string
	BlastRadius string
}

func (e *MembraneClusterLimitError) Error() string {
	if e == nil {
		return "membrane cluster limit exceeded"
	}
	return fmt.Sprintf(
		"membrane hop to %s would move %d objects (%s), above the %d-object cluster limit",
		e.ToStatus, e.Size, e.BlastRadius, e.Limit,
	)
}

// ClusterSize is the number of members that would change status.
func (p *MembraneHopPlan) ClusterSize() int {
	return len(p.AppliedMembers())
}

// CheckClusterLimit returns *MembraneClusterLimitError when more than limit members
// would change status. A non-positive limit disables the guard.
func (p *MembraneHopPlan) CheckClusterLimit(limit int) error {
	if p == nil || limit <= 0 {
		return nil
	}
	size := p.ClusterSize()
	if size <= limit {
		return nil
	}
	return &MembraneClusterLimitError{
		Size:        size,
		Limit:       limit,
		ToStatus:    p.To,
		BlastRadius: p.FormatBlastRadiusSummary(),
	}
}

// isMembraneHubKind reports kinds that many plans share. A hub is a lineage
// boundary: unless it is itself a seed, the walk stops at it instead of fanning
// out to every sibling that hangs off it.
func isMembraneHubKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case kindGoal, kindMilestone, kindMission, kindVision, kindWorkstream, kindRoadmap, kindStrategicPlan,
		objects.KindEpic, objects.KindPersona, objects.KindPolicy:
		return true
	default:
		return false
	}
}

// storyOwnerRank orders story kinds by ownership: an object is owned by linked
// objects of a higher rank (plan > backlog item > requirement > criteria > test case).
func storyOwnerRank(kind string) int {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case kindPriorityPlan:
		return 5
	case kindBacklogItem:
		return 4
	case kindRequirement:
		return 3
	case kindCriteria:
		return 2
	case objects.KindTestCase:
		return 1
	default:
		return 0
	}
}

// bounded reports whether hub and shared-owner boundaries apply; shared mode
// keeps its own seed-only walk and live-lane guard.
func (p *membraneHopPlanner) bounded() bool {
	return p.policy.Mode != objects.ShockwaveModeShared
}

func (p *membraneHopPlanner) read(id string) (map[string]any, error) {
	if obj, ok := p.readCache[id]; ok {
		return obj, nil
	}
	obj, err := p.reader.Read(p.ctx, p.secCtx, id)
	if err != nil || obj == nil {
		return obj, err
	}
	p.readCache[id] = obj
	return obj, nil
}

func (p *membraneHopPlanner) dependentsOf(id string) []string {
	if deps, ok := p.depCache[id]; ok {
		return deps
	}
	deps := p.dependents(id)
	p.depCache[id] = deps
	return deps
}

// effectivePolicy is the policy membership is judged by while the walk runs,
// normalized the same way walkCluster normalizes it once the walk finishes.
func (p *membraneHopPlanner) effectivePolicy() objects.ShockwavePolicy {
	pol := p.policy
	if pol.Mode == emptyValue || pol.Mode == objects.ShockwaveModeNone {
		pol.Mode = objects.ShockwaveModeCluster
	}
	return objects.FillShockwavePolicyDefaults(pol)
}

func (p *membraneHopPlanner) noteBoundary(b MembraneBoundary) {
	if _, ok := p.boundaries[b.ID]; !ok {
		p.boundaries[b.ID] = b
	}
}

// stopAtBoundary reports whether a dequeued non-seed object must not be traversed.
func (p *membraneHopPlanner) stopAtBoundary(id string, obj map[string]any) bool {
	if p.seedSet[id] || !p.bounded() {
		return false
	}
	kind := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyKind))
	if !isMembraneHubKind(kind) {
		return false
	}
	p.noteBoundary(MembraneBoundary{ID: id, Kind: kind, Reason: MembraneBoundaryLineageHub})
	if p.effectivePolicy().IsLineageKind(kind) {
		p.lineageParentIDs[id] = true
	}
	return true
}

func linkedRefIDs(obj map[string]any) []string {
	var out []string
	for field, val := range obj {
		if !strings.HasSuffix(field, "_ref") && !strings.HasSuffix(field, "_refs") {
			continue
		}
		out = append(out, StringRefsFromAny(val)...)
	}
	return out
}

func (p *membraneHopPlanner) isLiveOwnerStatus(status string) bool {
	st := strings.ToLower(strings.TrimSpace(status))
	return st != p.toStatus && st != objects.ObjectStatusArchived
}

// liveOutsideOwner finds a higher-ranked story object linked to id (either
// direction) that is not hopping and is still live. Unreadable links are dangling
// index entries and do not count as owners.
func (p *membraneHopPlanner) liveOutsideOwner(id string) (string, bool) {
	obj := p.loaded[id]
	rank := storyOwnerRank(objects.GetString(obj, objects.FieldKeyKind))
	linked := append(linkedRefIDs(obj), p.dependentsOf(id)...)
	slices.Sort(linked)
	for _, other := range slices.Compact(linked) {
		if other == id || p.seedSet[other] || p.eligible[other] {
			continue
		}
		ownerObj, err := p.read(other)
		if err != nil || ownerObj == nil {
			continue
		}
		if storyOwnerRank(objects.GetString(ownerObj, objects.FieldKeyKind)) <= rank {
			continue
		}
		if p.isLiveOwnerStatus(objects.GetString(ownerObj, objects.FieldKeyStatus)) {
			return other, true
		}
	}
	return emptyValue, false
}

// excludeSharedObjects marks every traversed non-seed object that a live owner
// outside the hop still references. It reports whether anything new was marked,
// in which case the walk must be redone without traversing through those objects.
func (p *membraneHopPlanner) excludeSharedObjects() bool {
	ids := make([]string, 0, len(p.eligible))
	for id := range p.eligible {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	added := false
	for _, id := range ids {
		if p.seedSet[id] {
			continue
		}
		if _, already := p.excluded[id]; already {
			continue
		}
		owner, shared := p.liveOutsideOwner(id)
		if !shared {
			continue
		}
		p.excluded[id] = MembraneBoundary{
			ID:      id,
			Kind:    strings.TrimSpace(objects.GetString(p.loaded[id], objects.FieldKeyKind)),
			Reason:  MembraneBoundarySharedOwner,
			OwnerID: owner,
		}
		added = true
	}
	return added
}

// walkBounded repeats the cluster walk until no traversed object is shared with
// a live owner outside the hop. The excluded set only grows, so this terminates.
func (p *membraneHopPlanner) walkBounded() error {
	for {
		if err := p.walkCluster(); err != nil {
			return err
		}
		if !p.bounded() || !p.excludeSharedObjects() {
			break
		}
		p.resetWalk()
	}
	return p.firstReadFailure()
}

func (p *membraneHopPlanner) firstReadFailure() error {
	if len(p.readFailures) == 0 {
		return nil
	}
	ids := make([]string, 0, len(p.readFailures))
	for id := range p.readFailures {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return p.blocked(ids[0], fmt.Sprintf("failed to read: %v", p.readFailures[ids[0]]))
}

func (p *membraneHopPlanner) sortedBoundaries() []MembraneBoundary {
	out := make([]MembraneBoundary, 0, len(p.boundaries))
	for _, b := range p.boundaries {
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b MembraneBoundary) int { return strings.Compare(a.ID, b.ID) })
	return out
}
