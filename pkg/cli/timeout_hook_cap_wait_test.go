package cli

import (
	"context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestTimeoutHook_AgentCapWaitBuiltinDefaultsWithoutConfigFile(t *testing.T) {
	// Run from a temp dir with no config/command_timeouts.yaml (simulating a consumer repo).
	t.Chdir(t.TempDir())

	hook := NewTimeoutHook()
	hook.SetEnabled(true)
	hook.SetMaxTimeout(4 * time.Hour)

	normalized := hook.normalizeCommand("zqk", []string{"agent", "cap", "wait", "--format", "json"})

	if got := hook.getTimeoutForCommand(normalized, nil); got != agentCapWaitDefaultTimeout {
		t.Fatalf("getTimeoutForCommand = %v, want %v", got, agentCapWaitDefaultTimeout)
	}
	if !hook.isChildMaxTimeoutExempt(normalized, false) {
		t.Fatal("expected agent cap wait to be exempt from 2m childMaxTimeout without --timeout")
	}
	if !hook.isChildMaxTimeoutExempt(normalized, true) {
		t.Fatal("expected agent cap wait to be exempt from 2m childMaxTimeout with explicit --timeout")
	}
	if got := hook.getIdleShutdownDuration(normalized, 10*time.Second); got != agentCapWaitDefaultIdleShutdown {
		t.Fatalf("getIdleShutdownDuration = %v, want %v (must not fall back to 10s)", got, agentCapWaitDefaultIdleShutdown)
	}
}

func TestTimeoutHook_WrapCommandWithContext_AgentCapWaitNotClippedTo2m(t *testing.T) {
	t.Chdir(t.TempDir())

	tests := []struct {
		name           string
		args           []string
		wantNoDeadline bool
		minRemaining   time.Duration
		maxRemaining   time.Duration
	}{
		{
			name:         "default_no_timeout_flag_not_clipped_to_2m",
			args:         []string{"agent", "cap", "wait"},
			minRemaining: 3*time.Hour + 55*time.Minute,
			maxRemaining: 4*time.Hour + 5*time.Second,
		},
		{
			name:         "explicit_8m_timeout_honored",
			args:         []string{"agent", "cap", "wait", "--timeout", "8m"},
			minRemaining: 7*time.Minute + 50*time.Second,
			maxRemaining: 8*time.Minute + 5*time.Second,
		},
		{
			name:         "explicit_equals_30m_timeout_honored",
			args:         []string{"agent", "cap", "wait", "--timeout=30m"},
			minRemaining: 29*time.Minute + 50*time.Second,
			maxRemaining: 30*time.Minute + 5*time.Second,
		},
		{
			name:           "explicit_zero_timeout_disables_deadline",
			args:           []string{"agent", "cap", "wait", "--timeout", "0"},
			wantNoDeadline: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hook := NewTimeoutHook()
			hook.SetEnabled(true)

			ctx := pkgctx.NewSystemContext()
			var sawDeadline time.Time
			var hasDeadline bool

			err := hook.WrapCommandWithContext(ctx, "zqk", tc.args, nil, func(execCtx context.Context) error {
				sawDeadline, hasDeadline = execCtx.Deadline()
				return nil
			})
			if err != nil {
				t.Fatalf("WrapCommandWithContext(%v) returned error: %v", tc.args, err)
			}
			if tc.wantNoDeadline {
				if hasDeadline {
					t.Fatalf("expected no deadline for %v, got %v", tc.args, time.Until(sawDeadline))
				}
				return
			}
			if !hasDeadline {
				t.Fatalf("expected execCtx to have a deadline for %v", tc.args)
			}
			remaining := time.Until(sawDeadline)
			if remaining < tc.minRemaining || remaining > tc.maxRemaining {
				t.Fatalf("deadline remaining for %v = %v, want in [%v, %v]", tc.args, remaining, tc.minRemaining, tc.maxRemaining)
			}
		})
	}
}
