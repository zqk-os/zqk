package system

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

var gh3575DefaultSeatAccounts = []string{"ACC-AGENT-PEER-AGENT-1", "ACC-AGENT-PEER-AGENT-2", "ACC-AGENT-SEAT-1", "ACC-AGENT-SEAT-2"}

func peerSeatsStatePath(root string) string {
	return filepath.Join(root, paths.ProjectDataDir, "state", "mesh", "peer_seats.json")
}

// Issue #3575: without --seats, --skip-seat must provision no per-seat accounts and must not
// seed peer seats, and dry-run and apply must report the same skipped stage.
func TestAgentOnboard_SkipSeatWithoutSeatsProvisionsNothing_GH3575(t *testing.T) {
	stageByMode := map[string]any{}
	for _, mode := range []string{"--dry-run", "--apply"} {
		root := isolatedOnboardProjectWithSchema(t, true)
		payload, raw := runAgentOnboardForIssueTest(t, root, mode, "--skip-prime", "--skip-seat", "--skip-specs-sync")
		stage, ok := onboardStages(t, payload)[stagePerSeatAccounts]
		if !ok {
			t.Fatalf("%s omitted %s:\n%s", mode, stagePerSeatAccounts, raw)
		}
		if got := stageStatus(stage); got != agentonboard.StageSkipped {
			t.Fatalf("%s %s status = %q, want skipped\n%s", mode, stagePerSeatAccounts, got, raw)
		}
		stageByMode[mode] = stage
		for _, acc := range gh3575DefaultSeatAccounts {
			if strings.Contains(raw, acc) {
				t.Errorf("%s with --skip-seat and no --seats must not plan %s:\n%s", mode, acc, raw)
			}
			if accountFileExists(t, root, acc) {
				t.Errorf("%s with --skip-seat and no --seats created %s", mode, acc)
			}
		}
		if fileutil.Exists(peerSeatsStatePath(root)) {
			t.Errorf("%s with --skip-seat seeded %s", mode, peerSeatsStatePath(root))
		}
	}
	if stageStatus(stageByMode["--dry-run"]) != stageStatus(stageByMode["--apply"]) {
		t.Fatalf("per_seat_accounts differs: dry-run %v, apply %v", stageByMode["--dry-run"], stageByMode["--apply"])
	}
}

// Issue #3575: apply resolves seat names before seeding peer seats, so it provisions the
// seat-1/seat-2 accounts the dry run previews instead of peer-agent-1/peer-agent-2.
func TestAgentOnboard_ApplySeatNamesMatchDryRun_GH3575(t *testing.T) {
	planned := map[string][]string{}
	for _, mode := range []string{"--dry-run", "--apply"} {
		root := isolatedOnboardProjectWithSchema(t, true)
		_, raw := runAgentOnboardForIssueTest(t, root, mode, "--skip-prime", "--skip-specs-sync")
		for _, acc := range gh3575DefaultSeatAccounts {
			if strings.Contains(raw, acc) {
				planned[mode] = append(planned[mode], acc)
			}
		}
		if mode == "--apply" {
			for _, acc := range []string{"ACC-AGENT-PEER-AGENT-1", "ACC-AGENT-PEER-AGENT-2"} {
				if accountFileExists(t, root, acc) {
					t.Errorf("apply created %s, which the dry run never previewed", acc)
				}
			}
		}
	}
	if strings.Join(planned["--dry-run"], ",") != "ACC-AGENT-SEAT-1,ACC-AGENT-SEAT-2" {
		t.Fatalf("dry-run planned %v, want seat-1/seat-2 accounts", planned["--dry-run"])
	}
	if strings.Join(planned["--apply"], ",") != strings.Join(planned["--dry-run"], ",") {
		t.Fatalf("apply reported %v, dry-run previewed %v", planned["--apply"], planned["--dry-run"])
	}
}

func TestPlanOnboardSeats_SkipSeatAndExplicitSeats_GH3575(t *testing.T) {
	root := isolatedOnboardProjectWithSchema(t, true)
	ctx := context.Background()

	skipped := planOnboardSeats(ctx, root, nil, nil, true)
	if !skipped.Skipped || len(skipped.Seats) != 0 {
		t.Fatalf("--skip-seat without --seats must skip, got %+v", skipped)
	}
	explicit := planOnboardSeats(ctx, root, nil, []string{"agent-1"}, true)
	if explicit.Skipped || strings.Join(explicit.Seats, ",") != "agent-1" {
		t.Fatalf("explicit --seats must survive --skip-seat (#3118), got %+v", explicit)
	}

	if got := strings.Join(planOnboardSeats(ctx, root, nil, nil, false).Seats, ","); got != "seat-1,seat-2" {
		t.Fatalf("default plan = %q, want seat-1,seat-2", got)
	}

	res := &agentonboard.Result{Status: agentonboard.ResultSuccess, Stages: map[string]agentonboard.StageResult{}}
	attachOnboardSeatPlanStage(res, skipped, false)
	stage := res.Stages[stagePerSeatAccounts]
	if stage.Status != agentonboard.StageSkipped || stage.Detail["reason"] != "--skip-seat without --seats" {
		t.Fatalf("skipped plan stage = %+v", stage)
	}
	summary := formatAgentOnboardSummary(res)
	if !strings.Contains(summary, "skipped (--skip-seat without --seats)") {
		t.Fatalf("summary must explain the skipped per-seat accounts:\n%s", summary)
	}
}

func TestAgentOnboardSeatPlan_GH3575_ASTAuditorZeroHighMedium(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	for _, file := range []string{"agent_onboard.go", "agent_onboard_accounts.go", "agent_onboard_seat_plan_3575_test.go"} {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", file, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", file, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
