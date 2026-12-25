package object

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

const (
	promotePathSeparator                = " -> "
	promoteRemainingPathHeaderFmt       = "\n  Additional unmet conditions along path to '%s' (%s):"
	promoteRemainingPathHeaderNoPathFmt = "\n  Additional unmet conditions along path to '%s':"
	promoteRemainingPathItemFmt         = "\n    - %s: %s"
	promoteDryRunRemainingHopFmt        = "[%s] %s"
	promoteRemainingMinMultiHopPath     = 3
)

// promotePathHopFailure records a non-mutating validation failure discovered
// on a later hop along the shortest forward lifecycle path to --to <target>.
type promotePathHopFailure struct {
	From   string
	Status string
	Reason string
}

type promotePathBFSNode struct {
	status string
	path   []string
}

type promoteHopValidatorFunc func(prevStatus, nextStatus string) (string, bool)

// shortestForwardPromotePath computes the shortest bounded forward lifecycle path
// from `from` to `to` using BFS over promote-eligible forward transitions.
// Returns [from, hop1, ..., to] (length >= 2) when reachable, or nil otherwise.
func shortestForwardPromotePath(lc *objects.Lifecycle, from, to string, maxHops int) []string {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	if lc == nil || from == "" || to == "" || maxHops <= 0 || strings.EqualFold(from, to) {
		return nil
	}

	explicitArchiveTarget := strings.EqualFold(to, objects.ObjectStatusArchived)
	visited := map[string]bool{strings.ToLower(from): true}
	queue := []promotePathBFSNode{{status: from, path: []string{from}}}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if len(cur.path)-1 >= maxHops {
			continue
		}
		for _, next := range forwardPromotePathNeighbors(lc, cur.status, explicitArchiveTarget) {
			key := strings.ToLower(next)
			if visited[key] {
				continue
			}
			nextPath := append(slices.Clone(cur.path), next)
			if strings.EqualFold(next, to) {
				return nextPath
			}
			visited[key] = true
			queue = append(queue, promotePathBFSNode{status: next, path: nextPath})
		}
	}
	return nil
}

func rawPromoteNeighborCandidates(lc *objects.Lifecycle, current string) []string {
	neighborSet := promoteTransitionTargets(lc, current)
	if len(neighborSet) > 0 {
		raw := make([]string, 0, len(neighborSet))
		for cand := range neighborSet {
			raw = append(raw, cand)
		}
		return raw
	}
	if len(lc.Transitions) > 0 {
		return nil
	}
	raw := make([]string, 0, len(lc.Statuses))
	for _, st := range lc.Statuses {
		if st.Value != "" {
			raw = append(raw, st.Value)
		}
	}
	return raw
}

func forwardPromotePathNeighbors(lc *objects.Lifecycle, current string, explicitArchiveTarget bool) []string {
	raw := rawPromoteNeighborCandidates(lc, current)
	if len(raw) == 0 {
		return nil
	}
	hasPercentDefaults := len(lc.PercentComplete.DefaultByStatus) > 0
	currentPercent := objects.LifecycleProgressPercent(current, lc.PercentComplete)
	currentMeta := lifecycleStatusByValue(lc, current)

	eligible := make([]string, 0, len(raw))
	for _, cand := range raw {
		if strings.EqualFold(cand, current) {
			continue
		}
		candMeta := lifecycleStatusByValue(lc, cand)
		archiveHop := explicitArchiveTarget && promoteAllowsArchiveHopForStatus(current, currentMeta, cand)
		if isNonProgressLifecycleProbeCandidate(cand, candMeta) && !archiveHop {
			continue
		}
		candPercent := objects.LifecycleProgressPercent(cand, lc.PercentComplete)
		if hasPercentDefaults && candPercent <= currentPercent && !isSuccessLifecycleTerminalStatus(cand, candMeta) && !archiveHop {
			continue
		}
		eligible = append(eligible, cand)
	}
	sort.Slice(eligible, func(i, j int) bool {
		pi := objects.LifecycleProgressPercent(eligible[i], lc.PercentComplete)
		pj := objects.LifecycleProgressPercent(eligible[j], lc.PercentComplete)
		if pi != pj {
			return pi < pj
		}
		return eligible[i] < eligible[j]
	})
	return eligible
}

func hasStatusRejection(rejectionByStatus map[string]string, status string) bool {
	for rejected := range rejectionByStatus {
		if strings.EqualFold(rejected, status) {
			return true
		}
	}
	return false
}

func seedSeenRejectionReasons(rejectionByStatus map[string]string) map[string]bool {
	seen := make(map[string]bool, len(rejectionByStatus))
	for _, reason := range rejectionByStatus {
		if trimmed := strings.TrimSpace(reason); trimmed != "" {
			seen[trimmed] = true
		}
	}
	return seen
}

