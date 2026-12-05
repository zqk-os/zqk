// Copyright (c) 2026 ZQK Authors.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package scheduler

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	// stalledTimerNextRunGrace prevents racing a cron tick firing at the exact boundary second.
	stalledTimerNextRunGrace = 15 * time.Second
	// stalledTimerMissedSlotsThreshold re-arms a timer job once more than 2 consecutive slots are missed.
	stalledTimerMissedSlotsThreshold = 2
	// stalledTimerMaxSlotProbe bounds how many consecutive cron slots are walked during detection.
	stalledTimerMaxSlotProbe = 6

	timerRearmReasonMissingCronEntry       = "missing_cron_entry"
	timerRearmReasonCronEntryNextInPast    = "cron_entry_next_in_past"
	timerRearmReasonNextRunAtInPast        = "next_run_at_in_past"
	timerRearmReasonMissedConsecutiveSlots = "missed_consecutive_slots"
	timerRearmReasonMissingAfterRun        = "missing_cron_entry_after_run"

	logEventSchedulerLifecycleTimerRearmed = "Re-armed stalled cron timer job"
	lockNameSchedulerTimerRearm            = "scheduler.reconcile_stalled_timer_jobs"
	lockNameSchedulerSyncJobCache          = "scheduler.sync_job_cache"
)

// CronIntervalForExpr returns the interval between two consecutive fire times for expr
// starting from ref (defaulting to time.Now().UTC()). Supports both 5-field and 6-field
// cron expressions as well as descriptors.
func CronIntervalForExpr(expr string, ref time.Time) (time.Duration, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == emptyValue {
		return 0, errfmt.Errorf("empty cron schedule expression")
	}
	schedule, err := parseCronScheduleExpr(trimmed)
	if err != nil {
		return 0, err
	}
	if ref.IsZero() {
		ref = time.Now().UTC()
	}
	first := schedule.Next(ref.UTC())
	if first.IsZero() {
		return 0, errfmt.Errorf("cron expression %q has no upcoming run", trimmed)
	}
	second := schedule.Next(first)
	if second.IsZero() || !second.After(first) {
		return 0, errfmt.Errorf("cron expression %q has non-positive interval", trimmed)
	}
	return second.Sub(first), nil
}

// ReadLastJobStartedAt scans <projectRoot>/.zqk/scheduler/diagnostics.jsonl for the most recent
// scheduler_job_started event for jobID. Returns (zero, false) if unavailable or no match is found.
func ReadLastJobStartedAt(projectRoot, jobID string) (time.Time, bool) {
	if strings.TrimSpace(projectRoot) == emptyValue || strings.TrimSpace(jobID) == emptyValue {
		return time.Time{}, false
	}
	diagPath := SchedulerDiagnosticsPath(projectRoot)
	f, err := fileutil.Open(diagPath)
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = f.Close() }()

	eventMarker := []byte(auditEventSchedulerStarted)
	jobMarker := []byte(jobID)
	reader := bufio.NewReaderSize(f, 64*1024)
	var latest time.Time

	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, eventMarker) && bytes.Contains(line, jobMarker) {
			if ts, ok := parseJobStartedTimestampFromDiagLine(line, jobID); ok && ts.After(latest) {
				latest = ts
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			break
		}
	}
	if latest.IsZero() {
		return time.Time{}, false
	}
	return latest.UTC(), true
}

func parseJobStartedTimestampFromDiagLine(line []byte, jobID string) (time.Time, bool) {
	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(line), &rec); err != nil {
		return time.Time{}, false
	}
	eventType, _ := rec[objects.FieldKeyEventType].(string)
	if eventType != auditEventSchedulerStarted {
		return time.Time{}, false
	}
	recJobID, _ := rec[KeyJobID].(string)
	if recJobID == emptyValue {
		recJobID, _ = rec[objects.FieldKeyTargetID].(string)
	}
	if recJobID != jobID {
		return time.Time{}, false
	}
	for _, key := range []string{KeyTimestamp, "time", "created_at"} {
		raw, _ := rec[key].(string)
		raw = strings.TrimSpace(raw)
		if raw == emptyValue {
			continue
		}
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return ts.UTC(), true
		}
		if ts, err := time.Parse(time.RFC3339, raw); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}

