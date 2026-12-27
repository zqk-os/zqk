package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/storage"
)

// TRACK: / /
// archive promote (and park lateral exits)
// execute lifecycle shockwave policy (cluster vs prune). Raw status Update and
// non-archive promote hops are not on this path.

// ObjectReadUpdater is the storage surface a stage-membrane hop needs.
type ObjectReadUpdater interface {
	Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
	Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error
}

// LifecycleLookup loads per-kind transition graphs.
type LifecycleLookup interface {
	LoadLifecycle(kind string) (*objects.Lifecycle, error)
}

// MembraneMember is one object in a planned stage-membrane hop.
type MembraneMember struct {
	ID          string
	Kind        string
	From        string
	To          string
	Skip        bool // already at target
	ClearFields []string
}

// LineageParentRollup is the observable that a cluster hop stopped at a trunk:
// the parent status does not change; dependents_by_status shows the collapsed branch.
type LineageParentRollup struct {
	ID                 string         `json:"id"`
	Kind               string         `json:"kind"`
	Status             string         `json:"status"`
	DependentsByStatus map[string]int `json:"dependents_by_status"`
	LiveDependents     int            `json:"live_dependents"`
	ArchivedDependents int            `json:"archived_dependents"`
}

// MembraneHopPlan is the all-or-nothing set for one park (or equivalent) hop.
type MembraneHopPlan struct {
	To             string
	Policy         objects.ShockwavePolicy
	Members        []MembraneMember
	LineageParents []LineageParentRollup
	Boundaries     []MembraneBoundary
}

// MembraneHopBlockedError means no member of the tree may cross until BlockingID is resolved.
type MembraneHopBlockedError struct {
	BlockingID string
	Reason     string
	ClusterIDs []string
	ToStatus   string
}

func (e *MembraneHopBlockedError) Error() string {
	if e == nil {
		return "membrane hop blocked"
	}
	if len(e.ClusterIDs) <= 1 {
		return fmt.Sprintf(
			"membrane hop to %s blocked by %s: %s",
			e.ToStatus, e.BlockingID, e.Reason,
		)
	}
	cluster := strings.Join(e.ClusterIDs, ", ")
	return fmt.Sprintf(
		"membrane hop to %s blocked by %s: %s; whole tree frozen until the impediment is resolved (%s)",
		e.ToStatus, e.BlockingID, e.Reason, cluster,
	)
}

// TransitionAllowed reports whether lifecycle declares an edge from→to (including '*' from).
// Unknown `from` values (not named in the kind's statuses) may hop onto a park
// target so illegally persisted statuses can re-enter the state machine.
// illegal status repair via park.
func TransitionAllowed(lifecycle *objects.Lifecycle, from, to string) bool {
	if lifecycle == nil {
		return false
	}
	from = strings.ToLower(strings.TrimSpace(from))
	to = strings.ToLower(strings.TrimSpace(to))
	for _, tr := range lifecycle.Transitions {
		f := strings.ToLower(strings.TrimSpace(tr.From))
		t := strings.ToLower(strings.TrimSpace(tr.To))
		if t != to {
			continue
		}
		if f == from || f == "*" {
			return true
		}
	}
	if !lifecycleNamesStatus(lifecycle, from) && isRepairParkTarget(lifecycle, to) {
		return true
	}
	return false
}

func lifecycleNamesStatus(lifecycle *objects.Lifecycle, status string) bool {
	if lifecycle == nil || status == emptyValue {
		return false
	}
	for _, s := range lifecycle.Statuses {
		if strings.EqualFold(strings.TrimSpace(s.Value), status) {
			return true
		}
	}
	return false
}

func isRepairParkTarget(lifecycle *objects.Lifecycle, to string) bool {
	return objects.IsRepairParkStatus(to) && lifecycleNamesStatus(lifecycle, to)
}

type pendingMembraneID struct {
	id       string
	required bool
}

