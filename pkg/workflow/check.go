package workflow

import (
	"context"
	"fmt"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const workflowPenaltyStep = 20

// CheckStorage provides read-only list access for workflow adherence checks.
type CheckStorage interface {
	List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

// EvaluateWorkflowAdherence evaluates git cleanliness, branch naming, active priority plan membership,
// and trunk branch base alignment for projectRoot, returning violation messages and an adherence score (0-100).
func EvaluateWorkflowAdherence(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp CheckStorage,
	projectRoot string,
) ([]string, int) {
	var violations []string
	score := 100
	appendViolation := func(msg string) {
		if msg != "" {
			violations = append(violations, msg)
			score -= workflowPenaltyStep
		}
	}

	if msg, ok := CheckGitClean(projectRoot); !ok {
		appendViolation(msg)
	}

	activeItemID, branchMsg, branchOK := CheckBranchNaming(projectRoot)
	if !branchOK {
		appendViolation(branchMsg)
	}

	if sp != nil && activeItemID != "" && activeItemID != "main" && activeItemID != "master" {
		if planMsg, ok := CheckPriorityPlanAdherence(ctx, secCtx, sp, activeItemID); !ok {
			appendViolation(planMsg)
		}
	}

	if baseMsg, ok := CheckBranchBase(projectRoot); !ok {
		appendViolation(baseMsg)
	}

	if score < 0 {
		score = 0
	}
	return violations, score
}

// FormatCheckReport renders the adherence score and any violations as human-readable text.
func FormatCheckReport(score int, violations []string) string {
	out := fmt.Sprintf("Workflow Adherence Score: %d%%\n\n", score)
	if len(violations) > 0 {
		out += "Violations:\n"
		for i, v := range violations {
			out += fmt.Sprintf("  %d. %s\n", i+1, v)
		}
		return out
	}
	return out + "Perfect adherence! No violations found.\n"
}

// CheckGitClean verifies that the git working tree at projectRoot has no uncommitted changes.
func CheckGitClean(projectRoot string) (string, bool) {
	statusOut, err := execwrap.OutputInDir(projectRoot, "git", "status", "--porcelain")
	if err != nil {
		return "Git status check failed: " + err.Error(), false
	}
	if len(strings.TrimSpace(statusOut)) > 0 {
		return "Git state is not clean. Commit or stash your changes.", false
	}
	return "", true
}

// CheckBranchNaming extracts the active item identifier from the current git branch and rejects main/master.
func CheckBranchNaming(projectRoot string) (string, string, bool) {
	branchOut, err := execwrap.OutputInDir(projectRoot, "git", "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", "Failed to get current branch: " + err.Error(), false
	}
	currentBranch := strings.TrimSpace(branchOut)

	activeItemID := currentBranch
	parts := strings.Split(currentBranch, "/")
	if len(parts) >= 2 {
		activeItemID = parts[len(parts)-1]
	}

	if activeItemID == "main" || activeItemID == "master" {
		return activeItemID, "Currently on main branch. Checkout a feature branch named after an item ID.", false
	}
	return activeItemID, "", true
}

// CheckPriorityPlanAdherence checks that activeItemID is present and first in the active priority plan.
func CheckPriorityPlanAdherence(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp CheckStorage,
	activeItemID string,
) (string, bool) {
	filter := storage.ListFilter{
		Kind: objects.KindPriorityPlan,
		Filters: map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
		Limit:  1,
		Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyBacklogItemRefs},
	}
	res, err := sp.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil || res == nil || len(res.Objects) == 0 {
		return "No active priority plan found.", false
	}

	plan := res.Objects[0]
	items := ToStringSlice(plan[objects.FieldKeyBacklogItemRefs])
	foundInPlan := false
	for _, strRef := range items {
		if strings.Contains(strRef, activeItemID) {
			foundInPlan = true
			activeItemID = strRef
		}
	}

	if !foundInPlan {
		return fmt.Sprintf("Active item '%s' is not in the active priority plan.", activeItemID), false
	}
	if len(items) > 0 && items[0] != activeItemID {
		return "Active item is not the first non-completed item in the priority plan.", false
	}
	return "", true
}

// CheckBranchBase checks whether HEAD already contains the tip of the local main branch.
func CheckBranchBase(projectRoot string) (string, bool) {
	mergeBaseOut, err := execwrap.OutputInDir(projectRoot, "git", "merge-base", "HEAD", "main")
	if err != nil {
		return "", true
	}
	mainRevOut, err := execwrap.OutputInDir(projectRoot, "git", "rev-parse", "main")
	if err == nil {
		if strings.TrimSpace(mergeBaseOut) != strings.TrimSpace(mainRevOut) {
			return "Branch is not based on latest main. Run 'git fetch origin && git merge --no-edit origin/main' (never rebase or force-push).", false
		}
	}
	return "", true
}
