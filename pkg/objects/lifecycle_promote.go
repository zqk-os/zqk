package objects

import (
	"slices"
	"sort"
	"strings"
)

const demoteMaxPathHops = 8

// PromoteTransitionTargets returns one-hop status values reachable via promote
// from current. Auto-only edges (Auto && !Manual) are excluded — those are
// system/shockwave paths, not agent promote targets. Dual edges (Manual && Auto)
// are promote-reachable and may still be shockwaved (e.g. priority_plan → complete).
// Recipe to promote-enable a former auto-only edge: LIFECYCLE_STATUS_ROLES.md
// § First-class promote. TRACK
func PromoteTransitionTargets(lifecycle *Lifecycle, current string) map[string]struct{} {
	out := make(map[string]struct{})
	if lifecycle == nil || current == "" {
		return out
	}
	for _, tr := range lifecycle.Transitions {
		if tr.To == "" {
			continue
		}
		if tr.From != current && tr.From != "*" {
			continue
		}
		if tr.Auto && !tr.Manual {
			continue
		}
		out[tr.To] = struct{}{}
	}
	return out
}

// TransitionIsAutoOnly reports system-driven edges (not promote candidates).
func TransitionIsAutoOnly(tr Transition) bool {
	return tr.Auto && !tr.Manual
}

// TransitionClearFields returns lifecycle YAML side_effects.clear names for the
// first matching from→to edge. Promote must apply these on the in-memory probe
// and persist them (storage.FieldUnset) or composed_integrity rejects hops such
// as priority_plan active→complete while active_order is still set.
// TRACK: follow-up in kernel backlog
func TransitionClearFields(lifecycle *Lifecycle, from, to string) []string {
	if lifecycle == nil || from == "" || to == "" {
		return nil
	}
	for i := range lifecycle.Transitions {
		tr := &lifecycle.Transitions[i]
		if tr.To != to {
			continue
		}
		if tr.From != from && tr.From != "*" {
			continue
		}
		if TransitionIsAutoOnly(*tr) {
			continue
		}
		out := make([]string, 0, len(tr.SideEffects))
		for _, se := range tr.SideEffects {
			if se.Clear != "" {
				out = append(out, se.Clear)
			}
		}
		return out
	}
	return nil
}

type demoteCandidate struct {
	value   string
	percent float64
}

func lifecycleStatusMetaByValue(lifecycle *Lifecycle, value string) Status {
	if lifecycle == nil {
		return Status{}
	}
	for _, s := range lifecycle.Statuses {
		if s.Value == value {
			return s
		}
	}
	return Status{}
}

func sortDemoteCandidates(candidates []demoteCandidate) []string {
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].percent != candidates[j].percent {
			return candidates[i].percent > candidates[j].percent
		}
		return candidates[i].value < candidates[j].value
	})
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.value)
	}
	return out
}

// DemoteTransitionTargets returns one-hop downward progress statuses reachable from
// current, ordered nearest-predecessor first (highest percent_complete strictly below
// current). When the lifecycle declares transitions, only manual-reachable edges are
// considered; when no transitions are declared, lower-percent progress statuses are
// returned as a legacy fallback.
func DemoteTransitionTargets(lifecycle *Lifecycle, current string) []string {
	if lifecycle == nil || current == "" {
		return nil
	}
	currentPercent := LifecycleProgressPercent(current, lifecycle.PercentComplete)
	var candidates []demoteCandidate

	if len(lifecycle.Transitions) > 0 {
		neighbors := PromoteTransitionTargets(lifecycle, current)
		for cand := range neighbors {
			if strings.EqualFold(cand, current) {
				continue
			}
			if IsNonProgressLifecycleStatus(cand, lifecycleStatusMetaByValue(lifecycle, cand)) {
				continue
			}
			candPercent := LifecycleProgressPercent(cand, lifecycle.PercentComplete)
			if candPercent >= currentPercent {
				continue
			}
			candidates = append(candidates, demoteCandidate{value: cand, percent: candPercent})
		}
	} else {
		for _, st := range lifecycle.Statuses {
			if st.Value == "" || strings.EqualFold(st.Value, current) {
				continue
			}
			if IsNonProgressLifecycleStatus(st.Value, st) {
				continue
			}
			candPercent := LifecycleProgressPercent(st.Value, lifecycle.PercentComplete)
			if candPercent >= currentPercent {
				continue
			}
			candidates = append(candidates, demoteCandidate{value: st.Value, percent: candPercent})
		}
	}

	return sortDemoteCandidates(candidates)
}