type membraneHopPlanner struct {
	ctx              context.Context
	secCtx           *pkgctx.SecurityContext
	reader           ObjectReadUpdater
	lifecycles       LifecycleLookup
	dependents       func(string) []string
	toStatus         string
	seedIDs          []string
	seedSet          map[string]bool
	archiveCoSeeds   map[string]bool
	loaded           map[string]map[string]any
	eligible         map[string]bool
	seen             map[string]bool
	requiredSeen     map[string]bool
	queue            []pendingMembraneID
	lineageParentIDs map[string]bool
	boundaries       map[string]MembraneBoundary
	readFailures     map[string]error
	policy           objects.ShockwavePolicy
	seedKind         string
	// Kept across walk passes.
	excluded  map[string]MembraneBoundary
	readCache map[string]map[string]any
	depCache  map[string][]string
}

func newMembraneHopPlanner(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	reader ObjectReadUpdater,
	lifecycles LifecycleLookup,
	dependents func(string) []string,
	seedIDs []string,
	toStatus string,
) *membraneHopPlanner {
	p := &membraneHopPlanner{
		ctx:        ctx,
		secCtx:     secCtx,
		reader:     reader,
		lifecycles: lifecycles,
		dependents: dependents,
		toStatus:   toStatus,
		seedIDs:    seedIDs,
		excluded:   make(map[string]MembraneBoundary),
		readCache:  make(map[string]map[string]any, len(seedIDs)),
		depCache:   make(map[string][]string, len(seedIDs)),
	}
	p.resetWalk()
	return p
}

// resetWalk clears per-pass walk state and re-enqueues the original seeds.
func (p *membraneHopPlanner) resetWalk() {
	n := len(p.seedIDs)
	p.seedSet = make(map[string]bool, n)
	p.archiveCoSeeds = make(map[string]bool)
	p.loaded = make(map[string]map[string]any, n)
	p.eligible = make(map[string]bool, n)
	p.seen = make(map[string]bool, n)
	p.requiredSeen = make(map[string]bool, n)
	p.queue = make([]pendingMembraneID, 0, n)
	p.lineageParentIDs = make(map[string]bool)
	p.boundaries = make(map[string]MembraneBoundary)
	p.readFailures = make(map[string]error)
	p.policy = objects.ShockwavePolicy{}
	p.seedKind = emptyValue
	for _, id := range p.seedIDs {
		p.seedSet[strings.TrimSpace(id)] = true
		p.enqueue(id, true)
	}
}

func (p *membraneHopPlanner) enqueue(id string, required bool) {
	id = strings.TrimSpace(id)
	if id == emptyValue {
		return
	}
	if p.seen[id] {
		if required && !p.requiredSeen[id] {
			p.requiredSeen[id] = true
			p.queue = append(p.queue, pendingMembraneID{id: id, required: true})
		}
		return
	}
	p.seen[id] = true
	p.requiredSeen[id] = required
	p.queue = append(p.queue, pendingMembraneID{id: id, required: required})
}

func (p *membraneHopPlanner) blocked(id, reason string) error {
	cluster := make([]string, 0, len(p.loaded))
	for existing := range p.loaded {
		cluster = append(cluster, existing)
	}
	if id != emptyValue && !slices.Contains(cluster, id) {
		cluster = append(cluster, id)
	}
	slices.Sort(cluster)
	return &MembraneHopBlockedError{
		BlockingID: id,
		Reason:     reason,
		ClusterIDs: cluster,
		ToStatus:   p.toStatus,
	}
}

// maybeCoSeedCompleteArchivePlan co-seeds complete parent priority plans referenced
// by BLIs pulled in via a shared REQ/CRIT cluster during an archive walk so
// rejectArchivedBacklogUnderLivePlan does not freeze a complete<->complete deadlock.
func (p *membraneHopPlanner) maybeCoSeedCompleteArchivePlan(kind string, obj map[string]any) {
	if !strings.EqualFold(p.toStatus, objects.ObjectStatusArchived) ||
		!strings.EqualFold(kind, objects.KindBacklogItem) {
		return
	}
	planRef := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyPriorityPlanRef))
	if planRef == emptyValue {
		return
	}
	planObj := p.loaded[planRef]
	if planObj == nil && p.reader != nil {
		if got, err := p.read(planRef); err == nil && got != nil {
			planObj = got
			p.loaded[planRef] = got
		}
	}
	if planObj == nil {
		return
	}
	planSt, _ := planObj[objects.FieldKeyStatus].(string)
	planSt = strings.ToLower(strings.TrimSpace(planSt))
	if planSt == objects.ObjectStatusComplete || planSt == objects.ObjectStatusCompleted {
		p.archiveCoSeeds[planRef] = true
		p.seedSet[planRef] = true
		p.enqueue(planRef, true)
	}
}

