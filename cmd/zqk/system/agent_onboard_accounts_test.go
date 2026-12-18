package system

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CRIT-1797560005454115000-2b670530: agent-onboard --dry-run reports per-seat scoped
// accounts (ACC-AGENT-<SEAT> under ROL-AGENT-SEAT) with no write:* grant.
func TestPlanPerSeatAgentAccounts_ReportsScopedAccountsWithoutWriteStar(t *testing.T) {
	tmp := t.TempDir()
	sp := newMemIdentityStorage()
	ctx := context.Background()

	report := PlanPerSeatAgentAccounts(ctx, tmp, sp, []string{"coder", "reviewer"})
	if !report.DryRun {
		t.Fatal("PlanPerSeatAgentAccounts must mark DryRun=true")
	}
	if report.RoleID != defaultAgentSeatRoleID {
		t.Fatalf("RoleID = %q, want %q", report.RoleID, defaultAgentSeatRoleID)
	}
	if report.WriteStar {
		t.Fatalf("WriteStar must be false for scoped seat role, permissions=%v", report.Permissions)
	}
	if slices.Contains(report.Permissions, permWriteStar) || slices.Contains(report.Permissions, permWildcard) {
		t.Fatalf("planned permissions must not include write:* or *, got %v", report.Permissions)
	}
	if len(report.Accounts) != 2 {
		t.Fatalf("Accounts = %v, want 2", report.Accounts)
	}

	wantIDs := map[string]string{
		"coder":    "ACC-AGENT-CODER",
		"reviewer": "ACC-AGENT-REVIEWER",
	}
	for _, binding := range report.Accounts {
		wantID, ok := wantIDs[binding.SeatName]
		if !ok {
			t.Fatalf("unexpected seat %q", binding.SeatName)
		}
		if binding.AccountID != wantID {
			t.Fatalf("seat %s AccountID = %q, want %q", binding.SeatName, binding.AccountID, wantID)
		}
		if binding.RoleID != defaultAgentSeatRoleID {
			t.Fatalf("seat %s RoleID = %q, want %q", binding.SeatName, binding.RoleID, defaultAgentSeatRoleID)
		}
	}

	// Dry-run planning must not mutate storage or write agent_seats.json.
	if _, err := sp.Read(ctx, nil, defaultAgentSeatRoleID); err == nil {
		t.Fatal("dry-run plan must not create ROL-AGENT-SEAT in storage")
	}
	if _, err := fileutil.Stat(agentSeatsStatePath(tmp)); err == nil {
		t.Fatal("dry-run plan must not write agent_seats.json")
	}
}

func TestAttachAndFormatPerSeatAccountsDryRun_CRIT2b670530(t *testing.T) {
	tmp := t.TempDir()
	report := PlanPerSeatAgentAccounts(context.Background(), tmp, nil, []string{"eng-seat-1"})
	res := &agentonboard.Result{
		Status: agentonboard.ResultSuccess,
		Stages: map[string]agentonboard.StageResult{},
	}
	attachPerSeatAccountsStage(res, report)

	stage, ok := res.Stages[stagePerSeatAccounts]
	if !ok {
		t.Fatalf("expected stage %q on dry-run result", stagePerSeatAccounts)
	}
	if stage.Status != agentonboard.StageOK {
		t.Fatalf("stage status = %q, want %q", stage.Status, agentonboard.StageOK)
	}
	if dry, _ := stage.Detail["dry_run"].(bool); !dry {
		t.Fatal("stage detail dry_run must be true")
	}
	if writeStar, _ := stage.Detail["write_star"].(bool); writeStar {
		t.Fatal("stage detail write_star must be false")
	}
	if roleID, _ := stage.Detail["role_id"].(string); roleID != defaultAgentSeatRoleID {
		t.Fatalf("stage role_id = %q, want %q", roleID, defaultAgentSeatRoleID)
	}
	perms, _ := stage.Detail["permissions"].([]string)
	if slices.Contains(perms, permWriteStar) {
		t.Fatalf("stage permissions must not include write:*, got %v", perms)
	}
	accountIDs, _ := stage.Detail["account_ids"].([]string)
	if !slices.Contains(accountIDs, "ACC-AGENT-ENG-SEAT-1") {
		t.Fatalf("stage account_ids missing ACC-AGENT-ENG-SEAT-1: %v", accountIDs)
	}

	out := formatAgentOnboardSummary(res)
	if !strings.Contains(out, "Scoped Per-Seat Agent Accounts") {
		t.Fatalf("summary missing scoped accounts section:\n%s", out)
	}
	if !strings.Contains(out, "--dry-run") {
		t.Fatalf("summary must label dry-run preview:\n%s", out)
	}
	if !strings.Contains(out, "ACC-AGENT-ENG-SEAT-1") {
		t.Fatalf("summary must report ACC-AGENT-ENG-SEAT-1:\n%s", out)
	}
	if !strings.Contains(out, defaultAgentSeatRoleID) {
		t.Fatalf("summary must report %s:\n%s", defaultAgentSeatRoleID, out)
	}
	if !strings.Contains(out, "no write:*") {
		t.Fatalf("summary must assert no write:* grant:\n%s", out)
	}
	if strings.Contains(out, "write:* grant") && !strings.Contains(out, "no write:*") {
		t.Fatalf("summary must not imply write:* is granted:\n%s", out)
	}
}

func TestEnsurePerSeatAgentAccounts_ApplyStillProvisionsAndReports(t *testing.T) {
	tmp := t.TempDir()
	sp := newMemIdentityStorage()
	ctx := context.Background()

	createdAccs, _, err := EnsurePerSeatAgentAccounts(ctx, tmp, sp, []string{"qa"}, nil)
	if err != nil {
		t.Fatalf("EnsurePerSeatAgentAccounts: %v", err)
	}
	if !slices.Contains(createdAccs, "ACC-AGENT-QA") {
		t.Fatalf("createdAccs = %v, want ACC-AGENT-QA", createdAccs)
	}
	statePath := filepath.Join(tmp, paths.ProjectDataDir, paths.StateDir, agentSeatsStateFileName)
	if _, err := fileutil.Stat(statePath); err != nil {
		t.Fatalf("apply must persist agent_seats.json: %v", err)
	}

	report := PlanPerSeatAgentAccounts(ctx, tmp, sp, []string{"qa"})
	report.DryRun = false
	res := &agentonboard.Result{Status: agentonboard.ResultSuccess, Stages: map[string]agentonboard.StageResult{}}
	attachPerSeatAccountsStage(res, report)
	out := formatAgentOnboardSummary(res)
	if !strings.Contains(out, "ACC-AGENT-QA") || !strings.Contains(out, defaultAgentSeatRoleID) {
		t.Fatalf("apply summary must report provisioned scoped account:\n%s", out)
	}
	if strings.Contains(out, "Would provision") {
		t.Fatalf("apply summary must not use dry-run wording:\n%s", out)
	}
}