// ReachableDemoteTargets returns all distinct downward progress statuses reachable
// from current via one or more valid demote hops, ordered nearest-first (BFS order).
func ReachableDemoteTargets(lifecycle *Lifecycle, current string) []string {
	if lifecycle == nil || current == "" {
		return nil
	}
	visited := map[string]bool{strings.ToLower(current): true}
	type node struct {
		status string
		depth  int
	}
	queue := []node{{status: current, depth: 0}}
	var reachable []string

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= demoteMaxPathHops {
			continue
		}
		for _, next := range DemoteTransitionTargets(lifecycle, cur.status) {
			key := strings.ToLower(next)
			if visited[key] {
				continue
			}
			visited[key] = true
			reachable = append(reachable, next)
			queue = append(queue, node{status: next, depth: cur.depth + 1})
		}
	}
	return reachable
}

// DemotePath finds the shortest valid downward transition path from current to target
// (case-insensitive). Returns the slice of target hop statuses (excluding current) and
// true when reachable, or nil and false otherwise.
//
// Explicit non-terminal halted targets (e.g. paused, blocked) are reachable when a
// manual-eligible lifecycle edge enters them from current (or a demote-reachable
// predecessor) with equal or lower progress percent (e.g. active and paused both
// reporting calculated/75%).
func DemotePath(lifecycle *Lifecycle, current, target string) ([]string, bool) {
	if lifecycle == nil || current == "" || strings.TrimSpace(target) == "" {
		return nil, false
	}
	want := strings.ToLower(strings.TrimSpace(target))
	if strings.EqualFold(current, want) {
		return nil, true
	}
	targetMeta := lifecycleStatusMetaByValueCI(lifecycle, want)
	allowHaltedEdge := targetMeta.Value != "" && !targetMeta.Terminal && !targetMeta.System && !targetMeta.Archive &&
		(targetMeta.Role == LifecycleRoleHalted || isExplicitNonProgressLifecycleStatus(targetMeta.Value))
	targetPercent := LifecycleProgressPercent(targetMeta.Value, lifecycle.PercentComplete)

	visited := map[string]bool{strings.ToLower(current): true}
	type node struct {
		status string
		path   []string
	}
	queue := []node{{status: current, path: nil}}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if len(cur.path) >= demoteMaxPathHops {
			continue
		}
		if allowHaltedEdge {
			curPercent := LifecycleProgressPercent(cur.status, lifecycle.PercentComplete)
			if targetPercent <= curPercent {
				neighbors := PromoteTransitionTargets(lifecycle, cur.status)
				if _, ok := neighbors[targetMeta.Value]; ok {
					return append(slices.Clone(cur.path), targetMeta.Value), true
				}
			}
		}
		for _, next := range DemoteTransitionTargets(lifecycle, cur.status) {
			key := strings.ToLower(next)
			if visited[key] {
				continue
			}
			visited[key] = true
			nextPath := append(slices.Clone(cur.path), next)
			if key == want {
				return nextPath, true
			}
			queue = append(queue, node{status: next, path: nextPath})
		}
	}
	return nil, false
}

func lifecycleStatusMetaByValueCI(lifecycle *Lifecycle, lowerValue string) Status {
	if lifecycle == nil {
		return Status{}
	}
	for _, s := range lifecycle.Statuses {
		if strings.EqualFold(s.Value, lowerValue) {
			return s
		}
	}
	return Status{}
}

// ValidTerminalDemoteTargets returns non-terminal, non-preliminary progress statuses
// in lifecycle that are valid recovery targets for an audited demote out of a terminal
// status (such as complete), ordered nearest-predecessor first (highest percent_complete first).
func ValidTerminalDemoteTargets(lifecycle *Lifecycle, current string) []string {
	if lifecycle == nil || current == "" {
		return nil
	}
	var candidates []demoteCandidate
	for _, st := range lifecycle.Statuses {
		if st.Value == "" || strings.EqualFold(st.Value, current) {
			continue
		}
		if st.Terminal || st.Archive || st.System || st.Origin || st.Preliminary {
			continue
		}
		if IsNonProgressLifecycleStatus(st.Value, st) {
			continue
		}
		candidates = append(candidates, demoteCandidate{
			value:   st.Value,
			percent: LifecycleProgressPercent(st.Value, lifecycle.PercentComplete),
		})
	}
	return sortDemoteCandidates(candidates)
}
