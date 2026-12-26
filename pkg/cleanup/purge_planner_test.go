// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPurgePlanner_RejectsNeverUnlinkPaths(t *testing.T) {
	t.Parallel()
	err := planWipeErr(t, "darwin", "/Users/tester", filepath.Join("/Users/tester", ".cursor", "mcp.json"))
	if err == nil {
		t.Fatal("expected error rejecting never-unlink path")
	}
	if !strings.Contains(err.Error(), "never-unlink") {
		t.Fatalf("expected never-unlink in error, got %v", err)
	}
}

func TestPurgePlanner_RejectsScrubInPlaceForWipe(t *testing.T) {
	t.Parallel()
	scrub := filepath.Join("/Users/tester", "Library", "Application Support", "Antigravity", "User", "globalStorage", "state.vscdb")
	err := planWipeErr(t, "darwin", "/Users/tester", scrub)
	if err == nil {
		t.Fatal("expected error rejecting scrub-in-place path for wipe")
	}
	if !strings.Contains(err.Error(), "scrub-in-place") {
		t.Fatalf("expected scrub-in-place in error, got %v", err)
	}
}

func TestPurgePlanner_AllowsDisposableTargets(t *testing.T) {
	t.Parallel()
	home := "/home/tester"
	plan, err := planWipe(t, "linux", home,
		filepath.Join(home, ".cursor", "chats"),
		filepath.Join(home, ".claude", "file-history"),
		filepath.Join(home, ".gemini", "antigravity", "brain"),
	)
	if err != nil {
		t.Fatalf("PlanWipe disposable targets: %v", err)
	}
	if len(plan.Targets) != 3 {
		t.Fatalf("got %d targets, want 3", len(plan.Targets))
	}
}

func TestPurgePlanner_RejectsMixedBatchWhenNeverUnlinkPresent(t *testing.T) {
	t.Parallel()
	home := "/home/tester"
	err := planWipeErr(t, "linux", home,
		filepath.Join(home, ".cursor", "chats"),
		filepath.Join(home, ".cursor", "auth.json"),
	)
	if err == nil {
		t.Fatal("expected mixed batch with never-unlink to fail closed")
	}
}

func TestPurgePlanner_NilAndUncatalogedFailClosed(t *testing.T) {
	t.Parallel()

	var nilPlanner *PurgePlanner
	if _, err := nilPlanner.PlanWipe([]string{"/tmp/x"}); err == nil {
		t.Fatal("expected error for nil planner")
	}
	if _, err := NewPurgePlanner(nil).PlanWipe([]string{"/tmp/x"}); err == nil {
		t.Fatal("expected error for nil catalog")
	}
	if err := planWipeErr(t, "linux", "/home/tester", "/tmp/outside-catalog"); err == nil {
		t.Fatal("expected error for path outside vendor catalog")
	}
}

func planWipe(t *testing.T, goos, home string, candidates ...string) (*PurgePlan, error) {
	t.Helper()
	return NewPurgePlanner(NewVendorPathCatalog(home, goos)).PlanWipe(candidates)
}

func planWipeErr(t *testing.T, goos, home string, candidates ...string) error {
	t.Helper()
	_, err := planWipe(t, goos, home, candidates...)
	return err
}