func (p *membraneHopPlanner) walkCluster() error {
	for i := 0; i < len(p.queue); i++ {
		item := p.queue[i]
		if _, already := p.loaded[item.id]; already {
			continue
		}
		if b, shared := p.excluded[item.id]; shared && !p.seedSet[item.id] {
			p.noteBoundary(b)
			continue
		}
		obj, err := p.read(item.id)
		if err != nil || obj == nil {
			// Deferred: a later pass may exclude the path that reached this ref.
			if item.required {
				p.readFailures[item.id] = err
			}
			continue
		}
		if p.stopAtBoundary(item.id, obj) {
			continue
		}
		p.loaded[item.id] = obj
		kind := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyKind))
		from := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))

		if p.seedSet[item.id] {
			lc, lifeErr := p.lifecycles.LoadLifecycle(kind)
			if lifeErr != nil || lc == nil {
				return p.blocked(item.id, fmt.Sprintf("no lifecycle for kind %q: %v", kind, lifeErr))
			}
			next := ResolveShockwavePolicy(lc, from, p.toStatus)
			if p.policy.Mode != emptyValue && next.Mode != emptyValue && !strings.EqualFold(p.policy.Mode, next.Mode) {
				return p.blocked(item.id, fmt.Sprintf("mixed shockwave modes in one hop (%s vs %s)", p.policy.Mode, next.Mode))
			}
			p.policy = objects.MergeShockwavePolicy(p.policy, next)
			if p.seedKind == emptyValue {
				p.seedKind = kind
			}
		}
		if p.policy.Mode == emptyValue {
			p.policy = ResolveShockwavePolicy(nil, from, p.toStatus)
		}
		// Only members are traversed; a non-member is a boundary, not a bridge.
		if p.bounded() && !includeAsMember(item.id, kind, p.seedSet, p.seedKind, p.effectivePolicy()) {
			continue
		}
		p.eligible[item.id] = true

		p.maybeCoSeedCompleteArchivePlan(kind, obj)
		noteLineageParents(obj, p.policy, p.lineageParentIDs, p.seedSet)
		expandShockwave(item.id, kind, obj, p.policy, p.seedSet[item.id], p.dependentsOf, p.enqueue)
	}

	p.policy = objects.FillShockwavePolicyDefaults(p.policy)
	if p.policy.Mode == emptyValue || p.policy.Mode == objects.ShockwaveModeNone {
		p.policy.Mode = objects.ShockwaveModeCluster
		p.policy = objects.FillShockwavePolicyDefaults(p.policy)
	}
	return nil
}

