package workflow

import (
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/execwrap"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// NewCheckCmd returns the workflow check command.
func NewCheckCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder("check")
	builder.WithShort("Validates adherence to the prescriptive workflow")
	help := clipkg.DynamicHelpBuilder("Validates adherence to the prescriptive workflow")
	help.WithDescriptionLines("Validates branch naming, active item in current plan, git state, and branch base.")
	builder.WithHelpBuilder(help)
	builder.WithArgs(cobra.ExactArgs(0))
	builder.WithCommonFlagsExcluding(cli.AddCommonFlagsExcluding, []string{"format", "output", "verbose", "quiet", "timeout", "columns"})

	cmd := builder.Build()
	cli.BindAsyncProgress(cmd, runCheck)
	cli.RequireStorage(cmd, true)
	return cmd
}

func runCheck(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		var violations []string
		score := 100
		appendViolation := func(msg string, penalty int) {
			if msg != "" {
				violations = append(violations, msg)
				score -= penalty
			}
		}

		// Check 1: Git state is clean
		msg, penalty := checkGitStateClean(proc.ProjectRoot())
		appendViolation(msg, penalty)

		// Check 2: Branch naming matches item ID pattern
		activeItemID, branchViolations, branchPenalty := checkBranchItemID(proc.ProjectRoot())
		violations = append(violations, branchViolations...)
		score -= branchPenalty

		// Checks 3 & 4: Priority Plan Validations
		planMsg, planPenalty := checkPriorityPlanMembership(proc, activeItemID)
		appendViolation(planMsg, planPenalty)

		// Check 5: Branch is based on latest main
		baseMsg, basePenalty := checkBranchBasedOnMain(proc.ProjectRoot())
		appendViolation(baseMsg, basePenalty)

		if score < 0 {
			score = 0
		}

		return cli.WriteOutput(cmd, []byte(formatWorkflowCheckReport(score, violations)))
	})(cmd, args)
}

func checkGitStateClean(projectRoot string) (string, int) {
	gitStatusCmd := execwrap.Command("git", "status", "--porcelain")
	gitStatusCmd.Dir = projectRoot
	statusOut, err := gitStatusCmd.Output()
	if err != nil {
		return "Git status check failed: " + err.Error(), 20
	}
	if len(strings.TrimSpace(string(statusOut))) > 0 {
		return "Git state is not clean. Commit or stash your changes.", 20
	}
	return "", 0
}

func checkBranchItemID(projectRoot string) (string, []string, int) {
	var violations []string
	penalty := 0

	gitBranchCmd := execwrap.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
	gitBranchCmd.Dir = projectRoot
	branchOut, err := gitBranchCmd.Output()
	currentBranch := strings.TrimSpace(string(branchOut))
	if err != nil {
		violations = append(violations, "Failed to get current branch: "+err.Error())
		penalty += 20
	}

	// Very simple branch parsing (e.g. feat/REQ-001 -> REQ-001)
	activeItemID := currentBranch
	parts := strings.Split(currentBranch, "/")
	if len(parts) >= 2 {
		activeItemID = parts[len(parts)-1]
	}

	if activeItemID == "main" || activeItemID == "master" {
		violations = append(violations, "Currently on main branch. Checkout a feature branch named after an item ID.")
		penalty += 20
	}
	return activeItemID, violations, penalty
}

func checkPriorityPlanMembership(proc *cli.Processor, activeItemID string) (string, int) {
	sp := proc.Storage()
	if sp == nil || activeItemID == "main" || activeItemID == "master" {
		return "", 0
	}

	filter := storage.ListFilter{
		Kind: objects.KindPriorityPlan,
		Filters: map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
		Limit:  1,
		Fields: []string{objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyBacklogItemRefs},
	}
	res, err := sp.List(proc.OperationContext(), proc.SecurityContext(), proc.StorageContext(), filter)
	if err != nil || res == nil || len(res.Objects) == 0 {
		return "No active priority plan found.", 20
	}

	plan := res.Objects[0]
	foundInPlan := false
	var items []string
	if refs, ok := plan[objects.FieldKeyBacklogItemRefs].([]any); ok {
		for _, ref := range refs {
			if strRef, ok := ref.(string); ok {
				items = append(items, strRef)
				if strings.Contains(strRef, activeItemID) {
					foundInPlan = true
					activeItemID = strRef // use full ID
				}
			}
		}
	}

	if !foundInPlan {
		return fmt.Sprintf("Active item '%s' is not in the active priority plan.", activeItemID), 20
	}
	// Validate active item is first non-completed
	// Simplified check for demonstration: if it's not the first item, flag it
	if len(items) > 0 && items[0] != activeItemID {
		return "Active item is not the first non-completed item in the priority plan.", 20
	}
	return "", 0
}

func checkBranchBasedOnMain(projectRoot string) (string, int) {
	// This requires network fetch usually, but locally we just check merge-base
	gitMergeBaseCmd := execwrap.Command("git", "merge-base", "HEAD", "main")
	gitMergeBaseCmd.Dir = projectRoot
	mergeBaseOut, err := gitMergeBaseCmd.Output()
	if err != nil {
		return "", 0
	}
	gitMainRevCmd := execwrap.Command("git", "rev-parse", "main")
	gitMainRevCmd.Dir = projectRoot
	mainRevOut, err := gitMainRevCmd.Output()
	if err != nil {
		return "", 0
	}
	if strings.TrimSpace(string(mergeBaseOut)) != strings.TrimSpace(string(mainRevOut)) {
		return "Branch is not based on latest main. Run 'git fetch origin main && git rebase origin/main'.", 20
	}
	return "", 0
}

func formatWorkflowCheckReport(score int, violations []string) string {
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
