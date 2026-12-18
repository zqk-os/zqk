// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPurgePlanner_RejectsNeverUnlinkPaths(t *testing.T) {
	t.Parallel()

	home := "/Users/tester"
	cat := NewVendorPathCatalog(home, "darwin")
	planner := NewPurgePlanner(cat)

	never := filepath.Join(home, ".cursor", "mcp.json")
	_, err := planner.PlanWipe([]string{never})
	if err == nil {
		t.Fatal("expected error rejecting never-unlink path")
	}
	if !strings.Contains(err.Error(), "never-unlink") {
		t.Fatalf("expected never-unlink in error, got %v", err)
	}
}

func TestPurgePlanner_RejectsScrubInPlaceForWipe(t *testing.T) {
	t.Parallel()

	home := "/Users/tester"
	cat := NewVendorPathCatalog(home, "darwin")
	planner := NewPurgePlanner(cat)

	scrub := filepath.Join(home, "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb")
	_, err := planner.PlanWipe([]string{scrub})
	if err == nil {
		t.Fatal("expected error rejecting scrub-in-place path for wipe")
	}
}

func TestPurgePlanner_AllowsDisposableTargets(t *testing.T) {
	t.Parallel()

	home := "/home/tester"
	cat := NewVendorPathCatalog(home, "linux")
	planner := NewPurgePlanner(cat)

	targets := []string{
		filepath.Join(home, ".cursor", "chats"),
		filepath.Join(home, ".claude", "file-history"),
		filepath.Join(home, ".gemini", "antigravity", "brain"),
	}
	plan, err := planner.PlanWipe(targets)
	if err != nil {
		t.Fatalf("PlanWipe disposable targets: %v", err)
	}
	if len(plan.Targets) != len(targets) {
		t.Fatalf("got %d targets, want %d", len(plan.Targets), len(targets))
	}
}

func TestPurgePlanner_RejectsMixedBatchWhenNeverUnlinkPresent(t *testing.T) {
	t.Parallel()

	home := "/home/tester"
	cat := NewVendorPathCatalog(home, "linux")
	planner := NewPurgePlanner(cat)

	_, err := planner.PlanWipe([]string{
		filepath.Join(home, ".cursor", "chats"),
		filepath.Join(home, ".cursor", "auth.json"),
	})
	if err == nil {
		t.Fatal("expected mixed batch with never-unlink to fail closed")
	}
}
