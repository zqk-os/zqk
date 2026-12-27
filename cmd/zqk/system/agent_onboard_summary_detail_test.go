package system

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentonboard"
)

func assertOnboardSummaryLines(t *testing.T, out string, want, absent []string) {
	t.Helper()
	for _, line := range want {
		if !strings.Contains(out, line) {
			t.Errorf("summary missing %q", line)
		}
	}
	for _, line := range absent {
		if strings.Contains(out, line) {
			t.Errorf("summary unexpectedly contains %q", line)
		}
	}
	if t.Failed() {
		t.Logf("summary:\n%s", out)
	}
}

func TestFormatAgentOnboardSummary_ApplyReportsBackupsPrunesAndBackfills(t *testing.T) {
	res := &agentonboard.Result{
		Stages: map[string]agentonboard.StageResult{
			agentonboard.StagePrimeWorkspace: {Detail: map[string]any{
				"files":         []string{"CLAUDE.md", ".agents/AGENTS.md"},
				"overwritten":   []string{"CLAUDE.md"},
				"skills_pruned": []string{".claude/skills/stale"},
				"skipped":       []string{".cursor/mcp.json", ".mcp.json"},
			}},
			agentonboard.StageSeat: {Detail: map[string]any{"created": 3}},
			stagePerSeatAccounts: {Status: agentonboard.StageOK, Detail: map[string]any{
				"dry_run":     false,
				"account_ids": []string{"ACC-AGENT-OSS-OLLAMA"},
			}},
		},
		BuiltinsSync: &agentonboard.BuiltinSyncResult{
			PoliciesBackfilled: []string{"POL-A", "POL-B"},
			PromptsBackfilled:  []string{"PRM-A"},
			JobsUpdated:        []string{"JOB-A", "JOB-B", "JOB-C"},
		},
	}
	assertOnboardSummaryLines(t, formatAgentOnboardSummary(res), []string{
		"Primed Workspace & Kernel Directives:",
		"Overwrote CLAUDE.md (backup saved to CLAUDE.md.bak)",
		"Synced .agents/AGENTS.md",
		"Pruned skill directory .claude/skills/stale (backup saved under",
		"Existing vendor configs preserved (.cursor/mcp.json, .mcp.json)",
		"Backfilled 2 missing built-in policy object(s)",
		"Backfilled 1 missing built-in prompt template(s)",
		"Refreshed 3 stale built-in scheduler job(s)",
		"Seeded 3 default personas",
		"Role " + defaultAgentSeatRoleID + " (no write:* grant)",
		"Provisioned ACC-AGENT-OSS-OLLAMA under " + defaultAgentSeatRoleID,
	}, []string{"Would ", "Dry-run detected"})
}

func TestFormatAgentOnboardSummary_DryRunPreviewsWithoutClaimingWrites(t *testing.T) {
	res := &agentonboard.Result{
		Stages: map[string]agentonboard.StageResult{
			agentonboard.StagePrimeWorkspace: {Detail: map[string]any{
				"dry_run":       true,
				"files":         []string{"OLLAMA.md"},
				"skills_pruned": []string{".claude/skills/stale"},
				"skipped":       []string{".mcp.json"},
			}},
			stagePerSeatAccounts: {Status: agentonboard.StageOK, Detail: map[string]any{
				"dry_run":     true,
				"role_id":     "ROL-CUSTOM-SEAT",
				"account_ids": []string{"ACC-AGENT-OSS-OLLAMA"},
			}},
		},
		BuiltinsSync: &agentonboard.BuiltinSyncResult{
			PoliciesMissing: []string{"POL-A"},
			PromptsMissing:  []string{"PRM-A"},
			JobsOutdated:    []string{"JOB-A"},
		},
	}
	assertOnboardSummaryLines(t, formatAgentOnboardSummary(res), []string{
		"Workspace & Kernel Directives Preview (--dry-run):",
		"Would sync OLLAMA.md",
		"Would prune skill directory .claude/skills/stale",
		"Dry-run detected 3 missing/stale built-in kernel object(s)",
		"Scoped Per-Seat Agent Accounts Preview (--dry-run):",
		"Would provision ACC-AGENT-OSS-OLLAMA under ROL-CUSTOM-SEAT",
	}, []string{"Synced OLLAMA.md", "Pruned skill directory", "Existing vendor configs preserved", "Backfilled"})
}

func TestFormatAgentOnboardSummary_DryRunFileActionsIncludeUnchanged(t *testing.T) {
	res := &agentonboard.Result{Stages: map[string]agentonboard.StageResult{
		agentonboard.StagePrimeWorkspace: {Detail: map[string]any{
			"dry_run":      true,
			"file_actions": []map[string]string{{"path": "OLLAMA.md", "action": "unchanged"}},
		}},
	}}
	assertOnboardSummaryLines(t, formatAgentOnboardSummary(res), []string{"Unchanged OLLAMA.md"}, []string{"Would sync OLLAMA.md"})
}
