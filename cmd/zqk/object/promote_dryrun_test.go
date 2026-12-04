package object

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatPromoteDryRunText_SummaryAndBlockers(t *testing.T) {
	t.Parallel()

	report := PromoteDryRunReport{
		DryRun:                  true,
		TargetStatus:            "planned",
		TotalObjects:            3,
		ReadyCount:              1,
		AlreadyAtTargetCount:    1,
		BlockedCount:            1,
		TotalAffectedDependents: 2,
		Steps: []PromoteDryRunStep{
			{
				Order:           1,
				ID:              "BLI-001",
				Kind:            "backlog_item",
				CurrentStatus:   "originated",
				NextStatus:      "planned",
				PlannedHops:     []string{"planned"},
				Action:          promoteDryRunActionPromote,
				Dependents:      []string{"PRI-001"},
				DependentsCount: 1,
			},
			{
				Order:           2,
				ID:              "BLI-002",
				Kind:            "backlog_item",
				CurrentStatus:   "planned",
				NextStatus:      "planned",
				Action:          promoteDryRunActionAlreadyAtTarget,
				DependentsCount: 0,
			},
			{
				Order:           3,
				ID:              "PRI-001",
				Kind:            "priority_plan",
				CurrentStatus:   "grooming",
				Action:          promoteDryRunActionBlocked,
				Blockers:        []string{"in_progress: missing required field milestone_ref"},
				Dependents:      []string{"EPIC-001"},
				DependentsCount: 1,
			},
		},
	}

	txt := formatPromoteDryRunText(report)
	assert.Contains(t, txt, "Promote Dry-Run Preview (no storage mutations)")
	assert.Contains(t, txt, "Target status: planned")
	assert.Contains(t, txt, "Summary: total=3 ready=1 already_at_target=1 blocked=1 affected_dependents=2")
	assert.Contains(t, txt, "1. [READY] BLI-001 (backlog_item): originated -> planned (dependents: 1)")
	assert.Contains(t, txt, "2. [NOOP]  BLI-002 (backlog_item): already 'planned' (dependents: 0)")
	assert.Contains(t, txt, "3. [BLOCKED] PRI-001 (priority_plan): stuck at 'grooming' (dependents: 1)")
	assert.Contains(t, txt, "in_progress: missing required field milestone_ref")
}

func TestNewPromoteCmd_HasDryRunFlag(t *testing.T) {
	t.Parallel()
	cmd := NewPromoteCmd()
	f := cmd.Flags().Lookup("dry-run")
	require.NotNil(t, f, "expected --dry-run flag on object promote command")
	assert.Equal(t, "false", f.DefValue)
}
