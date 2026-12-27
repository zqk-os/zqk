package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// notifDecomCapture records notifications instead of displaying them.
type notifDecomCapture struct {
	NotificationContextInterface
	got []*JobNotification
}

func (c *notifDecomCapture) Notify(n *JobNotification) { c.got = append(c.got, n) }

func TestNotifDecom_FailingTestCommandUsesExecutionFailureNotification(t *testing.T) {
	capture := &notifDecomCapture{}
	h := &RunWrapperHandler{logger: notifDecomLogger(), projectRoot: t.TempDir(), notificationContext: capture}
	job := &ScheduledJob{
		ID: "SCH-notif-decom-rw", JobType: JobTypeRunWrapper, Title: "Unit tests",
		Command: "go", CommandArgs: []string{"test", "./..."},
	}

	h.runWrapperNotifyExhaustedFailure(context.Background(), job, "go test ./...", 0, 0, time.Second,
		"--- FAIL: TestA", errors.New("exit status 1"), "exit_status", "exit code 1", 1, 30,
		[]string{"TestA", "TestB"}, map[string]any{runWrapperFieldTotalTests: 2})

	if len(capture.got) != 1 {
		t.Fatalf("notifications = %d, want 1", len(capture.got))
	}
	n := capture.got[0]
	if n.Title != "Unit tests - Failed" || n.Error == nil || n.Error.Error() != "exit status 1" || n.Priority != PriorityHigh {
		t.Fatalf("notification = %+v, want ordinary failure with real error", n)
	}
	if !strings.Contains(n.Message, "Unit tests (SCH-notif-decom-rw) failed: exit status 1") {
		t.Fatalf("message = %q", n.Message)
	}
	for _, banned := range []string{"Test Bundle", "test bundle", "Tests Failed"} {
		if strings.Contains(n.Title+n.Message, banned) {
			t.Fatalf("notification still carries %q: %q / %q", banned, n.Title, n.Message)
		}
	}
	for _, key := range []string{"is_test_failure", KeyTestFailures, KeyTestSummary} {
		if _, ok := n.Metadata[key]; ok {
			t.Fatalf("notification metadata still sets %q: %v", key, n.Metadata)
		}
	}
}
