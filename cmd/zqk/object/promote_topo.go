package object

import (
	"context"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	promoteFlagCascade = "cascade"
	promoteFlagFamily  = "family"
	promoteFlagIDs     = "ids"
	promoteFieldDeps   = "dependencies"
	promoteRefSuffix   = "_ref"
	promoteRefsSuffix  = "_refs"
)

// promoteDepGraph holds the reference graph used for topological membrane sorting.
type promoteDepGraph struct {
	ids        []string
	origIndex  map[string]int
	kindsMap   map[string]string
	inDegree   map[string]int
	dependents map[string][]string
}

// isCascadeEnabled returns true if --cascade or --family is set.
func isCascadeEnabled(cmd *cobra.Command) bool {
	if cmd == nil || cmd.Flags() == nil {
		return false
	}
	cascade, err := cmd.Flags().GetBool(promoteFlagCascade)
	if err != nil {
		cascade = false
	}
	family, err := cmd.Flags().GetBool(promoteFlagFamily)
	if err != nil {
		family = false
	}
	return cascade || family
}

// extractObjectReferenceIDs extracts all referenced object IDs from reference fields.
func extractObjectReferenceIDs(obj map[string]any) []string {
	if obj == nil {
		return nil
	}
	var refs []string
	seen := make(map[string]bool)
	for k, v := range obj {
		if !strings.HasSuffix(k, promoteRefSuffix) && !strings.HasSuffix(k, promoteRefsSuffix) && k != promoteFieldDeps {
			continue
		}
		if k == objects.FieldKeyCreatedBy || k == objects.FieldKeyUpdatedBy || k == objects.FieldKeyAccountID || k == objects.FieldKeyCommitHashes || objects.IsLeftoverNonKernelRefField(k) {
			continue
		}
		for _, refID := range storage.ExtractReferenceIDs(v) {
			refID = strings.TrimSpace(refID)
			if refID != "" && !seen[refID] {
				seen[refID] = true
				refs = append(refs, refID)
			}
		}
	}
	return refs
}

// isDraftPlaneObject checks whether an object ID belongs to the draft plane.
func isDraftPlaneObject(ctx context.Context, secCtx *pkgctx.SecurityContext, proc *cli.Processor, id string) bool {
	if id == "" || proc == nil {
		return false
	}
	root := proc.ProjectRoot()
	if storage.IsDraftPlaneOnly(root, "", id) {
		return true
	}
	obj, err := proc.Storage().Read(ctx, secCtx, id)
	if err == nil && obj != nil {
		kind := koi.Kind(obj)
		status := koi.Status(obj)
		checker := objects.GetGlobalStatusChecker()
		if checker != nil && status != "" && checker.IsPreliminary(kind, status) {
			return true
		}
		if storage.IsDraftPlaneOnly(root, kind, id) || storage.ObjectDraftPlaneExists(root, kind, id) {
			return true
		}
	}
	return false
}

// expandCascadeDraftDependencies recursively discovers child draft objects referenced
// by seedIDs (e.g. criteria_refs, requirement_refs, test_case_refs) so that --cascade
// or --family can promote the whole connected draft family.
func expandCascadeDraftDependencies(ctx context.Context, secCtx *pkgctx.SecurityContext, proc *cli.Processor, seedIDs []string) ([]string, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	seen := make(map[string]bool, len(seedIDs))
	var queue []string
	var result []string

	for _, rawID := range seedIDs {
		id := resolvePromoteID(ctx, proc, rawID)
		if !seen[id] {
			seen[id] = true
			result = append(result, id)
			queue = append(queue, id)
		}
	}

	for len(queue) > 0 {
		currID := queue[0]
		queue = queue[1:]

		obj, err := proc.Storage().Read(ctx, secCtx, currID)
		if err != nil || obj == nil {
			continue
		}

		for _, refID := range extractObjectReferenceIDs(obj) {
			refID = resolvePromoteID(ctx, proc, refID)
			if seen[refID] {
				continue
			}
			if isDraftPlaneObject(ctx, secCtx, proc, refID) {
				seen[refID] = true
				result = append(result, refID)
				queue = append(queue, refID)
			}
		}
	}

	return result, nil
}