func (p *membraneHopPlanner) buildMembers(fallbackSeedID string) ([]MembraneMember, error) {
	ids := make([]string, 0, len(p.loaded))
	for id := range p.loaded {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	members := make([]MembraneMember, 0, len(ids))
	for _, id := range ids {
		obj := p.loaded[id]
		kind, _ := obj[objects.FieldKeyKind].(string)
		kind = strings.TrimSpace(kind)
		if p.archiveCoSeeds[id] {
			p.seedSet[id] = true
		}
		walkedAsMember := !p.bounded() || p.seedSet[id] || p.eligible[id]
		if !walkedAsMember || !includeAsMember(id, kind, p.seedSet, p.seedKind, p.policy) {
			if !p.seedSet[id] && (p.policy.IsLineageKind(kind) || p.policy.Mode == objects.ShockwaveModeShared) {
				p.lineageParentIDs[id] = true
			}
			continue
		}
		from, _ := obj[objects.FieldKeyStatus].(string)
		from = strings.ToLower(strings.TrimSpace(from))
		member := MembraneMember{ID: id, Kind: kind, From: from, To: p.toStatus}
		if from == p.toStatus {
			member.Skip = true
			members = append(members, member)
			continue
		}
		lc, lifeErr := p.lifecycles.LoadLifecycle(kind)
		if lifeErr != nil || lc == nil {
			return nil, p.blocked(id, fmt.Sprintf("no lifecycle for kind %q: %v", kind, lifeErr))
		}
		if !TransitionAllowed(lc, from, p.toStatus) {
			return nil, p.blocked(id, fmt.Sprintf("no lifecycle edge from %q to %q", from, p.toStatus))
		}
		member.ClearFields = objects.TransitionClearFields(lc, from, p.toStatus)
		if kind == objects.KindPriorityPlan && (p.toStatus == objects.ObjectStatusArchived || p.toStatus == objects.ObjectStatusCancelled) {
			if !slices.Contains(member.ClearFields, objects.FieldKeyActiveOrder) {
				member.ClearFields = append(member.ClearFields, objects.FieldKeyActiveOrder)
			}
			delete(obj, objects.FieldKeyActiveOrder)
		}
		members = append(members, member)
	}
	if len(members) == 0 {
		return nil, p.blocked(fallbackSeedID, "shockwave set contained no hoppable objects")
	}
	slices.SortFunc(members, compareMembraneMembers)
	return members, nil
}

func (p *membraneHopPlanner) buildLineageParentRollups() []LineageParentRollup {
	parents := make([]LineageParentRollup, 0, len(p.lineageParentIDs))
	for id := range p.lineageParentIDs {
		if p.seedSet[id] {
			continue
		}
		parents = append(parents, buildLineageRollup(p.ctx, p.secCtx, p.reader, p.dependents, p.loaded, id, p.toStatus))
	}
	slices.SortFunc(parents, func(a, b LineageParentRollup) int { return strings.Compare(a.ID, b.ID) })
	return parents
}

// PlanStageMembraneHop walks the shockwave set declared on the seed's lifecycle
// membrane. Cluster mode stops at lineage trunks (child→parent). Prune mode
// cascades reverse dependents (branch cut) and does not walk parent pointers.
// Outside shared mode the walk only traverses members: shared hub kinds
// (goal, milestone, epic, workstream, roadmap, persona, policy, ...) and story
// objects still referenced by a live owner outside the hop are boundaries,
// reported on MembraneHopPlan.Boundaries.
func PlanStageMembraneHop(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	reader ObjectReadUpdater,
	lifecycles LifecycleLookup,
	dependents func(string) []string,
	seedIDs []string,
	toStatus string,
) (*MembraneHopPlan, error) {
	toStatus = strings.ToLower(strings.TrimSpace(toStatus))
	if reader == nil || lifecycles == nil {
		return nil, errfmt.Errorf("stage membrane hop requires storage and lifecycle loader")
	}
	if toStatus == emptyValue {
		return nil, errfmt.Errorf("stage membrane hop requires a target status")
	}
	if len(seedIDs) == 0 {
		return nil, errfmt.Errorf("stage membrane hop requires at least one seed id")
	}
	if dependents == nil {
		dependents = func(string) []string { return nil }
	}

	planner := newMembraneHopPlanner(ctx, secCtx, reader, lifecycles, dependents, seedIDs, toStatus)
	if err := planner.walkBounded(); err != nil {
		return nil, err
	}
	members, err := planner.buildMembers(seedIDs[0])
	if err != nil {
		return nil, err
	}
	if err := rejectSharedLaneIfLive(ctx, secCtx, reader, dependents, planner.loaded, planner.seedSet, planner.policy, toStatus, planner.blocked); err != nil {
		return nil, err
	}
	if err := rejectArchivedBacklogUnderLivePlan(ctx, secCtx, reader, planner.loaded, members, toStatus, planner.blocked); err != nil {
		return nil, err
	}
	return &MembraneHopPlan{
		To:             toStatus,
		Policy:         planner.policy,
		Members:        members,
		LineageParents: planner.buildLineageParentRollups(),
		Boundaries:     planner.sortedBoundaries(),
	}, nil
}

func includeAsMember(id, kind string, seedSet map[string]bool, seedKind string, p objects.ShockwavePolicy) bool {
	if seedSet[id] {
		return true
	}
	switch p.Mode {
	case objects.ShockwaveModePrune:
		return pruneAcceptsKind(seedKind, kind, p)
	case objects.ShockwaveModeShared:
		return p.IsExclusiveKind(kind)
	case objects.ShockwaveModeNone:
		return false
	default:
		if p.IsLineageKind(kind) {
			return false
		}
		return p.IsClusterKind(kind)
	}
}

func noteLineageParents(obj map[string]any, p objects.ShockwavePolicy, dest map[string]bool, seedSet map[string]bool) {
	kind, _ := obj[objects.FieldKeyKind].(string)
	for field, val := range obj {
		if !strings.HasSuffix(field, "_ref") && !strings.HasSuffix(field, "_refs") {
			continue
		}
		if !p.ShouldNoteLineage(kind, field) {
			continue
		}
		for _, refID := range StringRefsFromAny(val) {
			if refID == emptyValue || seedSet[refID] {
				continue
			}
			dest[refID] = true
		}
	}
}

func expandShockwave(
	id, kind string,
	obj map[string]any,
	p objects.ShockwavePolicy,
	isSeed bool,
	dependents func(string) []string,
	enqueue func(string, bool),
) {
	switch p.Mode {
	case objects.ShockwaveModeNone:
		return
	case objects.ShockwaveModeShared:
		if isSeed {
			for _, depID := range dependents(id) {
				enqueue(depID, false)
			}
		}
		return
	}
	for field, val := range obj {
		if !strings.HasSuffix(field, "_ref") && !strings.HasSuffix(field, "_refs") {
			continue
		}
		if !p.ShouldClusterHop(kind, field) {
			continue
		}
		for _, refID := range StringRefsFromAny(val) {
			enqueue(refID, true)
		}
	}
	if p.Mode == objects.ShockwaveModePrune {
		for _, depID := range dependents(id) {
			enqueue(depID, false)
		}
		return
	}
	if p.IsClusterKind(kind) || isSeed {
		for _, depID := range dependents(id) {
			enqueue(depID, false)
		}
	}
}

func rejectSharedLaneIfLive(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	reader ObjectReadUpdater,
	dependents func(string) []string,
	loaded map[string]map[string]any,
	seedSet map[string]bool,
	p objects.ShockwavePolicy,
	toStatus string,
	blocked func(id, reason string) error,
) error {
	if p.Mode != objects.ShockwaveModeShared || p.Fail != objects.ShockwaveFailClosed {
		return nil
	}
	if dependents == nil {
		return nil
	}
	for seedID := range seedSet {
		for _, depID := range dependents(seedID) {
			obj := loaded[depID]
			if obj == nil && reader != nil {
				got, err := reader.Read(ctx, secCtx, depID)
				if err != nil {
					// The policy says fail closed, so a dependent we cannot read has to
					// refuse the hop. Swallowing the error here read as "not live" and
					// admitted the hop on the strength of evidence we never obtained.
					return blocked(seedID, fmt.Sprintf("cannot verify shared-lane dependent %s: %v", depID, err))
				}
				obj = got
				loaded[depID] = got
			}
			if obj == nil {
				return blocked(seedID, fmt.Sprintf("cannot verify shared-lane dependent %s: no reader available", depID))
			}
			kind, _ := obj[objects.FieldKeyKind].(string)
			if p.IsExclusiveKind(kind) {
				continue
			}
			if !p.IsLineageKind(kind) {
				continue
			}
			st, _ := obj[objects.FieldKeyStatus].(string)
			st = strings.ToLower(strings.TrimSpace(st))
			if st == emptyValue {
				// A lineage dependent with no status is unclassifiable, not dormant.
				return blocked(seedID, fmt.Sprintf("shared-lane dependent %s has no status, so its liveness cannot be established", depID))
			}
			if st == toStatus || st == objects.ObjectStatusArchived {
				continue
			}
			if st == objects.ObjectStatusComplete || st == objects.ObjectStatusCompleted || st == objects.ObjectStatusCancelled {
				continue
			}
			return blocked(seedID, fmt.Sprintf("live %s %s still references this shared object; rehome or park sibling plans/views first", strings.TrimSpace(kind), depID))
		}
	}
	return nil
}

// rejectArchivedBacklogUnderLivePlan enforces
// state ceiling: a backlog_item may hop to archived only if its priority_plan
// is already archived or is a member of this same archive hop. Goal/milestone
// lineage trunks still do not hop; the execution container is not a silent
// exception.
func rejectArchivedBacklogUnderLivePlan(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	reader ObjectReadUpdater,
	loaded map[string]map[string]any,
	members []MembraneMember,
	toStatus string,
	blocked func(id, reason string) error,
) error {
	if !strings.EqualFold(strings.TrimSpace(toStatus), objects.ObjectStatusArchived) {
		return nil
	}
	hopping := make(map[string]bool, len(members))
	for _, m := range members {
		hopping[m.ID] = true
	}
	for _, m := range members {
		if m.Skip || !strings.EqualFold(m.Kind, objects.KindBacklogItem) {
			continue
		}
		obj := loaded[m.ID]
		if obj == nil && reader != nil {
			got, err := reader.Read(ctx, secCtx, m.ID)
			if err != nil {
				return blocked(m.ID, fmt.Sprintf("cannot load backlog_item %s for archive hop: %v", m.ID, err))
			}
			obj = got
			if loaded != nil {
				loaded[m.ID] = got
			}
		}
		if obj == nil {
			return blocked(m.ID, fmt.Sprintf("cannot load backlog_item %s for archive hop: not loaded", m.ID))
		}
		planRef := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyPriorityPlanRef))
		if planRef == emptyValue {
			continue
		}
		if hopping[planRef] {
			continue
		}
		plan := loaded[planRef]
		if plan == nil && reader != nil {
			got, err := reader.Read(ctx, secCtx, planRef)
			if err != nil {
				return blocked(m.ID, fmt.Sprintf("cannot verify priority_plan %s for archive hop: %v", planRef, err))
			}
			plan = got
			if loaded != nil {
				loaded[planRef] = got
			}
		}
		if plan == nil {
			return blocked(m.ID, fmt.Sprintf("cannot verify priority_plan %s for archive hop: not loaded", planRef))
		}
		st, _ := plan[objects.FieldKeyStatus].(string)
		st = strings.ToLower(strings.TrimSpace(st))
		if st == objects.ObjectStatusArchived {
			continue
		}
		if st == emptyValue {
			return blocked(m.ID, fmt.Sprintf("priority_plan %s has no status, so archive occupancy cannot be established", planRef))
		}
		return blocked(m.ID, fmt.Sprintf("backlog_item cannot archive while priority_plan %s is %s; promote the plan to archived (children ride the prune shockwave) or restore the item to complete", planRef, st))
	}
	return nil
}

