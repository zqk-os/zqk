package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const definitionRevisionHexLen = 12

// jobDefinition is the execution-relevant projection of a scheduler_job. Runtime state
// (last/next run, cron entry, running flags) is excluded so the timestamps the scheduler
// writes back after each run do not change the revision.
type jobDefinition struct {
	JobType                string            `json:"job_type"`
	Category               string            `json:"category"`
	TriggerType            string            `json:"trigger_type"`
	ScheduleExpr           string            `json:"schedule_expression"`
	WorkflowRef            string            `json:"workflow_ref"`
	EventFilter            string            `json:"event_filter"`
	LifecycleFilter        string            `json:"lifecycle_filter"`
	Enabled                bool              `json:"enabled"`
	Status                 string            `json:"status"`
	ExecutionMode          string            `json:"execution_mode"`
	Transactional          bool              `json:"transactional"`
	MaxRuntimeSeconds      int               `json:"max_runtime_seconds"`
	Command                string            `json:"command"`
	CommandArgs            []string          `json:"command_args"`
	WorkingDirectory       string            `json:"working_directory"`
	EnvironmentVariables   map[string]string `json:"environment_variables"`
	RetryCount             int               `json:"retry_count"`
	RetryDelaySeconds      int               `json:"retry_delay_seconds"`
	CallbackOnCompletion   string            `json:"callback_on_completion"`
	CallbackOnError        string            `json:"callback_on_error"`
	CallbackOnStatus       string            `json:"callback_on_status"`
	CallbackType           string            `json:"callback_type"`
	ListenerPort           int               `json:"listener_port"`
	ListenerPath           string            `json:"listener_path"`
	IdleShutdownSeconds    int               `json:"idle_shutdown_seconds"`
	RouteHandlers          map[string]string `json:"route_handlers"`
	AuthType               string            `json:"auth_type"`
	AuthConfig             map[string]any    `json:"auth_config"`
	AllowParallelExecution bool              `json:"allow_parallel_execution"`
	LogLevel               string            `json:"log_level"`
	Priority               string            `json:"priority"`
	Metadata               map[string]any    `json:"metadata"`
}

func (j *ScheduledJob) definition() jobDefinition {
	return jobDefinition{
		JobType:                j.JobType,
		Category:               j.Category,
		TriggerType:            j.TriggerType,
		ScheduleExpr:           j.ScheduleExpr,
		WorkflowRef:            j.WorkflowRef,
		EventFilter:            j.EventFilter,
		LifecycleFilter:        j.LifecycleFilter,
		Enabled:                j.Enabled,
		Status:                 j.Status,
		ExecutionMode:          j.ExecutionMode,
		Transactional:          j.Transactional,
		MaxRuntimeSeconds:      j.MaxRuntimeSeconds,
		Command:                j.Command,
		CommandArgs:            j.CommandArgs,
		WorkingDirectory:       j.WorkingDirectory,
		EnvironmentVariables:   j.EnvironmentVariables,
		RetryCount:             j.RetryCount,
		RetryDelaySeconds:      j.RetryDelaySeconds,
		CallbackOnCompletion:   j.CallbackOnCompletion,
		CallbackOnError:        j.CallbackOnError,
		CallbackOnStatus:       j.CallbackOnStatus,
		CallbackType:           j.CallbackType,
		ListenerPort:           j.ListenerPort,
		ListenerPath:           j.ListenerPath,
		IdleShutdownSeconds:    j.IdleShutdownSeconds,
		RouteHandlers:          j.RouteHandlers,
		AuthType:               j.AuthType,
		AuthConfig:             j.AuthConfig,
		AllowParallelExecution: j.AllowParallelExecution,
		LogLevel:               j.LogLevel,
		Priority:               j.Priority,
		Metadata:               j.Metadata,
	}
}

