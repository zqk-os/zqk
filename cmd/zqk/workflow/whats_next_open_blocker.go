package workflow

import (
	"context"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	riskTypeBlocker           = "blocker"
	riskBlockerStatusOpen     = "open"
	riskBlockerStatusProgress = "in_progress"
)

// applyOpenBlockerShovelReadyFilter removes planned items named by an open
// risk_blocker from shovel-ready counts and records the blocker IDs.
func applyOpenBlockerShovelReadyFilter(ctx context.Context, sp workflowStorage, planID string, counts map[string]int) []string {
	if sp == nil || counts == nil {
		return nil
	}
	blocked, blockerIDs := openBlockerAffectedBacklog(ctx, sp, planID)
	if len(blocked) == 0 {
		return blockerIDs
	}
	planned := counts[objects.ObjectStatusPlanned]
	if planned <= 0 {
		return blockerIDs
	}
	n := len(blocked)
	if n > planned {
		n = planned
	}
	counts[objects.ObjectStatusPlanned] = planned - n
	return blockerIDs
}

func openBlockerAffectedBacklog(ctx context.Context, sp workflowStorage, planID string) (map[string]struct{}, []string) {
	blocked := map[string]struct{}{}
	if sp == nil {
		return blocked, nil
	}
	plannedIDs := plannedBacklogIDsForPlan(ctx, sp, planID)
	res, err := listWorkflowObjects(ctx, sp, storage.ListFilter{Kind: objects.KindRiskBlocker})
	if err != nil {
		return blocked, nil
	}
	if res == nil {
		return blocked, nil
	}
	var blockerIDs []string
	seen := map[string]struct{}{}
	for _, obj := range res.Objects {
		if !riskBlockerIsOpenBlocker(obj) {
			continue
		}
		id := koi.ID(obj)
		hit := false
		for _, ref := range blockerBacklogRefs(obj) {
			if _, ok := plannedIDs[ref]; !ok {
				continue
			}
			blocked[ref] = struct{}{}
			hit = true
		}
		if hit && id != emptyValue {
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				blockerIDs = append(blockerIDs, id)
			}
		}
	}
	return blocked, blockerIDs
}

func plannedBacklogIDsForPlan(ctx context.Context, sp workflowStorage, planID string) map[string]struct{} {
	out := map[string]struct{}{}
	qb := storage.DefaultQueryFactory.
		ForPlan(objects.KindBacklogItem, planID).
		StatusNot(objects.ObjectStatusArchived).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef)
	if planID == emptyValue {
		qb = storage.DefaultQueryFactory.
			NotArchived(objects.KindBacklogItem).
			IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyPriorityPlanRef)
	}
	res, err := listWorkflowObjects(ctx, sp, qb.Build())
	if err != nil {
		return out
	}
	if res == nil {
		return out
	}
	for _, o := range res.Objects {
		if koi.Status(o) != objects.ObjectStatusPlanned {
			continue
		}
		id := koi.ID(o)
		if id != emptyValue {
			out[id] = struct{}{}
		}
	}
	return out
}

func riskBlockerIsOpenBlocker(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	if !strings.EqualFold(koi.GetString(obj, objects.FieldKeyRiskType), riskTypeBlocker) {
		return false
	}
	st := strings.ToLower(strings.TrimSpace(koi.Status(obj)))
	return st == riskBlockerStatusOpen || st == riskBlockerStatusProgress
}

func blockerBacklogRefs(obj map[string]any) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(ids []string) {
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == emptyValue {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	add(koi.GetStringSlice(obj, objects.FieldKeyAffectedItems))
	add(koi.GetStringSlice(obj, objects.FieldKeyBacklogItemRefs))
	return out
}

func remainingUnblockedWorkCount(counts map[string]int) int {
	if counts == nil {
		return 0
	}
	return counts[objects.ObjectStatusPlanned] +
		counts[objects.ObjectStatusInProgress] +
		counts[objects.ObjectStatusPendingVerification] +
		counts[objects.ObjectStatusAwaitingVerification] +
		counts[objects.ObjectStatusExploring] +
		counts[objects.ObjectStatusValidated]
}

func feedWaitRegisterHint() string {
	return paths.CLIUsage(
		"feed", "wait", "register",
		"--agent-id", "<seat>",
		"--kind", "person",
		"--expires-at", "<RFC3339>",
		"--cleared-by", "<who>",
		"--reason", "<text>",
	)
}

func overlayOpenBlockerGuidingStep(out *whatsNextOut) {
	if out == nil {
		return
	}
	blockedCount := 0
	if out.BacklogCountsByStatus != nil {
		blockedCount = out.BacklogCountsByStatus[objects.ObjectStatusBlocked]
	}
	if len(out.OpenBlockerIDs) == 0 && blockedCount == 0 {
		return
	}
	if out.GuidingStep == nil {
		out.GuidingStep = &whatsNextGuidingStep{}
	}
	if len(out.OpenBlockerIDs) > 0 {
		names := strings.Join(out.OpenBlockerIDs, ", ")
		note := fmt.Sprintf(" Open blocker %s holds planned backlog items that are not shovel-ready.", names)
		if !strings.Contains(out.GuidingStep.GuidingStep, names) {
			out.GuidingStep.GuidingStep = strings.TrimSpace(out.GuidingStep.GuidingStep + note)
		}
		planned := 0
		if out.BacklogCountsByStatus != nil {
			planned = out.BacklogCountsByStatus[objects.ObjectStatusPlanned]
		}
		if planned == 0 && strings.Contains(out.GuidingStep.GuidingStep, "Shovel-ready batch detected") {
			out.GuidingStep.GuidingStep = strings.TrimSpace("Planned backlog items are blocked." + note)
		}
	}
	if remainingUnblockedWorkCount(out.BacklogCountsByStatus) == 0 {
		waitHint := feedWaitRegisterHint()
		out.GuidingStep.CommandHint = waitHint
		waitNote := fmt.Sprintf(" If blocked on an external party, register a wait with `%s`.", waitHint)
		if !strings.Contains(out.GuidingStep.GuidingStep, "feed wait register") {
			out.GuidingStep.GuidingStep = strings.TrimSpace(out.GuidingStep.GuidingStep + waitNote)
		}
	}
}
