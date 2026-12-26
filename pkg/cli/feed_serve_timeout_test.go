package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupFeedServeTimeoutRepoFixture(t *testing.T, withConfig bool) {
	t.Helper()
	t.Setenv(zqkenv.IsParentZqk().Name(), "")
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")

	tmpDir := t.TempDir()
	if withConfig {
		cfgSrc := filepath.Join("..", "..", "config", paths.CommandTimeoutsConfigFile)
		data, err := fileutil.ReadFile(cfgSrc)
		if err != nil {
			t.Fatalf("read %s: %v", cfgSrc, err)
		}
		cfgDst := filepath.Join(tmpDir, paths.ConfigDir, paths.CommandTimeoutsConfigFile)
		if err := fileutil.EnsureDir(filepath.Dir(cfgDst)); err != nil {
			t.Fatalf("EnsureDir config: %v", err)
		}
		if err := fileutil.WriteStandardFile(cfgDst, data); err != nil {
			t.Fatalf("write config: %v", err)
		}
		if err := fileutil.EnsureDir(filepath.Join(tmpDir, paths.ProjectDataDir)); err != nil {
			t.Fatalf("EnsureDir .zqk: %v", err)
		}
	}
	t.Chdir(tmpDir)
}

func TestFeedServe_TimeoutExemptionAndExplicitTimeout(t *testing.T) {
	for _, withConfig := range []bool{false, true} {
		mode := "builtin_rule"
		if withConfig {
			mode = "config_rule"
		}
		t.Run(mode, func(t *testing.T) {
			setupFeedServeTimeoutRepoFixture(t, withConfig)

			hook := NewTimeoutHook()
			hook.SetEnabled(true)

			normalized := hook.normalizeCommand("zqk", []string{"feed", "serve", "--listen", "127.0.0.1:8787"})
			if !isDaemonCommand(normalized) {
				t.Fatalf("expected %q to be classified as a daemon command", normalized)
			}
			if !hook.isChildMaxTimeoutExempt(normalized, false) {
				t.Fatalf("expected %q to be child-max-timeout exempt without --timeout", normalized)
			}
			if !hook.isChildMaxTimeoutExempt(normalized, true) {
				t.Fatalf("expected %q to be child-max-timeout exempt with explicit --timeout", normalized)
			}
			if idle := hook.getIdleShutdownDuration(normalized, 10*time.Second); idle != 4*time.Hour {
				t.Fatalf("idle shutdown = %v, want 4h", idle)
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
					args:           []string{"feed", "serve", "--listen", "127.0.0.1:8787"},
					wantNoDeadline: true,
				},
				{
					name:           "explicit_zero_timeout_runs_indefinitely",
					args:           []string{"feed", "serve", "--timeout", "0"},
					wantNoDeadline: true,
				},
				{
					name:         "explicit_24h_timeout_not_clipped_to_2m_or_4h",
					args:         []string{"feed", "serve", "--timeout", "24h"},
					minRemaining: 23*time.Hour + 55*time.Minute,
					maxRemaining: 24*time.Hour + 5*time.Second,
				},
				{
					name:         "agent_feed_serve_explicit_24h_honored",
					args:         []string{"agent", "feed", "serve", "--timeout=24h"},
					minRemaining: 23*time.Hour + 55*time.Minute,
					maxRemaining: 24*time.Hour + 5*time.Second,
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

func TestFeedServe_TimeoutNegativeBoundaries(t *testing.T) {
	setupFeedServeTimeoutRepoFixture(t, false)

	t.Run("explicit_short_timeout_enforced_with_exit_124", func(t *testing.T) {
		hook := NewTimeoutHook()
		hook.SetEnabled(true)

		release := make(chan struct{})
		defer close(release)

		ctx := pkgctx.NewSystemContext()
		err := hook.WrapCommandWithContext(ctx, "zqk", []string{"feed", "serve", "--timeout", "40ms"}, nil, func(execCtx context.Context) error {
			select {
			case <-execCtx.Done():
				return execCtx.Err()
			case <-release:
				return nil
			}
		})
		if err == nil {
			t.Fatal("expected CommandTimeoutError for expired explicit --timeout, got nil")
		}
		var cte *CommandTimeoutError
		if !errors.As(err, &cte) {
			t.Fatalf("expected *CommandTimeoutError, got %T (%v)", err, err)
		}
		if cte.ExitCode() != 124 || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected timeout error details: exit=%d err=%v", cte.ExitCode(), err)
		}
	})

	t.Run("non_exempt_command_still_capped_at_2m", func(t *testing.T) {
		hook := NewTimeoutHook()
		hook.SetEnabled(true)

		res := timeoutResolution{duration: 5 * time.Minute, source: timeoutSourceExplicitFlag}
		capped := hook.applyChildMaxTimeoutCap("zqk system status", []string{"system", "status", "--timeout", "5m"}, res, true)
		if capped.duration != 2*time.Minute || capped.source != timeoutSourceChildMaxCap {
			t.Fatalf("expected non-exempt command to remain capped at 2m, got %v (%s)", capped.duration, capped.source)
		}
	})

	t.Run("invalid_timeout_values_rejected", func(t *testing.T) {
		for _, bad := range []string{"", "-5s", "not-a-duration"} {
			if d, ok := parseTimeoutValue(bad); ok || d != 0 {
				t.Errorf("parseTimeoutValue(%q) = (%v, %v), want (0, false)", bad, d, ok)
			}
		}
		if strings.Contains(strings.Join(otherDaemonCommands, ","), "system status") {
			t.Fatal("unexpected non-daemon command in otherDaemonCommands")
		}
	})
}
