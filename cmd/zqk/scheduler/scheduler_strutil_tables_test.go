package scheduler

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

var pinActivityRef = time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)

const pinLongJobID = "SCH-1798363097501313000-25f8850d-overflow"

func setActivityCompact(t *testing.T, compact bool) {
	t.Helper()
	prev := activityOutputCompact
	activityOutputCompact = compact
	t.Cleanup(func() { activityOutputCompact = prev })
}

func pinRule() string {
	return strings.Repeat("-", effTableWidth()) + "\n"
}

func pinAgo(d time.Duration) string {
	return pinActivityRef.Add(-d).Format(time.RFC3339)
}

func renderActivity(fn func(*strings.Builder)) string {
	var b strings.Builder
	fn(&b)
	return b.String()
}

func TestActivityTables_RecentJobSummaryPinned(t *testing.T) {
	events := []jobActivityEvent{
		{JobID: "SCH-a", EventType: schedulerJobStartedEvent, CreatedAt: pinAgo(2 * time.Hour)},
		{JobID: "SCH-a", EventType: schedulerJobCompletedEvent, CreatedAt: pinAgo(90 * time.Minute)},
		{JobID: pinLongJobID, EventType: schedulerJobFailedEvent, CreatedAt: pinAgo(72 * time.Hour)},
	}
	for _, compact := range []bool{false, true} {
		setActivityCompact(t, compact)
		line := func(cells ...any) string {
			return fmt.Sprintf("%-*s %-*s %-*s %-*s %-*s\n", append([]any{effColJobID()}, cells...)...)
		}
		want := "Recent jobs (one row per job; relative ages vs snapshot time):\n" + pinRule() +
			line("Job ID", activityColHumanRel, "Started", activityColHumanRel, "Completed", activityColHumanRel, "Failed", activityColHumanRel, "Last activity") +
			pinRule() +
			line("SCH-a", activityColHumanRel, "2h ago", activityColHumanRel, "2h ago", activityColHumanRel, "—", activityColHumanRel, "2h ago") +
			line(truncatePin(pinLongJobID, effColJobID()), activityColHumanRel, "—", activityColHumanRel, "—", activityColHumanRel, "3d ago", activityColHumanRel, "3d ago") +
			"\n"
		require.Equal(t, want, renderActivity(func(b *strings.Builder) { outputRecentJobSummaryTableToBuffer(b, events, pinActivityRef, 0) }))
	}
}

func truncatePin(s string, width int) string {
	if len([]rune(s)) <= width {
		return s
	}
	return string([]rune(s)[:width-3]) + "..."
}

func TestActivityTables_MissedAndStuckPinned(t *testing.T) {
	missed := []missedTrigger{
		{JobID: pinLongJobID, MissedCount: 12, ApproxIntervalSec: 600, ExpectedAt: pinActivityRef.Add(-2 * time.Hour), LastRun: pinActivityRef.Add(-3 * time.Hour), AssessmentCode: "HF", ScheduleExpr: "0 0 */6 * * MON-FRI"},
		{JobID: "SCH-m", MissedCount: 3, ExpectedAt: time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC)},
	}
	stuck := []jobActivityEvent{
		{JobID: "SCH-s", CreatedAt: pinAgo(45 * time.Minute), StuckAssessmentCode: "WCH"},
		{JobID: "SCH-bad", CreatedAt: "bogus"},
	}
	for _, compact := range []bool{false, true} {
		setActivityCompact(t, compact)
		sw := effMissedColSchedule()
		missedLine := "%-*s %*s %-*s %-*s %-*s %-*s %-*s\n"
		want := "⚠️  Missed timer triggers\n" + renderActivity(outputMissedTriggersLegendToBuffer) + pinRule() +
			fmt.Sprintf(missedLine, effColJobID(), "Job ID", missedColCount, "n", missedColInterval, "~", missedColFirstUTC, "1st", missedColLastAge, "last", missedColCode, "cd", sw, "schedule") +
			pinRule() +
			fmt.Sprintf("%-*s %*d %-*s %-*s %-*s %-*s %-*s\n", effColJobID(), truncatePin(pinLongJobID, effColJobID()), missedColCount, 12, missedColInterval, "10m", missedColFirstUTC, "12-27 14:00", missedColLastAge, "3h ago", missedColCode, "HF", sw, truncatePin("0 0 */6 * * MON-FRI", sw)) +
			fmt.Sprintf("%-*s %*d %-*s %-*s %-*s %-*s %-*s\n", effColJobID(), "SCH-m", missedColCount, 3, missedColInterval, "—", missedColFirstUTC, "2025-12-31 23:00", missedColLastAge, "—", missedColCode, "—", sw, "—") +
			"\n"
		require.Equal(t, want, renderActivity(func(b *strings.Builder) { outputMissedTriggersTableToBuffer(b, missed, pinActivityRef) }))

		stuckLine := "%-*s %-*s %-*s %-*s\n"
		want = "⚠️  Jobs started but not completed\n" +
			renderActivity(func(b *strings.Builder) { outputStuckJobsLegendToBuffer(b, 30*time.Minute, 2*time.Hour) }) + pinRule() +
			fmt.Sprintf(stuckLine, effColJobID(), "Job ID", stuckColRun, "run", stuckColCode, "cd", stuckColStart, "started") + pinRule() +
			fmt.Sprintf(stuckLine, effColJobID(), "SCH-s", stuckColRun, "45m", stuckColCode, "WCH", stuckColStart, "12-27 15:15") +
			fmt.Sprintf(stuckLine, effColJobID(), "SCH-bad", stuckColRun, "—", stuckColCode, "—", stuckColStart, "—") +
			"\n"
		require.Equal(t, want, renderActivity(func(b *strings.Builder) {
			outputStuckJobsTableToBuffer(b, stuck, pinActivityRef, 30*time.Minute, 2*time.Hour)
		}))
	}
}

