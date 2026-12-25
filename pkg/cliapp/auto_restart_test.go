package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestEvaluateCommandSchedulerState(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Bool("allow-degraded", true, "")

	rootResolver := func(p string) string { return "/test/resolved/root" }
	checkRunning := func(r string) bool { return true }

	root, running, degraded := EvaluateCommandSchedulerState(cmd, rootResolver, checkRunning)
	if root != "/test/resolved/root" {
		t.Errorf("expected /test/resolved/root, got %s", root)
	}
	if !running {
		t.Errorf("expected running=true")
	}
	if !degraded {
		t.Errorf("expected degraded=true")
	}
}

func TestConfirm_TestEnvironment(t *testing.T) {
	// In test environments, Confirm always returns false to avoid hanging
	if Confirm("test prompt?") {
		t.Errorf("expected Confirm to return false in test environment")
	}
}

func TestEnforceSchedulerGuard(t *testing.T) {
	cmd := &cobra.Command{Use: "guard-test"}
	cmd.Flags().Bool("allow-degraded", false, "")

	// 1. Neither block nor warn returns nil without calling OnWarn.
	warned := false
	err := EnforceSchedulerGuard(cmd, SchedulerGuardConfig{
		ResolveRoot:   func(string) string { return "/root" },
		CheckRunning:  func(string) bool { return true },
		EvaluateGuard: func(running, allowDegraded bool) (bool, bool) { return false, false },
		BlockedMsg:    "blocked",
		OnWarn:        func(*cobra.Command) { warned = true },
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if warned {
		t.Fatalf("expected OnWarn not to be called when warn=false")
	}

	// 2. Warn invokes OnWarn and returns nil.
	err = EnforceSchedulerGuard(cmd, SchedulerGuardConfig{
		ResolveRoot:   func(string) string { return "/root" },
		CheckRunning:  func(string) bool { return false },
		EvaluateGuard: func(running, allowDegraded bool) (bool, bool) { return false, true },
		BlockedMsg:    "blocked",
		OnWarn:        func(*cobra.Command) { warned = true },
	})
	if err != nil {
		t.Fatalf("unexpected error on warn: %v", err)
	}
	if !warned {
		t.Fatalf("expected OnWarn to be called when warn=true")
	}

	// 3. Block returns formatted error (Confirm returns false under test binary).
	err = EnforceSchedulerGuard(cmd, SchedulerGuardConfig{
		ResolveRoot:   func(string) string { return "/root" },
		CheckRunning:  func(string) bool { return false },
		EvaluateGuard: func(running, allowDegraded bool) (bool, bool) { return true, false },
		BlockedMsg:    "scheduler daemon is not running; test blocked",
	})
	if err == nil || !strings.Contains(err.Error(), "scheduler daemon is not running; test blocked") {
		t.Fatalf("expected blocked error, got: %v", err)
	}
}
