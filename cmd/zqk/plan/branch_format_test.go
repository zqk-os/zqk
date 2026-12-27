package plan

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/strutil"
)

func TestShortSHA(t *testing.T) {
	if got := strutil.ShortHash("0123456789abcdef", planShortSHALen); got != "0123456789" {
		t.Fatalf("strutil.ShortHash(long, planShortSHALen) = %q, want 0123456789", got)
	}
	if got := strutil.ShortHash("abc123", planShortSHALen); got != "abc123" {
		t.Fatalf("strutil.ShortHash(short, planShortSHALen) = %q, want abc123", got)
	}
	if got := strutil.ShortHash("", planShortSHALen); got != "" {
		t.Fatalf("strutil.ShortHash(empty, planShortSHALen) = %q, want empty", got)
	}
}

func TestFormatPlanBranchText_DryRunAndReady(t *testing.T) {
	dry := formatPlanBranchText(&PlanBranchResult{
		DryRun:       true,
		Branch:       "integration/PRI-DEMO-001",
		PlanID:       "PRI-DEMO-001",
		BaseRef:      "origin/main",
		BaseCommit:   "1234567890abcdef",
		WorktreePath: "/tmp/wt-plan-demo",
		Fetched:      true,
		Commands:     []string{"git fetch origin", "git worktree add /tmp/wt-plan-demo"},
	})
	for _, want := range []string{
		"[dry-run] Plan branch: integration/PRI-DEMO-001",
		"Plan ID     : PRI-DEMO-001",
		"Base Ref    : origin/main (1234567890)",
		"Worktree    : /tmp/wt-plan-demo",
		"Fetched     : yes",
		"$ git fetch origin",
		"$ git worktree add /tmp/wt-plan-demo",
	} {
		if !strings.Contains(dry, want) {
			t.Errorf("dry-run text missing %q:\n%s", want, dry)
		}
	}

	ready := formatPlanBranchText(&PlanBranchResult{
		DryRun:     false,
		Action:     "created",
		Branch:     "integration/PRI-DEMO-002",
		PlanID:     "PRI-DEMO-002",
		BaseRef:    "main",
		BaseCommit: "deadbeef",
	})
	if !strings.Contains(ready, "Plan branch ready: integration/PRI-DEMO-002 (created)") {
		t.Errorf("ready text missing header:\n%s", ready)
	}
	if strings.Contains(ready, "Worktree") || strings.Contains(ready, "Fetched") || strings.Contains(ready, "Commands") {
		t.Errorf("ready text should omit optional fields when unset:\n%s", ready)
	}
}

func TestValidatePlanIDForBranch_EdgeCases(t *testing.T) {
	if err := validatePlanIDForBranch(""); err == nil {
		t.Fatal("expected error for empty plan ID")
	}
	if err := validatePlanIDForBranch("../evil"); err == nil {
		t.Fatal("expected error for traversal plan ID")
	}
	if err := validatePlanIDForBranch("PRI-STARTER-COMMUNITY-001"); err != nil {
		t.Fatalf("unexpected error for valid plan ID: %v", err)
	}
}