func buildLineageRollup(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	reader ObjectReadUpdater,
	dependents func(string) []string,
	loaded map[string]map[string]any,
	parentID string,
	archivedStatus string,
) LineageParentRollup {
	rollup := LineageParentRollup{ID: parentID, DependentsByStatus: map[string]int{}}
	parent := loaded[parentID]
	if parent == nil && reader != nil {
		if obj, err := reader.Read(ctx, secCtx, parentID); err == nil {
			parent = obj
			loaded[parentID] = obj
		}
	}
	if parent != nil {
		rollup.Kind, _ = parent[objects.FieldKeyKind].(string)
		st, _ := parent[objects.FieldKeyStatus].(string)
		rollup.Status = strings.ToLower(strings.TrimSpace(st))
	}
	if dependents == nil {
		return rollup
	}
	for _, depID := range dependents(parentID) {
		st := ""
		if obj := loaded[depID]; obj != nil {
			st, _ = obj[objects.FieldKeyStatus].(string)
		} else if reader != nil {
			if obj, err := reader.Read(ctx, secCtx, depID); err == nil && obj != nil {
				st, _ = obj[objects.FieldKeyStatus].(string)
			}
		}
		st = strings.ToLower(strings.TrimSpace(st))
		if st == emptyValue {
			continue
		}
		rollup.DependentsByStatus[st]++
		if st == archivedStatus || st == objects.ObjectStatusArchived {
			rollup.ArchivedDependents++
		} else {
			rollup.LiveDependents++
		}
	}
	return rollup
}