// countMissedCronSlots counts how many scheduled slots strictly after since and at/before now
// have elapsed, capped at maxCheck.
func countMissedCronSlots(schedule cron.Schedule, since, now time.Time, maxCheck int) int {
	if schedule == nil || since.IsZero() || !now.After(since) || maxCheck <= 0 {
		return 0
	}
	missed := 0
	cursor := since.UTC()
	nowUTC := now.UTC()
	for missed < maxCheck {
		next := schedule.Next(cursor)
		if next.IsZero() || next.After(nowUTC) {
			break
		}
		missed++
		cursor = next
	}
	return missed
}

// isTimerJobInFlight reports whether job currently has a live in-flight execution in this process
// (ConflictManager) or an active non-stale in_progress execution in stateRegistry.
func (s *Scheduler) isTimerJobInFlight(job *ScheduledJob) bool {
	if s == nil || job == nil {
		return false
	}
	if s.conflictMgr != nil && s.conflictMgr.HasRunningJob(job.ID) {
		return true
	}
	if s.stateRegistry != nil {
		if st, err := s.stateRegistry.GetExecutionState(job.ID); err == nil && st != nil && st.State == jobExecutionStateInProgress {
			if pe, ok := s.policyEngine.(*PolicyEngine); ok && pe != nil {
				if !pe.inProgressStateIsStale(st, job) {
					return true
				}
			} else if st.Lease != nil && st.Lease.IsValid(time.Now().UTC()) {
				return true
			}
		}
	}
	return false
}

// lastObservedTimerRunTime returns the latest observed run timestamp for job across in-memory
// job state and the global activity cache.
func (s *Scheduler) lastObservedTimerRunTime(job *ScheduledJob) time.Time {
	var latest time.Time
	if job != nil && job.LastRunAt != nil && !job.LastRunAt.IsZero() {
		latest = job.LastRunAt.UTC()
	}
	if job != nil {
		if entry, ok := GetGlobalActivityCache().GetEntry(job.ID); ok && entry != nil {
			for _, candidate := range []time.Time{entry.LastStarted, entry.LastCompleted, entry.LastFailed} {
				if !candidate.IsZero() && candidate.UTC().After(latest) {
					latest = candidate.UTC()
				}
			}
		}
	}
	return latest
}

