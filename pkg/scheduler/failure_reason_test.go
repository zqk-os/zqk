package scheduler

import (
	"errors"
	"testing"
	"time"
)

func TestClassifyFailureReason(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		errMsg string
		want   string
	}{
		{name: "empty", errMsg: "", want: FailureReasonNone},
		{name: "whitespace_only", errMsg: "   \t\n ", want: FailureReasonNone},
		{name: "exit_status_3", errMsg: "command failed after 1 attempts: exit status 3", want: FailureReasonWarningsOnly},
		{name: "exit_code_3", errMsg: "system check returned exit code 3 (2 non-blocking warnings)", want: FailureReasonWarningsOnly},
		{name: "unknown_flag", errMsg: "Error: unknown flag: --nonexistent", want: FailureReasonUnknownFlag},
		{name: "unknown_shorthand_flag", errMsg: "Error: unknown shorthand flag: 'z' in -z", want: FailureReasonUnknownFlag},
		{name: "cap_refused_glossary", errMsg: "glossary cap exceeded: 1500/1500 objects", want: FailureReasonCapRefused},
		{name: "cap_refused_governor", errMsg: "governor refused execution: budget exceeded", want: FailureReasonCapRefused},
		{name: "timeout_deadline", errMsg: "context deadline exceeded after 540s", want: FailureReasonTimeout},
		{name: "timeout_stuck_drain", errMsg: "stuck_job_drain: exceeded max_runtime", want: FailureReasonTimeout},
		{name: "generic_command_error", errMsg: "command failed after 1 attempts: exit status 1", want: FailureReasonCommandError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyFailureReason(tc.errMsg)
			if got != tc.want {
				t.Errorf("ClassifyFailureReason(%q) = %q, want %q", tc.errMsg, got, tc.want)
			}
		})
	}
}

func TestActivityCache_FailureStreakAndReasonClass(t *testing.T) {
	t.Parallel()

	cache := NewActivityCache()
	defer cache.Stop()

	cache.UpdateEvent("SCH-TEST", "scheduler_job_failed", time.Second, errors.New("exit status 3"))
	entry, ok := cache.GetEntry("SCH-TEST")
	if !ok {
		t.Fatalf("expected entry for SCH-TEST")
	}
	if entry.FailureStreak != 1 {
		t.Errorf("FailureStreak = %d, want 1", entry.FailureStreak)
	}
	if entry.LastFailureReasonClass != FailureReasonWarningsOnly {
		t.Errorf("LastFailureReasonClass = %q, want %q", entry.LastFailureReasonClass, FailureReasonWarningsOnly)
	}

	cache.UpdateEvent("SCH-TEST", "scheduler_job_failed", time.Second, errors.New("unknown flag: --oops"))
	entry, _ = cache.GetEntry("SCH-TEST")
	if entry.FailureStreak != 2 {
		t.Errorf("FailureStreak = %d, want 2", entry.FailureStreak)
	}
	if entry.LastFailureReasonClass != FailureReasonUnknownFlag {
		t.Errorf("LastFailureReasonClass = %q, want %q", entry.LastFailureReasonClass, FailureReasonUnknownFlag)
	}

	cache.UpdateEvent("SCH-TEST", "scheduler_job_completed", time.Second, nil)
	entry, _ = cache.GetEntry("SCH-TEST")
	if entry.FailureStreak != 0 {
		t.Errorf("FailureStreak after success = %d, want 0", entry.FailureStreak)
	}
	if entry.LastFailureReasonClass != FailureReasonNone {
		t.Errorf("LastFailureReasonClass after success = %q, want %q", entry.LastFailureReasonClass, FailureReasonNone)
	}
}
