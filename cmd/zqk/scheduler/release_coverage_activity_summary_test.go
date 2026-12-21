package scheduler

import (
	"strings"
	"testing"
	"time"
)

func TestReleaseCoverageBuildJobActivitySummaries(t *testing.T) {
	ref := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	events := []jobActivityEvent{
		{JobID: "SCH-old", EventType: schedulerJobStartedEvent, CreatedAt: ref.Add(-3 * time.Hour).Format(time.RFC3339)},
		{JobID: "SCH-new", EventType: schedulerJobStartedEvent, CreatedAt: ref.Add(-30 * time.Minute).Format(time.RFC3339)},
		{JobID: "SCH-new", EventType: schedulerJobCompletedEvent, CreatedAt: ref.Add(-20 * time.Minute).Format(time.RFC3339)},
		{JobID: "SCH-new", EventType: schedulerJobFailedEvent, CreatedAt: ref.Add(-10 * time.Minute).Format(time.RFC3339)},
		{JobID: "SCH-new", EventType: schedulerJobStartedEvent, CreatedAt: ref.Add(-40 * time.Minute).Format(time.RFC3339)},
		{JobID: "SCH-bad", EventType: schedulerJobStartedEvent, CreatedAt: "not-a-time"},
	}
	rows := buildJobActivitySummaries(events, 0, ref)
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	if rows[0].JobID != "SCH-new" || rows[1].JobID != "SCH-old" {
		t.Fatalf("rows are not ordered by latest activity: %+v", rows)
	}
	if rows[0].StartedRFC3339 == "" || rows[0].CompletedRFC3339 == "" || rows[0].FailedRFC3339 == "" {
		t.Fatalf("SCH-new is missing stage timestamps: %+v", rows[0])
	}
	if rows[0].StartedHuman == "" || rows[0].LastActivityHuman == "" {
		t.Fatalf("SCH-new is missing relative ages: %+v", rows[0])
	}
	if rows[1].CompletedRFC3339 != "" {
		t.Fatalf("SCH-old unexpectedly has completion: %+v", rows[1])
	}

	limited := buildJobActivitySummaries(events, 1, ref)
	if len(limited) != 1 || limited[0].JobID != "SCH-new" {
		t.Fatalf("limited rows = %+v", limited)
	}
	if got := buildJobActivitySummaries(nil, 5, time.Time{}); len(got) != 0 {
		t.Fatalf("empty events produced %+v", got)
	}

	if got := formatRelativeAge(time.Time{}, ref); got != "—" {
		t.Errorf("zero time age = %q", got)
	}
	if got := formatRelativeAge(ref, ref); got != "just now" {
		t.Errorf("current time age = %q", got)
	}
	if got := formatRelativeAge(ref.Add(-2*time.Minute), ref); !strings.HasSuffix(got, " ago") {
		t.Errorf("past time age = %q", got)
	}

	var buf strings.Builder
	outputRecentJobSummaryTableToBuffer(&buf, events, ref, 0)
	if !strings.Contains(buf.String(), "SCH-new") {
		t.Errorf("summary table missing SCH-new:\n%s", buf.String())
	}
	buf.Reset()
	outputRecentJobSummaryTableToBuffer(&buf, nil, ref, 5)
	if buf.Len() != 0 {
		t.Errorf("empty summary table = %q", buf.String())
	}
}