func collectRemainingPathFailures(
	path []string,
	rejectionByStatus map[string]string,
	validateHop promoteHopValidatorFunc,
) []promotePathHopFailure {
	if len(path) < promoteRemainingMinMultiHopPath || validateHop == nil {
		return nil
	}
	seenReasons := seedSeenRejectionReasons(rejectionByStatus)
	var failures []promotePathHopFailure
	for i := 1; i < len(path)-1; i++ {
		prev := path[i]
		next := path[i+1]
		if hasStatusRejection(rejectionByStatus, next) {
			continue
		}
		reason, failed := validateHop(prev, next)
		trimmed := strings.TrimSpace(reason)
		if !failed || trimmed == "" || seenReasons[trimmed] {
			continue
		}
		seenReasons[trimmed] = true
		failures = append(failures, promotePathHopFailure{
			From:   prev,
			Status: next,
			Reason: trimmed,
		})
	}
	return failures
}

func evaluatePromotePathHop(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	gv *validation.GoValidator,
	target *loadedLifecycleTarget,
	prevStatus string,
	nextStatus string,
	valOptions *validation.ValidationOptions,
) (string, bool) {
	candidateObj := buildCandidateForRequirements(secCtx, target, prevStatus, nextStatus)
	valResult, valErr := gv.Validate(ctx, candidateObj, target.kind, valOptions)
	if valErr == nil && valResult != nil && valResult.IsValid {
		blockingConfig := storage.GetGlobalBlockingCheckConfig()
		blockingErrors := blockingConfig.GetBlockingValidationErrors(valResult.Errors, target.kind, "")
		if len(blockingErrors) == 0 {
			if (target.kind == objects.KindBacklogItem || target.kind == objects.KindAgentTask) &&
				objects.GetGlobalStatusChecker().IsWorkDone(target.kind, nextStatus) {
				gate := qa.NewAuditorGateForProject(proc.Storage(), proc.ProjectRoot())
				if err := gate.VerifyComplete(ctx, target.id); err != nil {
					return formatCompleteGateFailure(target.id, nextStatus, err), true
				}
			}
			return "", false
		}
		return formatValidationErrorList(blockingErrors), true
	}
	return formatCandidateValidationFailure(valErr, valResult), true
}

// probeRemainingPathBlockers performs a non-mutating validation lookahead over
// subsequent hops along the shortest forward lifecycle path to toStatus when
// one-hop promotion is blocked.
func probeRemainingPathBlockers(
	tc *transitionContext,
	proc *cli.Processor,
	target *loadedLifecycleTarget,
	toStatus string,
	rejectionByStatus map[string]string,
) ([]string, []promotePathHopFailure) {
	if tc == nil || proc == nil || target == nil || toStatus == "" || hasStatusRejection(rejectionByStatus, toStatus) {
		return nil, nil
	}
	path := shortestForwardPromotePath(target.lifecycle, target.currentStatus, toStatus, promoteDryRunMaxHops)
	if len(path) < promoteRemainingMinMultiHopPath {
		return nil, nil
	}
	failures := collectRemainingPathFailures(path, rejectionByStatus, func(prev, next string) (string, bool) {
		valOptions := newPromoteValidationOptions(tc.ctx, tc.secCtx, proc.Storage(), proc.ProjectRoot(), prev)
		return evaluatePromotePathHop(tc.ctx, tc.secCtx, proc, tc.env.validator, target, prev, next, valOptions)
	})
	return path, failures
}

func probeRemainingPathBlockersDryRun(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	proc *cli.Processor,
	gv *validation.GoValidator,
	target *loadedLifecycleTarget,
	fromStatus string,
	toStatus string,
	rejectionByStatus map[string]string,
	simulatedStatus map[string]string,
) []promotePathHopFailure {
	if proc == nil || gv == nil || target == nil || toStatus == "" || hasStatusRejection(rejectionByStatus, toStatus) {
		return nil
	}
	path := shortestForwardPromotePath(target.lifecycle, fromStatus, toStatus, promoteDryRunMaxHops)
	if len(path) < promoteRemainingMinMultiHopPath {
		return nil
	}
	return collectRemainingPathFailures(path, rejectionByStatus, func(prev, next string) (string, bool) {
		valOptions := buildDryRunValidationOptions(ctx, secCtx, proc, prev, simulatedStatus)
		return evaluatePromotePathHop(ctx, secCtx, proc, gv, target, prev, next, valOptions)
	})
}

func appendRemainingPathFailures(b *strings.Builder, diag promoteStuckDiag) {
	if len(diag.RemainingPathFailures) == 0 {
		return
	}
	if len(diag.TargetPath) > 0 {
		fmt.Fprintf(b, promoteRemainingPathHeaderFmt, diag.TargetStatus, strings.Join(diag.TargetPath, promotePathSeparator))
	} else {
		fmt.Fprintf(b, promoteRemainingPathHeaderNoPathFmt, diag.TargetStatus)
	}
	for _, failure := range diag.RemainingPathFailures {
		fmt.Fprintf(b, promoteRemainingPathItemFmt, failure.Status, failure.Reason)
	}
}