// DefinitionRevision returns a short, stable fingerprint of the job's execution definition.
// Two hydrations of the same stored definition yield the same revision; any edit to an
// execution field (command_args, schedule_expression, environment_variables, ...) changes it.
func (j *ScheduledJob) DefinitionRevision() string {
	if j == nil {
		return emptyValue
	}
	data, err := json.Marshal(j.definition())
	if err != nil {
		logging.LogSwallowedError(err)
		return emptyValue
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:definitionRevisionHexLen]
}

// applyDefinitionFrom overwrites j's definition fields with live's, keeping j's runtime state.
func (j *ScheduledJob) applyDefinitionFrom(live *ScheduledJob) {
	if j == nil || live == nil {
		return
	}
	d := live.definition()
	j.JobType, j.Category, j.TriggerType = d.JobType, d.Category, d.TriggerType
	j.ScheduleExpr, j.WorkflowRef, j.EventFilter, j.LifecycleFilter = d.ScheduleExpr, d.WorkflowRef, d.EventFilter, d.LifecycleFilter
	j.Enabled, j.Status, j.ExecutionMode, j.Transactional = d.Enabled, d.Status, d.ExecutionMode, d.Transactional
	j.MaxRuntimeSeconds = d.MaxRuntimeSeconds
	j.Command, j.CommandArgs, j.WorkingDirectory, j.EnvironmentVariables = d.Command, d.CommandArgs, d.WorkingDirectory, d.EnvironmentVariables
	j.RetryCount, j.RetryDelaySeconds = d.RetryCount, d.RetryDelaySeconds
	j.CallbackOnCompletion, j.CallbackOnError, j.CallbackOnStatus, j.CallbackType = d.CallbackOnCompletion, d.CallbackOnError, d.CallbackOnStatus, d.CallbackType
	j.ListenerPort, j.ListenerPath, j.IdleShutdownSeconds, j.RouteHandlers = d.ListenerPort, d.ListenerPath, d.IdleShutdownSeconds, d.RouteHandlers
	j.AuthType, j.AuthConfig = d.AuthType, d.AuthConfig
	j.AllowParallelExecution, j.ConcurrentAllowed = d.AllowParallelExecution, live.ConcurrentAllowed
	j.LogLevel, j.Priority, j.Metadata = d.LogLevel, d.Priority, d.Metadata
	j.Title, j.Description, j.UpdatedAt = live.Title, live.Description, live.UpdatedAt
}

// jobDispatchEligible reports whether a job may be scheduled or triggered.
func jobDispatchEligible(job *ScheduledJob) bool {
	return job != nil && job.Enabled && job.Status != objects.ObjectStatusArchived && job.Status != StatusDisabled
}

func (s *Scheduler) concurrentAllowedFor(job *ScheduledJob) bool {
	if job.AllowParallelExecution {
		return true
	}
	return s.isConcurrentAllowed(job.JobType, job.Category)
}

// syncJobDefinition makes snapshot (a per-dispatch copy) and the cached entry match live,
// the definition just read from storage, so a trigger or run after `object update`
// executes the stored command rather than the one cached at the last ReloadJobs.
func (s *Scheduler) syncJobDefinition(snapshot, live *ScheduledJob) {
	if s == nil || snapshot == nil || live == nil || live.ID != snapshot.ID {
		return
	}
	if snapshot.DefinitionRevision() == live.DefinitionRevision() {
		return
	}
	s.adoptLiveJobDefinition(live)
	snapshot.applyDefinitionFrom(live)
}