// rearmTimerJobLocked removes any stale cron entry for job, schedules a fresh cron entry, and
// advances job.NextRunAt to the next strictly future slot after now. Caller must hold s.jobsMu.
func (s *Scheduler) rearmTimerJobLocked(job *ScheduledJob, now time.Time, reason string, missedSlots int) (time.Time, bool) {
	if s == nil || s.cron == nil || job == nil || job.TriggerType != TriggerTypeTimer || !job.Enabled {
		return time.Time{}, false
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	prevNext := ""
	if job.NextRunAt != nil && !job.NextRunAt.IsZero() {
		prevNext = zqktime.FormatRFC3339UTC(*job.NextRunAt)
	}
	if job.CronEntryID != 0 {
		s.cron.Remove(job.CronEntryID)
		job.CronEntryID = 0
	}
	if err := s.scheduleTimerJob(job); err != nil {
		if s.logger != nil {
			SchedulerLifecycleLog(s.logger).Warn("Failed to re-arm stalled cron timer job").
				JobID(job.ID).
				String("reason", reason).
				WithError(err).
				Log()
		}
		return time.Time{}, false
	}
	// Ensure NextRunAt is strictly after now (supports both wall-clock and deterministic test clocks).
	if schedule, err := parseCronScheduleExpr(job.ScheduleExpr); err == nil {
		ref := now.UTC()
		if wall := time.Now().UTC(); wall.After(ref) {
			ref = wall
		}
		nextRun := schedule.Next(ref)
		if !nextRun.IsZero() {
			job.NextRunAt = &nextRun
		}
	}
	var newNext time.Time
	newNextStr := ""
	if job.NextRunAt != nil && !job.NextRunAt.IsZero() {
		newNext = job.NextRunAt.UTC()
		newNextStr = zqktime.FormatRFC3339UTC(newNext)
	}
	if s.logger != nil {
		SchedulerLifecycleLog(s.logger).Warn(logEventSchedulerLifecycleTimerRearmed).
			JobID(job.ID).
			SchedulerJobType(job.JobType).
			String("reason", reason).
			Int("missed_slots", missedSlots).
			Int("cron_entry_id", int(job.CronEntryID)).
			String("previous_next_run_at", prevNext).
			String("new_next_run_at", newNextStr).
			Log()
	}
	return newNext, true
}

type stalledTimerRearmPersist struct {
	jobID     string
	nextRunAt time.Time
}

// reconcileStalledTimerJobs inspects all enabled timer jobs and automatically re-arms any job
// whose cron entry is missing/invalid, whose next_run_at is stuck in the past, or that has
// missed >2 consecutive scheduled slots with no live in-flight execution.
func (s *Scheduler) reconcileStalledTimerJobs(ctx context.Context, now time.Time) int {
	if s == nil || s.cron == nil || !s.IsRunning() {
		return 0
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()

	var toPersist []stalledTimerRearmPersist
	rearmed := 0

	_ = concurrency.RunInLockWithLogger(
		&s.jobsMu,
		lockNameSchedulerTimerRearm,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			for _, job := range s.jobs {
				if job == nil || job.TriggerType != TriggerTypeTimer || !job.Enabled {
					continue
				}
				if job.Status == objects.ObjectStatusArchived || job.Status == StatusDisabled {
					continue
				}
				if strings.TrimSpace(job.ScheduleExpr) == emptyValue {
					continue
				}
				if s.onlyManualJobs && !s.isJobsPausedScheduleExempt(job.ID) {
					continue
				}
				if s.isTimerJobInFlight(job) {
					continue
				}
				schedule, err := parseCronScheduleExpr(job.ScheduleExpr)
				if err != nil {
					continue
				}

				reason, missedSlots := s.detectStalledTimerReason(job, schedule, nowUTC)
				if reason == emptyValue {
					continue
				}
				if newNext, ok := s.rearmTimerJobLocked(job, nowUTC, reason, missedSlots); ok {
					rearmed++
					if !newNext.IsZero() {
						toPersist = append(toPersist, stalledTimerRearmPersist{
							jobID:     job.ID,
							nextRunAt: newNext,
						})
					}
				}
			}
			return nil
		},
	)

	if s.storage != nil && len(toPersist) > 0 {
		secCtx := s.secCtx
		if secCtx == nil {
			secCtx = pkgctx.NewSystemSecurityContext()
		}
		for _, item := range toPersist {
			_ = s.storage.Update(ctx, secCtx, item.jobID, map[string]any{
				objects.FieldKeyNextRunAt: zqktime.FormatRFC3339UTC(item.nextRunAt),
			})
		}
	}

	return rearmed
}

func (s *Scheduler) detectStalledTimerReason(job *ScheduledJob, schedule cron.Schedule, nowUTC time.Time) (string, int) {
	entry := s.cron.Entry(job.CronEntryID)
	if !entry.Valid() {
		return timerRearmReasonMissingCronEntry, 0
	}
	if !entry.Next.IsZero() && entry.Next.UTC().Before(nowUTC.Add(-stalledTimerNextRunGrace)) {
		return timerRearmReasonCronEntryNextInPast, 0
	}
	if job.NextRunAt != nil && !job.NextRunAt.IsZero() && job.NextRunAt.UTC().Before(nowUTC.Add(-stalledTimerNextRunGrace)) {
		missed := countMissedCronSlots(schedule, job.NextRunAt.UTC().Add(-time.Second), nowUTC, stalledTimerMaxSlotProbe)
		return timerRearmReasonNextRunAtInPast, missed
	}
	if lastRun := s.lastObservedTimerRunTime(job); !lastRun.IsZero() {
		missed := countMissedCronSlots(schedule, lastRun, nowUTC, stalledTimerMaxSlotProbe)
		if missed > stalledTimerMissedSlotsThreshold {
			return timerRearmReasonMissedConsecutiveSlots, missed
		}
	}
	return emptyValue, 0
}
