package cli

import (
	"context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestTimeoutHook_ParseTimeoutFlag_Variants(t *testing.T) {
	hook := NewTimeoutHook()

	tests := []struct {
		name        string
		args        []string
		wantTimeout time.Duration
		wantSet     bool
	}{
		{name: "separate duration", args: []string{"agent", "execute", "--timeout", "150s"}, wantTimeout: 150 * time.Second, wantSet: true},
		{name: "equals duration", args: []string{"agent", "execute", "--timeout=150s"}, wantTimeout: 150 * time.Second, wantSet: true},
		{name: "separate integer seconds", args: []string{"agent", "execute", "--timeout", "180"}, wantTimeout: 180 * time.Second, wantSet: true},
		{name: "equals integer seconds", args: []string{"agent", "execute", "--timeout=180"}, wantTimeout: 180 * time.Second, wantSet: true},
		{name: "explicit zero disables", args: []string{"agent", "execute", "--timeout", "0"}, wantTimeout: 0, wantSet: true},
		{name: "equals zero disables", args: []string{"agent", "execute", "--timeout=0"}, wantTimeout: 0, wantSet: true},
		{name: "unset", args: []string{"agent", "execute", "--prompt", "hi"}, wantTimeout: 0, wantSet: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, set := hook.parseTimeoutFlag(nil, tc.args)
			if got != tc.wantTimeout || set != tc.wantSet {
				t.Fatalf("parseTimeoutFlag(%v) = (%v, %v), want (%v, %v)", tc.args, got, set, tc.wantTimeout, tc.wantSet)
			}
		})
	}
}

func TestTimeoutHook_AgentExecuteBuiltinDefaultsWithoutConfigFile(t *testing.T) {
	// Run from a temp dir with no config/command_timeouts.yaml (simulating a consumer repo).
	origDir := t.TempDir()
	t.Chdir(origDir)

	hook := NewTimeoutHook()
	hook.SetEnabled(true)
	hook.SetMaxTimeout(4 * time.Hour)

	normalized := hook.normalizeCommand("zqk", []string{"agent", "execute", "--prompt", "hello"})

	if got := hook.getTimeoutForCommand(normalized, nil); got != agentExecuteDefaultTimeout {
		t.Fatalf("getTimeoutForCommand = %v, want %v", got, agentExecuteDefaultTimeout)
	}
	if !hook.isChildMaxTimeoutExempt(normalized, false) {
		t.Fatal("expected agent execute to be exempt from 2m childMaxTimeout even without command_timeouts.yaml")
	}
	if got := hook.getIdleShutdownDuration(normalized, 10*time.Second); got != agentExecuteDefaultIdleShutdown {
		t.Fatalf("getIdleShutdownDuration = %v, want %v (must not fall back to 10s)", got, agentExecuteDefaultIdleShutdown)
	}
}

func TestTimeoutHook_WrapCommandWithContext_RespectsExplicitTimeout(t *testing.T) {
	t.Chdir(t.TempDir())

	hook := NewTimeoutHook()
	hook.SetEnabled(true)

	ctx := pkgctx.NewSystemContext()
	var sawDeadline time.Time
	var hasDeadline bool

	err := hook.WrapCommandWithContext(ctx, "zqk", []string{"agent", "execute", "--timeout=150s"}, nil, func(execCtx context.Context) error {
		sawDeadline, hasDeadline = execCtx.Deadline()
		return nil
	})
	if err != nil {
		t.Fatalf("WrapCommandWithContext returned error: %v", err)
	}
	if !hasDeadline {
		t.Fatal("expected execCtx to have a deadline")
	}
	remaining := time.Until(sawDeadline)
	if remaining < 140*time.Second || remaining > 151*time.Second {
		t.Fatalf("expected deadline ~150s from now (not clamped to 2m or 10s), got %v", remaining)
	}
}

func TestTimeoutHook_OpsLevelUpBuiltinDefaultsWithoutConfigFile_GH2733(t *testing.T) {
	// Run from a temp dir with no config/command_timeouts.yaml (simulating a consumer repo).
	t.Chdir(t.TempDir())

	hook := NewTimeoutHook()
	hook.SetEnabled(true)
	hook.SetMaxTimeout(4 * time.Hour)

	normalized := hook.normalizeCommand("zqk", []string{"ops", "level-up", "ASK-SAMPLE-1"})

	if got := hook.getTimeoutForCommand(normalized, nil); got != opsLevelUpDefaultTimeout {
		t.Fatalf("getTimeoutForCommand = %v, want %v", got, opsLevelUpDefaultTimeout)
	}
	if !hook.isChildMaxTimeoutExempt(normalized, false) {
		t.Fatal("expected ops level-up to be exempt from 2m childMaxTimeout even without command_timeouts.yaml")
	}
	if got := hook.getIdleShutdownDuration(normalized, 10*time.Second); got != opsLevelUpDefaultIdleShutdown {
		t.Fatalf("getIdleShutdownDuration = %v, want %v (must not fall back to 10s)", got, opsLevelUpDefaultIdleShutdown)
	}
}
