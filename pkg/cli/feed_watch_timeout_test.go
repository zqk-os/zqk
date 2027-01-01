package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestFeedWatch_TimeoutExemptionAndExplicitTimeout(t *testing.T) {
	for _, withConfig := range []bool{false, true} {
		mode := "builtin_rule"
		if withConfig {
			mode = "config_rule"
		}
		t.Run(mode, func(t *testing.T) {
			setupFeedServeTimeoutRepoFixture(t, withConfig)

			hook := NewTimeoutHook()
			hook.SetEnabled(true)

			watchNorm := hook.normalizeCommand("zqk", []string{"feed", "watch", "--no-daemon", "--agent-id", "seat-1", "--once", "--auto-ack", "--timeout", "30m"})
			if !isDaemonCommand(watchNorm) {
				t.Fatalf("expected %q to be classified as a daemon command", watchNorm)
			}
			if !hook.isChildMaxTimeoutExempt(watchNorm, true) {
				t.Fatalf("expected %q to be child-max-timeout exempt with explicit --timeout", watchNorm)
			}
			if idle := hook.getIdleShutdownDuration(watchNorm, 10*time.Second); idle != 4*time.Hour {
				t.Fatalf("idle shutdown = %v, want 4h", idle)
			}

			for _, cmdArgs := range [][]string{
				{"feed", "steer", "--agent-id", "a", "--to-agent-id", "b", "--message", "hi", "--await-peer-ack"},
				{"feed", "wake", "--agent-id", "a", "--to-agent-id", "b", "--message", "hi", "--await-peer-ack"},
			} {
				norm := hook.normalizeCommand("zqk", cmdArgs)
				if hook.isChildMaxTimeoutExempt(norm, false) {
					t.Fatalf("expected %q NOT to be child-max-timeout exempt without explicit --timeout", norm)
				}
				if !hook.isChildMaxTimeoutExempt(norm, true) {
					t.Fatalf("expected %q to be child-max-timeout exempt with explicit --timeout", norm)
				}
			}

			cases := []struct {
				name           string
				args           []string
				wantNoDeadline bool
				minRemaining   time.Duration
				maxRemaining   time.Duration
			}{
				{
					name:           "default_no_timeout_runs_indefinitely",
					args:           []string{"feed", "watch", "--agent-id", "seat-1"},
					wantNoDeadline: true,
				},
				{
					name:           "explicit_zero_timeout_runs_indefinitely",
					args:           []string{"feed", "watch", "--agent-id", "seat-1", "--timeout", "0"},
					wantNoDeadline: true,
				},
				{
					name:         "explicit_30m_timeout_not_capped_at_2m",
					args:         []string{"feed", "watch", "--no-daemon", "--agent-id", "seat-1", "--once", "--auto-ack", "--timeout", "30m"},
					minRemaining: 29*time.Minute + 50*time.Second,
					maxRemaining: 30*time.Minute + 15*time.Second,
				},
				{
					name:         "explicit_55m_timeout_not_capped_at_2m",
					args:         []string{"feed", "watch", "--no-daemon", "--agent-id", "seat-1", "--once", "--auto-ack", "--timeout", "55m"},
					minRemaining: 54*time.Minute + 50*time.Second,
					maxRemaining: 55*time.Minute + 15*time.Second,
				},
				{
					name:         "agent_feed_watch_explicit_30m_not_capped_at_2m",
					args:         []string{"agent", "feed", "watch", "--once", "--timeout=30m"},
					minRemaining: 29*time.Minute + 50*time.Second,
					maxRemaining: 30*time.Minute + 15*time.Second,
				},
				{
					name:         "feed_steer_await_peer_ack_explicit_10m_not_capped_at_2m",
					args:         []string{"feed", "steer", "--agent-id", "a", "--to-agent-id", "b", "--message", "hi", "--await-peer-ack", "--timeout", "10m"},
					minRemaining: 9*time.Minute + 50*time.Second,
					maxRemaining: 10*time.Minute + 5*time.Second,
				},
				{
					name:         "feed_wake_await_peer_ack_explicit_10m_not_capped_at_2m",
					args:         []string{"feed", "wake", "--agent-id", "a", "--to-agent-id", "b", "--message", "hi", "--await-peer-ack", "--timeout", "10m"},
					minRemaining: 9*time.Minute + 50*time.Second,
					maxRemaining: 10*time.Minute + 5*time.Second,
				},
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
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
						t.Fatalf("expected execCtx deadline for %v", tc.args)
					}
					remaining := time.Until(sawDeadline)
					if remaining < tc.minRemaining || remaining > tc.maxRemaining {
						t.Fatalf("deadline remaining for %v = %v, want in [%v, %v]", tc.args, remaining, tc.minRemaining, tc.maxRemaining)
					}
				})
			}
		})
	}
}

func TestFeedWatch_OuterSlackPrevents124RaceOnRequestedTimeout(t *testing.T) {
	setupFeedServeTimeoutRepoFixture(t, false)

	hook := NewTimeoutHook()
	hook.SetEnabled(true)

	ctx := pkgctx.NewSystemContext()
	var sawDeadline time.Time
	var hasDeadline bool
	err := hook.WrapCommandWithContext(ctx, "zqk", []string{"feed", "watch", "--no-daemon", "--agent-id", "seat-1", "--once", "--timeout", "50ms"}, nil, func(execCtx context.Context) error {
		sawDeadline, hasDeadline = execCtx.Deadline()
		return nil
	})
	if err != nil {
		t.Fatalf("WrapCommandWithContext returned error: %v", err)
	}
	if !hasDeadline {
		t.Fatal("expected outer deadline on execCtx")
	}
	// Outer hook deadline must include slack beyond the requested 50ms so feed watch's
	// inner --timeout expires first with its distinct exit code instead of racing with 124.
	if remaining := time.Until(sawDeadline); remaining < 2*time.Second {
		t.Fatalf("outer deadline remaining = %v, expected >= 2s slack beyond 50ms", remaining)
	}

	// Verify command cap still returns CommandTimeoutError (exit 124) when outer hook expires.
	release := make(chan struct{})
	defer close(release)
	capErr := hook.WrapCommandWithContext(ctx, "zqk", []string{"system", "status", "--timeout", "30ms"}, nil, func(execCtx context.Context) error {
		select {
		case <-execCtx.Done():
			return execCtx.Err()
		case <-release:
			return nil
		}
	})
	var cte *CommandTimeoutError
	if !errors.As(capErr, &cte) || cte.ExitCode() != 124 {
		t.Fatalf("expected *CommandTimeoutError with exit 124, got %T (%v)", capErr, capErr)
	}
}