func TestActivityTables_ScheduleAndRecentActivityPinned(t *testing.T) {
	setActivityCompact(t, false)
	jobs := map[string]map[string]any{
		"SCH-t": {"trigger_type": "timer", "schedule_expression": "0 */5 * * * *", "enabled": true,
			"last_run_at": pinAgo(time.Hour), "next_run_at": pinActivityRef.Add(4 * time.Minute).Format(time.RFC3339)},
		"SCH-e": {"trigger_type": "event"},
	}
	scheduleLine := "%-*s %-*s %-*s %-*s %-*s\n"
	want := renderActivity(outputCronLegendToBuffer) + "Scheduled Jobs (Timer-based):\n" + pinRule() +
		fmt.Sprintf(scheduleLine, effColJobID(), "Job ID", activityColSchedule, "Schedule", activityColDateTime, "Last Run", activityColDateTime, "Next Run", activityColEnabled, "Enabled") +
		pinRule() +
		fmt.Sprintf(scheduleLine, effColJobID(), "SCH-t", activityColSchedule, "0 */5 * * * *", activityColDateTime, "2026-12-27 15:00:00", activityColDateTime, "2026-12-27 16:04:00", activityColEnabled, "Yes") +
		"     sec=0  min=*/5  hour=*  dom=*  month=*  dow=*\n\n"
	require.Equal(t, want, renderActivity(func(b *strings.Builder) { outputJobScheduleTableToBuffer(b, jobs, nil) }))

	events := []jobActivityEvent{
		{JobID: "SCH-a", EventType: schedulerJobCompletedEvent, CreatedAt: pinAgo(5 * time.Minute), Duration: "1.2s"},
		{JobID: "SCH-a", EventType: schedulerJobFailedEvent, CreatedAt: pinAgo(2 * time.Hour)},
		{JobID: pinLongJobID, EventType: schedulerJobStartedEvent, CreatedAt: "bogus"},
		{JobID: "SCH-c", EventType: "custom_event", CreatedAt: pinAgo(0), Outcome: "queued"},
	}
	activityLine := "%-*s %-*s %-*s %-*s %-*s\n"
	want = "Recent job events (flat list, newest first; time = relative to snapshot):\n" + pinRule() +
		fmt.Sprintf(activityLine, effColJobID(), "Job ID", activityColEventType, "Event Type", activityColOutcome, "Outcome", activityColDuration, "Duration", activityColHumanRel, "When (relative)") +
		pinRule() +
		fmt.Sprintf(activityLine, effColJobID(), "SCH-a", activityColEventType, schedulerJobCompletedEvent, activityColOutcome, "✅ Success", activityColDuration, "1.2s", activityColHumanRel, "5m ago") +
		fmt.Sprintf(activityLine, effColJobID(), "SCH-a", activityColEventType, schedulerJobFailedEvent, activityColOutcome, "❌ Failed", activityColDuration, "-", activityColHumanRel, "2h ago") +
		fmt.Sprintf(activityLine, effColJobID(), truncatePin(pinLongJobID, effColJobID()), activityColEventType, schedulerJobStartedEvent, activityColOutcome, "▶️  Started", activityColDuration, "-", activityColHumanRel, "—") +
		fmt.Sprintf(activityLine, effColJobID(), "SCH-c", activityColEventType, "custom_event", activityColOutcome, "queued", activityColDuration, "-", activityColHumanRel, "just now") +
		"\nTotal: 4 recent event(s)\n"
	require.Equal(t, want, renderActivity(func(b *strings.Builder) { outputRecentActivityTableToBuffer(b, events, pinActivityRef) }))
	require.Equal(t, "No recent job activity found.\n", renderActivity(func(b *strings.Builder) { outputRecentActivityTableToBuffer(b, nil, pinActivityRef) }))
}