func compareMembraneMembers(a, b MembraneMember) int {
	if c := membraneApplyRank(a.Kind) - membraneApplyRank(b.Kind); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

func membraneApplyRank(kind string) int {
	switch kind {
	case kindVision, kindWorkstream, kindRoadmap, kindStrategicPlan:
		return 0
	case kindMission:
		return 1
	case kindGoal:
		return 2
	case kindMilestone:
		return 3
	case kindPriorityPlan:
		return 4
	case kindCriteria:
		return 5
	case kindBacklogItem:
		return 6
	case kindRequirement:
		return 7
	default:
		return 8
	}
}

// ApplyStageMembraneHop writes status for every non-skip member, then refreshes
// lineage parent rollups (parent status unchanged — the counts are the observable).
func ApplyStageMembraneHop(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	writer ObjectReadUpdater,
	dependents func(string) []string,
	plan *MembraneHopPlan,
) error {
	if writer == nil || plan == nil {
		return errfmt.Errorf("stage membrane apply requires storage and a plan")
	}
	logger := logging.NewEventLogger(ctx)
	for _, m := range plan.Members {
		if m.Skip {
			continue
		}
		process.TouchMeaningfulActivity()
		updates := map[string]any{
			objects.FieldKeyStatus: plan.To,
		}
		for _, field := range m.ClearFields {
			updates[field] = storage.FieldUnset
		}
		if m.Kind == objects.KindPriorityPlan && (plan.To == objects.ObjectStatusArchived || plan.To == objects.ObjectStatusCancelled) {
			updates[objects.FieldKeyActiveOrder] = storage.FieldUnset
		}
		if err := writer.Update(ctx, secCtx, m.ID, updates); err != nil {
			cluster := make([]string, 0, len(plan.Members))
			for _, x := range plan.Members {
				cluster = append(cluster, x.ID)
			}
			logging.FluentEvent(logger).Warn("stage membrane hop apply failed; tree may be partial").
				ObjectID(m.ID).
				Kind(m.Kind).
				String("to_status", plan.To).
				WithError(err).
				Log()
			return &MembraneHopBlockedError{
				BlockingID: m.ID,
				Reason:     err.Error(),
				ClusterIDs: cluster,
				ToStatus:   plan.To,
			}
		}
	}
	applied := plan.AppliedMembers()
	if len(applied) > 1 || plan.To == objects.ObjectStatusArchived {
		cascaded := len(applied) - 1
		if cascaded < 0 {
			cascaded = 0
		}
		logging.FluentEvent(logger).Info("stage membrane hop applied").
			Int("applied_members", len(applied)).
			Int("cascaded_descendants", cascaded).
			String("to_status", plan.To).
			String("shockwave_mode", plan.Policy.Mode).
			String("blast_radius", plan.FormatBlastRadiusSummary()).
			Log()
	}
	if len(plan.LineageParents) == 0 {
		return nil
	}
	loaded := map[string]map[string]any{}
	refreshed := make([]LineageParentRollup, 0, len(plan.LineageParents))
	for _, parent := range plan.LineageParents {
		refreshed = append(refreshed, buildLineageRollup(ctx, secCtx, writer, dependents, loaded, parent.ID, plan.To))
	}
	plan.LineageParents = refreshed
	logging.FluentEvent(logger).Info("stage membrane hop left lineage trunks").
		Int("lineage_parents", len(plan.LineageParents)).
		String("to_status", plan.To).
		String("shockwave_mode", plan.Policy.Mode).
		Log()
	return nil
}

// ClusterIDs returns member ids in plan order.
func (p *MembraneHopPlan) ClusterIDs() []string {
	if p == nil {
		return nil
	}
	ids := make([]string, 0, len(p.Members))
	for _, m := range p.Members {
		ids = append(ids, m.ID)
	}
	return ids
}

// AppliedMembers are members that will (or did) change status.
func (p *MembraneHopPlan) AppliedMembers() []MembraneMember {
	if p == nil {
		return nil
	}
	out := make([]MembraneMember, 0, len(p.Members))
	for _, m := range p.Members {
		if !m.Skip {
			out = append(out, m)
		}
	}
	return out
}

// FormatBlastRadiusSummary returns a deterministic per-kind count summary of applied members
// (e.g. "1 goal, 2 priority_plan, 8 requirement, 8 backlog_item, 14 criteria").
func (p *MembraneHopPlan) FormatBlastRadiusSummary() string {
	applied := p.AppliedMembers()
	if len(applied) == 0 {
		return "0 objects"
	}
	counts := make(map[string]int, len(applied))
	kinds := make([]string, 0, len(applied))
	for _, m := range applied {
		k := m.Kind
		if k == "" {
			k = "unknown"
		}
		if _, seen := counts[k]; !seen {
			kinds = append(kinds, k)
		}
		counts[k]++
	}
	slices.Sort(kinds)
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		parts = append(parts, fmt.Sprintf("%d %s", counts[k], k))
	}
	return strings.Join(parts, ", ")
}