// adoptLiveJobDefinition replaces the cached entry with live when the stored definition
// differs, re-arming cron so timer jobs fire the new definition and schedule. Jobs absent
// from the cache are left to ReloadJobs / AdmitJobFromStorage. Returns true on replacement.
func (s *Scheduler) adoptLiveJobDefinition(live *ScheduledJob) bool {
	if s == nil || live == nil || live.ID == emptyValue {
		return false
	}
	live.ConcurrentAllowed = s.concurrentAllowedFor(live)
	revision := live.DefinitionRevision()
	previous := emptyValue
	replaced := false
	logging.LogSwallowedError(concurrency.RunInLockWithLogger(
		&s.jobsMu, LockNameSchedulerAdoptJobDefinition, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			prev, ok := s.jobs[live.ID]
			if !ok || prev == nil {
				return nil
			}
			previous = prev.DefinitionRevision()
			if previous == revision {
				return nil
			}
			next := prev.cloneSnapshot()
			next.applyDefinitionFrom(live)
			s.rearmReplacedJob(prev, next)
			s.jobs[live.ID] = next
			replaced = true
			return nil
		},
	))
	if replaced {
		SchedulerJobManagementLog(s.logger).Info(LogEventSchedulerJobMgmtDefinitionRefreshed).
			JobID(live.ID).
			String("previous_revision", previous).
			String(KeyDefinitionRevision, revision).
			Log()
	}
	return replaced
}

// rearmReplacedJob moves prev's cron registration to next. Must be called with s.jobsMu held.
func (s *Scheduler) rearmReplacedJob(prev, next *ScheduledJob) {
	if s.cron != nil && prev.CronEntryID != 0 {
		s.cron.Remove(prev.CronEntryID)
	}
	next.CronEntryID = 0
	if !jobDispatchEligible(next) || next.TriggerType != TriggerTypeTimer || next.ScheduleExpr == emptyValue {
		return
	}
	if s.cron == nil || s.handlerFactory == nil {
		return
	}
	if s.onlyManualJobs && !s.isJobsPausedScheduleExempt(next.ID) {
		return
	}
	if err := s.scheduleTimerJob(next); err != nil {
		SchedulerJobManagementLog(s.logger).Warn(LogEventSchedulerJobMgmtFailedToScheduleJob).
			WithFields(jobLogFieldsWithErr(next, err)...).
			Log()
	}
}

// hydrateLiveDefinition hydrates a storage Read of job for an execution-time refresh.
// Returns nil when the read cannot replace the snapshot (hydrate skipped/failed or job_type changed,
// which would need a different handler than the one already bound to this dispatch).
func (s *Scheduler) hydrateLiveDefinition(job *ScheduledJob, raw map[string]any) *ScheduledJob {
	if s == nil || s.jobLoader == nil || job == nil || raw == nil {
		return nil
	}
	live, err := s.jobLoader.HydrateJob(raw)
	if err != nil || live == nil {
		logging.LogSwallowedError(err)
		return nil
	}
	if live.ID != job.ID || live.JobType != job.JobType {
		return nil
	}
	live.Enabled = koi.GetBoolOr(raw, objects.FieldKeyEnabled, job.Enabled)
	return live
}

type jobDefinitionContextKey struct{}

// jobDefinitionStamp identifies the scheduler_job definition a run executed.
type jobDefinitionStamp struct {
	Revision  string
	UpdatedAt time.Time
}

func contextWithJobDefinition(ctx context.Context, job *ScheduledJob) context.Context {
	if ctx == nil || job == nil {
		return ctx
	}
	return context.WithValue(ctx, jobDefinitionContextKey{}, jobDefinitionStamp{
		Revision:  job.DefinitionRevision(),
		UpdatedAt: job.UpdatedAt,
	})
}

func jobDefinitionFromContext(ctx context.Context) (jobDefinitionStamp, bool) {
	if ctx == nil {
		return jobDefinitionStamp{}, false
	}
	stamp, ok := ctx.Value(jobDefinitionContextKey{}).(jobDefinitionStamp)
	return stamp, ok && stamp.Revision != emptyValue
}

// addJobDefinitionMetadata records the executed definition on a run's audit metadata.
func addJobDefinitionMetadata(ctx context.Context, metadata map[string]any) {
	stamp, ok := jobDefinitionFromContext(ctx)
	if !ok || metadata == nil {
		return
	}
	metadata[KeyDefinitionRevision] = stamp.Revision
	if !stamp.UpdatedAt.IsZero() {
		metadata[KeyDefinitionUpdatedAt] = zqktime.FormatRFC3339UTC(stamp.UpdatedAt)
	}
}
