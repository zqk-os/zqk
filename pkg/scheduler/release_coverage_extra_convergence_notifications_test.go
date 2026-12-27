package scheduler

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func healthLine(ts, fingerprint, outcome string) map[string]any {
	return map[string]any{
		KeyTimestamp:                ts,
		KeyBundleCommandFingerprint: fingerprint,
		KeyTestOutcome:              outcome,
	}
}

func TestReleaseCoverageExtraConvergenceSnapshot(t *testing.T) {
	empty := BuildTestBundleConvergenceSnapshot("", nil)
	if empty.DeltaAssessment != "unknown" || empty.ReadyForSessionCompletion || empty.TriggerQueuePending != -1 {
		t.Fatalf("empty snapshot = %+v", empty)
	}
	if !strings.Contains(strings.Join(empty.SessionCompletionBlockedReasons, "\n"), "no health data") {
		t.Errorf("empty snapshot reasons = %v", empty.SessionCompletionBlockedReasons)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	passing := BuildTestBundleConvergenceSnapshot("", []map[string]any{
		healthLine(now, "fp-pass", "pass"),
		{KeyTimestamp: now},
		healthLine(now, "fp-ok", "ok"),
	})
	if passing.DeltaAssessment != "neutral" || passing.PassCount != 2 || passing.LinesInWindow != 3 {
		t.Fatalf("passing snapshot = %+v", passing)
	}
	if passing.HealthWatermarkRFC3339 != now || passing.Heartbeat == nil || passing.Heartbeat.Stale {
		t.Errorf("passing heartbeat = %+v, watermark %q", passing.Heartbeat, passing.HealthWatermarkRFC3339)
	}
	if passing.PrimaryMeasurementOutcome == "" || passing.MeasurementOutcomeSchemaVersion != "1" {
		t.Errorf("primary measurement = %q schema %q", passing.PrimaryMeasurementOutcome, passing.MeasurementOutcomeSchemaVersion)
	}

	failing := BuildTestBundleConvergenceSnapshot("", []map[string]any{
		healthLine(now, "fp-fail", "test_fail"),
		healthLine(now, "fp-build", "build_fail"),
		healthLine(now, "fp-flake", "flake"),
		healthLine(now, "fp-timeout", "timeout"),
	})
	if failing.DeltaAssessment != "trending_away" || !failing.HadFailureInWindow {
		t.Fatalf("failing snapshot assessment = %q", failing.DeltaAssessment)
	}
	if failing.FailCount != 2 || failing.BuildFailCount != 1 || failing.FlakeCount != 1 {
		t.Errorf("failure counts fail=%d build=%d flake=%d", failing.FailCount, failing.BuildFailCount, failing.FlakeCount)
	}
	if len(failing.FailingFingerprintsNow) != 4 || len(failing.FlakingFingerprintsNow) != 1 || len(failing.BuildFailingFingerprintsNow) != 1 {
		t.Errorf("failing fingerprints = %v", failing.FailingFingerprintsNow)
	}
	if !strings.Contains(failing.NextActionHint, "flaking") {
		t.Errorf("flake hint = %q", failing.NextActionHint)
	}

	recovered := BuildTestBundleConvergenceSnapshot("", []map[string]any{
		healthLine(now, "fp-recovered", "fail"),
		healthLine(now, "fp-recovered", "pass"),
	})
	if recovered.HadFailureInWindow || len(recovered.FailingFingerprintsNow) != 0 || recovered.DeltaAssessment != "neutral" {
		t.Errorf("recovered snapshot = %+v", recovered)
	}

	ambiguous := BuildTestBundleConvergenceSnapshot("", []map[string]any{
		healthLine(now, "fp-ambiguous", "fail"),
		healthLine(now, "fp-ambiguous", "running"),
	})
	if !ambiguous.HadFailureInWindow || ambiguous.DeltaAssessment != "trending_toward" {
		t.Errorf("ambiguous snapshot = assessment %q, failure in window %v", ambiguous.DeltaAssessment, ambiguous.HadFailureInWindow)
	}

	buildOnly := BuildTestBundleConvergenceSnapshot("", []map[string]any{healthLine(now, "fp-build", "compile_fail")})
	if !strings.Contains(buildOnly.NextActionHint, "still failing") {
		t.Errorf("build failure hint = %q", buildOnly.NextActionHint)
	}

	stale := BuildTestBundleConvergenceSnapshot("", []map[string]any{
		healthLine("2020-01-01T00:00:00Z", "fp-old", "pass"),
	})
	if stale.Heartbeat == nil || !stale.Heartbeat.Stale {
		t.Errorf("old heartbeat = %+v", stale.Heartbeat)
	}
	if stale.ReadyForSessionCompletion {
		t.Error("stale snapshot is ready for completion")
	}

	root := t.TempDir()
	live := BuildTestBundleConvergenceSnapshot(root, []map[string]any{
		healthLine(now, "fp-live", "pass"),
		{
			objects.FieldKeyEventType: "verification_signal",
			"test_pattern":            "abcdefghijklmnopqrstuvwxyz0123",
		},
	})
	if live.FingerprintLatestOutcome["abcdefghijklmnopqrstuvwxyz0123"] != "running" {
		t.Errorf("verification signal outcome = %v", live.FingerprintLatestOutcome)
	}
}

func TestReleaseCoverageExtraFingerprintForPattern(t *testing.T) {
	if got := findFingerprintForPattern("", ""); got != "" {
		t.Errorf("empty pattern = %q", got)
	}
	direct := "0123456789abcdef0123456789abcdef"
	if got := findFingerprintForPattern("", direct); got != direct {
		t.Errorf("direct fingerprint = %q", got)
	}
	if got := findFingerprintForPattern("", "go test ./pkg/example"); got != FingerprintBundleCommand("go test ./pkg/example") {
		t.Errorf("computed fingerprint = %q", got)
	}

	root := t.TempDir()
	dir := filepath.Join(root, paths.ProcessDir, "scheduler_jobs", "bucket")
	if err := fileutil.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	quoted := "command: go test ./pkg/quoted\nbundle_command_fingerprint: \"quoted-fingerprint\"\n"
	plain := "command: go test ./pkg/plain\nbundle_command_fingerprint: plain-fingerprint\n"
	if err := fileutil.WriteFile(filepath.Join(dir, "quoted.yaml"), []byte(quoted), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "plain.yaml"), []byte(plain), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := findFingerprintForPattern(root, "go test ./pkg/quoted"); got != "quoted-fingerprint" {
		t.Errorf("quoted job fingerprint = %q", got)
	}
	if got := findFingerprintForPattern(root, "go test ./pkg/plain"); got != "plain-fingerprint" {
		t.Errorf("plain job fingerprint = %q", got)
	}
	if got := findFingerprintForPattern(root, "go test ./pkg/absent"); got != FingerprintBundleCommand("go test ./pkg/absent") {
		t.Errorf("absent job fingerprint = %q", got)
	}
}

func TestReleaseCoverageExtraJobNotifications(t *testing.T) {
	completed := CreateJobNotification("SCH-1", "test_bundle", "tests", notificationEventCompleted, PriorityLow, 2*time.Second, nil, map[string]any{
		objects.FieldKeyJobTitle: "Nightly bundle",
		"job_description":        "Runs unit tests\nsecond line",
	})
	if completed.Title != "Nightly bundle - Completed" || !strings.Contains(completed.Message, "completed in 2s") || !strings.Contains(completed.Message, "Runs unit tests") {
		t.Errorf("completed notification = %q / %q", completed.Title, completed.Message)
	}
	if strings.Contains(completed.Message, "second line") {
		t.Errorf("description was not truncated at newline: %q", completed.Message)
	}
	plainCompleted := CreateJobNotification("SCH-2", "job", "", notificationEventCompleted, PriorityLow, 0, nil, nil)
	if plainCompleted.Title != "Job Completed Successfully" || plainCompleted.Message != "Job SCH-2 completed" {
		t.Errorf("plain completed notification = %q / %q", plainCompleted.Title, plainCompleted.Message)
	}
	timed := CreateJobNotification("SCH-3", "job", "", notificationEventCompleted, PriorityLow, 1500*time.Millisecond, nil, nil)
	if !strings.Contains(timed.Message, "completed in 2s") {
		t.Errorf("timed notification = %q", timed.Message)
	}
	titled := CreateJobNotification("SCH-4", "job", "", notificationEventCompleted, PriorityLow, 0, nil, map[string]any{objects.FieldKeyJobTitle: "Quick"})
	if titled.Message != "Quick (SCH-4) completed" {
		t.Errorf("titled notification = %q", titled.Message)
	}

	failures := []string{"TestA", "TestB", "TestC", "TestD", "TestE", "TestF"}
	testFailure := CreateJobNotification("SCH-5", "test_bundle", "tests", notificationEventFailed, PriorityCritical, time.Second, errors.New("ignored"), map[string]any{
		"is_test_failure":        true,
		objects.FieldKeyJobTitle: "Bundle",
		KeyTestFailures:          failures,
		KeyTestSummary:           map[string]any{"total_tests": 10, "passed_tests": 4, "failed_tests": 6, "skipped_tests": 0},
	})
	if testFailure.Title != "Bundle - Tests Failed" || testFailure.Error != nil || testFailure.Priority != PriorityCritical {
		t.Errorf("test failure notification = %+v", testFailure)
	}
	for _, want := range []string{"6 test(s) failed", "4 passed, 6 failed", "- TestA", "and 1 more"} {
		if !strings.Contains(testFailure.Message, want) {
			t.Errorf("test failure message missing %q: %q", want, testFailure.Message)
		}
	}
	jsonFailures := CreateJobNotification("SCH-6", "test_bundle", "", notificationEventFailed, PriorityLow, 0, nil, map[string]any{
		"is_test_failure": true,
		KeyTestFailures:   []any{"TestJSON", 4},
	})
	if jsonFailures.Title != "Test Bundle - Tests Failed" || !strings.Contains(jsonFailures.Message, "TestJSON") || jsonFailures.Priority != PriorityMedium {
		t.Errorf("JSON failure notification = %+v", jsonFailures)
	}
	unparsed := CreateJobNotification("SCH-7", "test_bundle", "", notificationEventFailed, PriorityMedium, 0, nil, map[string]any{
		"is_test_failure":        true,
		objects.FieldKeyJobTitle: "Unparsed",
	})
	if !strings.Contains(unparsed.Message, "Unable to parse test output") {
		t.Errorf("unparsed failure message = %q", unparsed.Message)
	}
	unparsedPlain := CreateJobNotification("SCH-8", "test_bundle", "", notificationEventFailed, PriorityMedium, 0, nil, map[string]any{"is_test_failure": true})
	if !strings.Contains(unparsedPlain.Message, "Test bundle SCH-8 ran successfully") {
		t.Errorf("unparsed plain failure message = %q", unparsedPlain.Message)
	}

	failed := CreateJobNotification("SCH-9", "job", "", notificationEventFailed, PriorityLow, 0, errors.New("boom"), map[string]any{
		objects.FieldKeyJobTitle: "Deploy",
		"job_description":        strings.Repeat("d", 120),
	})
	if failed.Title != "Deploy - Failed" || !strings.Contains(failed.Message, "failed: boom") || !strings.Contains(failed.Message, "...") || failed.Priority != PriorityMedium {
		t.Errorf("failed notification = %+v", failed)
	}
	failedPlain := CreateJobNotification("SCH-10", "job", "", notificationEventFailed, NotificationPriority("unknown"), 0, nil, nil)
	if failedPlain.Title != "Job Failed" || failedPlain.Message != "Job SCH-10 failed" || failedPlain.Priority != PriorityMedium {
		t.Errorf("plain failed notification = %+v", failedPlain)
	}
	failedError := CreateJobNotification("SCH-11", "job", "", notificationEventFailed, PriorityHigh, 0, errors.New("timeout"), nil)
	if failedError.Message != "Job SCH-11 failed: timeout" || failedError.Priority != PriorityHigh {
		t.Errorf("failed notification with error = %+v", failedError)
	}
	failedTitle := CreateJobNotification("SCH-12", "job", "", notificationEventFailed, PriorityHigh, 0, nil, map[string]any{objects.FieldKeyJobTitle: "Sync"})
	if failedTitle.Message != "Sync (SCH-12) failed" {
		t.Errorf("titled failure = %q", failedTitle.Message)
	}

	status := CreateJobNotification("SCH-13", "job", "", notificationEventStatusUpdate, PriorityLow, 0, nil, map[string]any{objects.FieldKeyStatus: "running"})
	if status.Title != "Job Status Update" || status.Message != "Job SCH-13 status: running" {
		t.Errorf("status notification = %q / %q", status.Title, status.Message)
	}
	statusPlain := CreateJobNotification("SCH-14", "job", "", notificationEventStatusUpdate, PriorityLow, 0, nil, nil)
	if statusPlain.Message != "Job SCH-14 status updated" {
		t.Errorf("plain status notification = %q", statusPlain.Message)
	}
	other := CreateJobNotification("SCH-15", "job", "", "custom", PriorityLow, 0, nil, nil)
	if other.Title != "Job Notification" || other.Message != "Job SCH-15: custom" {
		t.Errorf("custom notification = %q / %q", other.Title, other.Message)
	}

	if strutil.FormatDurationRoundedSeconds(250*time.Millisecond) != "250ms" || strutil.FormatDurationRoundedSeconds(90*time.Second) != "1m30s" {
		t.Errorf("duration formatting = %q, %q", strutil.FormatDurationRoundedSeconds(250*time.Millisecond), strutil.FormatDurationRoundedSeconds(90*time.Second))
	}
	if truncateNotificationDescription("short") != "short" {
		t.Error("short description changed")
	}
}
