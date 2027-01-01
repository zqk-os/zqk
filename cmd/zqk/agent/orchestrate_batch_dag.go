package agent

import (
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/workflow/batchdag"
)

func buildParallelBatchPlan(
	projectRoot string,
	planID string,
	items []map[string]any,
	agentTaskByBLI map[string]string,
) *batchdag.Plan {
	inputs := make([]batchdag.TaskInput, 0, len(items))
	for _, item := range items {
		kItem := koi.Wrap(item)
		var atkID string
		if agentTaskByBLI != nil {
			atkID = agentTaskByBLI[kItem.ID()]
		}
		inputs = append(inputs, batchdag.TaskInputFromObject(item, atkID))
	}
	return batchdag.Build(projectRoot, planID, inputs)
}

func formatParallelBatchPlanText(planTitle string, plan *batchdag.Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nParallel Batch DAG for Priority Plan: %s (%s)\n", planTitle, plan.PlanID)
	fmt.Fprintf(&b, "  Plan Branch : %s\n", plan.PlanBranch)
	fmt.Fprintf(&b, "  Total Tasks : %d across %d wave(s)\n", plan.TotalTasks, plan.TotalWaves)
	for _, wave := range plan.Waves {
		fmt.Fprintf(&b, "\n  Wave %d (%d concurrent task(s)):\n", wave.Wave, len(wave.Tasks))
		for _, task := range wave.Tasks {
			fmt.Fprintf(&b, "    - %s: %s\n", task.ID, task.Title)
			fmt.Fprintf(&b, "      branch   : %s\n", task.Branch)
			if task.AgentTaskID == "" {
				fmt.Fprintf(&b, "      worktree : %s (planned; not created in dry-run)\n", task.WorktreePath)
			} else {
				fmt.Fprintf(&b, "      worktree : %s\n", task.WorktreePath)
			}
			if len(task.ConflictDomains) > 0 {
				fmt.Fprintf(&b, "      domains  : %s\n", strings.Join(task.ConflictDomains, ", "))
			}
			if len(task.DependsOn) > 0 {
				fmt.Fprintf(&b, "      depends  : %s\n", strings.Join(task.DependsOn, ", "))
			}
		}
	}
	if len(plan.Warnings) > 0 {
		fmt.Fprintf(&b, "\n  Warnings (%d):\n", len(plan.Warnings))
		for _, w := range plan.Warnings {
			fmt.Fprintf(&b, "    - %s\n", w)
		}
	}
	b.WriteByte('\n')
	return b.String()
}