// kindPromotionRank orders objects ontologically so that core specifications
// (Criteria, TestCases, Requirements) precede execution contracts (Epics, PriorityPlans, BacklogItems).
func kindPromotionRank(kind string) int {
	switch kind {
	case objects.KindCriteria:
		return 10
	case objects.KindTestCase:
		return 15
	case objects.KindRequirement:
		return 20
	case objects.KindPolicy:
		return 25
	case objects.KindGoal:
		return 30
	case objects.KindMilestone:
		return 35
	case objects.KindWorkstream:
		return 38
	case objects.KindEpic:
		return 40
	case objects.KindPriorityPlan:
		return 50
	case objects.KindBacklogItem:
		return 60
	case objects.KindAgentTask:
		return 70
	case objects.KindTechnicalDebt:
		return 80
	default:
		return 100
	}
}

func resolvePromoteID(ctx context.Context, proc *cli.Processor, rawID string) string {
	if proc == nil {
		return rawID
	}
	resolved, err := proc.ResolveSemanticArgument(ctx, "", rawID)
	if err != nil || resolved == "" {
		return rawID
	}
	return resolved
}

func dedupeResolvePromoteIDs(ctx context.Context, proc *cli.Processor, rawIDs []string) ([]string, map[string]int) {
	ids := make([]string, 0, len(rawIDs))
	seen := make(map[string]bool, len(rawIDs))
	origIndex := make(map[string]int, len(rawIDs))
	for _, rawID := range rawIDs {
		resolved := resolvePromoteID(ctx, proc, rawID)
		if !seen[resolved] {
			seen[resolved] = true
			origIndex[resolved] = len(ids)
			ids = append(ids, resolved)
		}
	}
	return ids, origIndex
}

func buildPromoteDependencyGraph(ctx context.Context, secCtx *pkgctx.SecurityContext, proc *cli.Processor, ids []string, origIndex map[string]int) *promoteDepGraph {
	idSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		idSet[id] = true
	}

	g := &promoteDepGraph{
		ids:        ids,
		origIndex:  origIndex,
		kindsMap:   make(map[string]string, len(ids)),
		inDegree:   make(map[string]int, len(ids)),
		dependents: make(map[string][]string, len(ids)),
	}
	objectsMap := make(map[string]map[string]any, len(ids))
	dependencies := make(map[string]map[string]bool, len(ids))

	for _, id := range ids {
		g.inDegree[id] = 0
		dependencies[id] = make(map[string]bool)
		obj, err := proc.Storage().Read(ctx, secCtx, id)
		if err == nil && obj != nil {
			objectsMap[id] = obj
			g.kindsMap[id] = koi.Kind(obj)
		}
	}

	for _, id := range ids {
		obj := objectsMap[id]
		if obj == nil {
			continue
		}
		for _, refID := range extractObjectReferenceIDs(obj) {
			refID = resolvePromoteID(ctx, proc, refID)
			if refID == id || !idSet[refID] || dependencies[id][refID] {
				continue
			}
			dependencies[id][refID] = true
			g.inDegree[id]++
			g.dependents[refID] = append(g.dependents[refID], id)
		}
	}
	return g
}

func (g *promoteDepGraph) sortByRank(items []string, breakTiesByInDegree bool) {
	sort.SliceStable(items, func(i, j int) bool {
		idA, idB := items[i], items[j]
		rankA := kindPromotionRank(g.kindsMap[idA])
		rankB := kindPromotionRank(g.kindsMap[idB])
		if rankA != rankB {
			return rankA < rankB
		}
		if breakTiesByInDegree && g.inDegree[idA] != g.inDegree[idB] {
			return g.inDegree[idA] < g.inDegree[idB]
		}
		return g.origIndex[idA] < g.origIndex[idB]
	})
}

func (g *promoteDepGraph) drainQueue(queue []string, visited map[string]bool, sorted *[]string) {
	g.sortByRank(queue, false)
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		if visited[curr] {
			continue
		}
		visited[curr] = true
		*sorted = append(*sorted, curr)

		for _, dep := range g.dependents[curr] {
			g.inDegree[dep]--
			if g.inDegree[dep] == 0 && !visited[dep] {
				queue = append(queue, dep)
			}
		}
		g.sortByRank(queue, false)
	}
}

func (g *promoteDepGraph) breakCycles(visited map[string]bool, sorted *[]string) []string {
	var cyclesBroken []string
	for len(*sorted) < len(g.ids) {
		var remaining []string
		for _, id := range g.ids {
			if !visited[id] {
				remaining = append(remaining, id)
			}
		}
		if len(remaining) == 0 {
			break
		}
		g.sortByRank(remaining, true)

		best := remaining[0]
		cyclesBroken = append(cyclesBroken, best)
		visited[best] = true
		*sorted = append(*sorted, best)

		var queue []string
		for _, dep := range g.dependents[best] {
			g.inDegree[dep]--
			if g.inDegree[dep] == 0 && !visited[dep] {
				queue = append(queue, dep)
			}
		}
		g.drainQueue(queue, visited, sorted)
	}
	return cyclesBroken
}