func schedulerTableCmd() (*cobra.Command, *bytes.Buffer) {
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "table"}
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	return cmd, &buf
}

func TestSchedulerTables_ListAndHistoryPinned(t *testing.T) {
	result := &storagepkg.QueryResult{Objects: []map[string]any{
		{"id": pinLongJobID, "job_type": "convergence_orchestrate_long_job_type", "trigger_type": "timer", "status": "active", "enabled": true, "schedule_expression": "0 */5 * * * *"},
		{"id": "SCH-b", "job_type": "retention", "trigger_type": "event", "status": "paused", "enabled": false},
	}}
	cmd, buf := schedulerTableCmd()
	require.NoError(t, outputTable(result, nil, cmd))
	listLine := "%-*s %-*s %-*s %-*s %-*s %-*s\n"
	idW := len(pinLongJobID)
	want := fmt.Sprintf(listLine, idW, "ID", 28, "Job Type", 12, "Trigger", 10, "Status", 8, "Enabled", 20, "Schedule") +
		strings.Repeat("-", idW+28+12+10+8+20+10) + "\n" +
		fmt.Sprintf(listLine, idW, pinLongJobID, 28, truncatePin("convergence_orchestrate_long_job_type", 28), 12, "timer", 10, "active", 8, "Yes", 20, "0 */5 * * * *") +
		fmt.Sprintf(listLine, idW, "SCH-b", 28, "retention", 12, "event", 10, "paused", 8, "No", 20, "") +
		"\nTotal: 2 scheduler job(s)\n"
	require.Equal(t, want, buf.String())

	stats := []*jobStats{
		{JobID: pinLongJobID, TotalRuns: 10, SuccessCount: 8, FailCount: 2, FailureStreak: 2, LastRunAt: pinAgo(time.Hour), LastFailureAt: pinAgo(2 * time.Hour), LastOutcome: historyOutcomeFailed, FailureReasonClass: "warnings_only"},
		{JobID: "SCH-new"},
	}
	cmd, buf = schedulerTableCmd()
	require.NoError(t, outputHistoryTable(stats, cmd))
	histLine := "%-*s %-*s %-*s %-*s %-*s %-*s %-*s %-*s %-*s\n"
	rowLine := "%-*s %-*d %-*d %-*d %-*d %-*s %-*s %-*s %-*s\n"
	want = fmt.Sprintf(histLine, 12, "Job ID", 10, "Total Runs", 10, "Success", 10, "Failed", 8, "Streak", 20, "Last Run At", 20, "Last Failure At", 12, "Last Outcome", 16, "Reason Class") +
		strings.Repeat("-", 12+10+10+10+8+20+20+12+16+8) + "\n" +
		fmt.Sprintf(rowLine, 12, truncatePin(pinLongJobID, 12), 10, 10, 10, 8, 10, 2, 8, 2, 20, "2026-12-27 15:00:00", 20, "2026-12-27 14:00:00", 12, historyOutcomeFailed, 16, "warnings_only") +
		fmt.Sprintf(rowLine, 12, "SCH-new", 10, 0, 10, 0, 10, 0, 8, 0, 20, historyTimeNever, 20, historyTimeNever, 12, historyOutcomeUnknown, 16, "none") +
		"\nTotal: 2 job(s) with execution history\n"
	require.Equal(t, want, buf.String())
}
