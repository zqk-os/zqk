package pipeline

import (
	"fmt"
	"sort"
	"strings"
)

// TopoStage represents a pipeline stage node with an ID and optional depends_on references.
type TopoStage struct {
	ID        string
	DependsOn []string
}

// OrderStagesByDependsOn topologically orders stages by their depends_on references
// using Kahn's algorithm while preserving declared order for independent stages.
// It fails closed on empty IDs, duplicate IDs, unknown depends_on references, or cycles.
func OrderStagesByDependsOn(stages []TopoStage) ([]TopoStage, error) {
	if len(stages) == 0 {
		return nil, nil
	}

	indexByID := make(map[string]int, len(stages))
	for i, st := range stages {
		id := strings.TrimSpace(st.ID)
		if id == "" {
			return nil, fmt.Errorf("pipeline stage at index %d has empty id", i)
		}
		if _, exists := indexByID[id]; exists {
			return nil, fmt.Errorf("duplicate pipeline stage id %q", id)
		}
		indexByID[id] = i
	}

	inDegree := make([]int, len(stages))
	dependents := make([][]int, len(stages))
	for i, st := range stages {
		seenDep := make(map[string]struct{}, len(st.DependsOn))
		for _, rawDep := range st.DependsOn {
			dep := strings.TrimSpace(rawDep)
			if dep == "" {
				continue
			}
			if dep == strings.TrimSpace(st.ID) {
				return nil, fmt.Errorf("pipeline stage %q has dependency cycle on itself", strings.TrimSpace(st.ID))
			}
			depIdx, ok := indexByID[dep]
			if !ok {
				return nil, fmt.Errorf("pipeline stage %q has unknown depends_on reference %q", strings.TrimSpace(st.ID), dep)
			}
			if _, dup := seenDep[dep]; dup {
				continue
			}
			seenDep[dep] = struct{}{}
			inDegree[i]++
			dependents[depIdx] = append(dependents[depIdx], i)
		}
	}

	// Maintain ready indices sorted by original declaration index for deterministic ordering.
	ready := make([]int, 0, len(stages))
	for i, deg := range inDegree {
		if deg == 0 {
			ready = append(ready, i)
		}
	}

	ordered := make([]TopoStage, 0, len(stages))
	visited := make([]bool, len(stages))
	for len(ready) > 0 {
		cur := ready[0]
		ready = ready[1:]
		visited[cur] = true
		ordered = append(ordered, stages[cur])

		for _, next := range dependents[cur] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
			}
		}
		sort.Ints(ready)
	}

	if len(ordered) != len(stages) {
		var cycleIDs []string
		for i, st := range stages {
			if !visited[i] {
				cycleIDs = append(cycleIDs, strings.TrimSpace(st.ID))
			}
		}
		return nil, fmt.Errorf("dependency cycle detected among pipeline stages: %s", strings.Join(cycleIDs, ", "))
	}

	return ordered, nil
}