// sortObjectIDsForMembranePromotionWithDiagnostics sorts IDs topologically based on object reference
// fields and returns any cycle-break anchor IDs encountered during sorting.
func sortObjectIDsForMembranePromotionWithDiagnostics(ctx context.Context, secCtx *pkgctx.SecurityContext, proc *cli.Processor, rawIDs []string) ([]string, []string, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if len(rawIDs) <= 1 {
		return rawIDs, nil, nil
	}

	ids, origIndex := dedupeResolvePromoteIDs(ctx, proc, rawIDs)
	if len(ids) <= 1 {
		return ids, nil, nil
	}

	g := buildPromoteDependencyGraph(ctx, secCtx, proc, ids, origIndex)
	queue := make([]string, 0, len(ids))
	for _, id := range ids {
		if g.inDegree[id] == 0 {
			queue = append(queue, id)
		}
	}

	sorted := make([]string, 0, len(ids))
	visited := make(map[string]bool, len(ids))
	g.drainQueue(queue, visited, &sorted)

	var cyclesBroken []string
	if len(sorted) < len(ids) {
		if proc != nil && proc.Logger() != nil {
			logging.FluentEvent(proc.Logger()).Warn("cyclical dependency detected during membrane promotion; breaking cycles gracefully").Log()
		}
		cyclesBroken = g.breakCycles(visited, &sorted)
	}

	return sorted, cyclesBroken, nil
}

// sortObjectIDsForMembranePromotion sorts IDs topologically based on object reference fields.
// If Object A references Object B in draft plane, Object B must be promoted before Object A
// across the membrane to avoid "cross-plane reference prohibited" validation errors.
// Cycles are handled gracefully using ontological kind ranking and deterministic tie-breaking.
func sortObjectIDsForMembranePromotion(ctx context.Context, secCtx *pkgctx.SecurityContext, proc *cli.Processor, rawIDs []string) ([]string, error) {
	sorted, _, err := sortObjectIDsForMembranePromotionWithDiagnostics(ctx, secCtx, proc, rawIDs)
	return sorted, err
}

// detectPromoteOrderCycles inspects a set of object IDs and returns any cycle-break anchors.
func detectPromoteOrderCycles(ctx context.Context, secCtx *pkgctx.SecurityContext, proc *cli.Processor, ids []string) []string {
	_, cyclesBroken, err := sortObjectIDsForMembranePromotionWithDiagnostics(ctx, secCtx, proc, ids)
	if err != nil {
		return nil
	}
	return cyclesBroken
}

// preparePromoteTargetObjectIDs handles argument expansion, optional cascade discovery,
// and topological sorting before executing membrane promotions.
func preparePromoteTargetObjectIDs(cmd *cobra.Command, proc *cli.Processor, rawArgs []string) ([]string, error) {
	if proc != nil && proc.OperationContext() != nil && proc.OperationContext().Err() != nil {
		return nil, proc.OperationContext().Err()
	}
	if cmd != nil && cmd.Context() != nil && cmd.Context().Err() != nil {
		return nil, cmd.Context().Err()
	}

	args, ctx, secCtx, err := parseTargetObjectIDsWithContexts(cmd, proc, rawArgs)
	if err != nil {
		return nil, err
	}

	if isCascadeEnabled(cmd) {
		cascaded, err := expandCascadeDraftDependencies(ctx, secCtx, proc, args)
		if err != nil {
			return nil, err
		}
		args = cascaded
	}

	sorted, err := sortObjectIDsForMembranePromotion(ctx, secCtx, proc, args)
	if err != nil {
		return nil, err
	}

	// Clear --ids flag after consuming it into the sorted slice so that downstream
	// parseTargetObjectIDs calls in executeLifecycleTransitions do not re-append it.
	if cmd != nil && cmd.Flags() != nil && cmd.Flags().Lookup(promoteFlagIDs) != nil && cmd.Flags().Changed(promoteFlagIDs) {
		if setErr := cmd.Flags().Set(promoteFlagIDs, ""); setErr != nil {
			return nil, setErr
		}
	}

	return sorted, nil
}
