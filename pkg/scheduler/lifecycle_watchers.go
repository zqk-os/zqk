package scheduler

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// schedulerJobCASReconcileMinInterval bounds how often we run a full CAS scan for scheduler_job during
// watchJobChanges. Cross-process object creates can lag the list index until reconciled; see CAS_LIST_GET_CONSISTENCY.md.
const schedulerJobCASReconcileMinInterval = 45 * time.Second

// configWatchDeadmanInterval is miss-recovery only. Happy-path reloads are fsnotify-driven.
// Do not Stat reload_config_request on a 2s poll.
const configWatchDeadmanInterval = 30 * time.Second

// configWatchApplyResult reports what applySchedulerConfigWatchTick did (tests drive this).
type configWatchApplyResult struct {
	ReloadRequested bool
	PeekHit         bool
	Loaded          bool
	Applied         bool
}

// maybeReconcileSchedulerJobCASIndexBeforeReload runs EnsureCASIndexPopulatedFromScan(scheduler_job) when the
// throttle allows, so timer/manual reload sees jobs created by another process (e.g. zqk object create).
func (s *Scheduler) maybeReconcileSchedulerJobCASIndexBeforeReload(ctx context.Context) {
	if s == nil {
		return
	}
	now := time.Now()
	shouldRun := false
	logging.LogSwallowedError(concurrency.RunInLockWithLogger(
		&s.schedulerJobCASReconcileMu,
		LockNameSchedulerCASReconcileThrottle,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if !s.lastSchedulerJobCASReconcileAt.IsZero() &&
				now.Sub(s.lastSchedulerJobCASReconcileAt) < schedulerJobCASReconcileMinInterval {
				return nil
			}
			shouldRun = true
			return nil
		},
	))
	if !shouldRun {
		return
	}

	if err := s.ReconcileSchedulerJobCASIndex(ctx); err != nil {
		SchedulerLifecycleLog(s.logger).Debug(LogEventSchedulerLifecycleSchedulerJobCASReconcileReloadFailed).
			WithError(err).
			Log()
		return
	}
	logging.LogSwallowedError(concurrency.RunInLockWithLogger(
		&s.schedulerJobCASReconcileMu,
		LockNameSchedulerCASReconcileThrottle,
		logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			s.lastSchedulerJobCASReconcileAt = time.Now()
			return nil
		},
	))
}

// schedulerJobsTreeFingerprint returns a lightweight stat-only fingerprint (entry count and max mtime)
// of the .zqk/process/scheduler_jobs directory tree without reading or parsing YAML files.
func schedulerJobsTreeFingerprint(projectRoot string) (string, bool) {
	if projectRoot == emptyValue {
		return emptyValue, false
	}
	dir := filepath.Join(projectRoot, paths.ProcessDir, "scheduler_jobs")
	var entryCount int
	var maxModNano int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		entryCount++
		if info, infoErr := d.Info(); infoErr == nil {
			if ns := info.ModTime().UnixNano(); ns > maxModNano {
				maxModNano = ns
			}
		}
		return nil
	})
	if err != nil {
		return emptyValue, false
	}
	return fmt.Sprintf("%d:%d", entryCount, maxModNano), true
}

// maybeReloadJobsOnWatchTick reconciles the CAS index and reloads jobs only when the
// scheduler_jobs directory tree fingerprint changed since the last observed state.
func (s *Scheduler) maybeReloadJobsOnWatchTick(ctx context.Context, lastFingerprint *string) bool {
	if s == nil || !s.IsRunning() {
		return false
	}
	fp, ok := schedulerJobsTreeFingerprint(s.projectRoot)
	if ok && lastFingerprint != nil && fp == *lastFingerprint {
		return false
	}
	s.maybeReconcileSchedulerJobCASIndexBeforeReload(ctx)
	if err := s.loadAndScheduleJobs(ctx, true); err != nil {
		SchedulerLifecycleLog(s.logger).Warn(LogEventSchedulerLifecycleReloadJobsFailed).
			WithError(err).
			Log()
		return false
	}
	if ok && lastFingerprint != nil {
		*lastFingerprint = fp
	}
	return true
}

// watchJobChanges watches for changes to scheduler_job objects and reloads schedule
// only when the .zqk/process/scheduler_jobs tree fingerprint changes.
func (s *Scheduler) watchJobChanges(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second) // Check every 30 seconds
	defer ticker.Stop()

	lastFingerprint, _ := schedulerJobsTreeFingerprint(s.projectRoot)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.maybeReloadJobsOnWatchTick(ctx, &lastFingerprint)
		}
	}
}

func isSchedulerConfigWatchEvent(ev fsnotify.Event) bool {
	if ev.Name == emptyValue {
		return false
	}
	base := filepath.Base(ev.Name)
	if base != ReloadConfigRequestFile && base != paths.SchedulerConfigFile {
		return false
	}
	return ev.Has(fsnotify.Create) || ev.Has(fsnotify.Write) || ev.Has(fsnotify.Rename)
}

func signalConfigWatchReady(s *Scheduler) {
	if s != nil && s.TestHookConfigWatchReady != nil {
		s.TestHookConfigWatchReady()
	}
}

// applySchedulerConfigWatchTick consumes a CLI reload request (if present), Peek/loads
// config.yaml via stampmemo, and applies jobs_paused. Extracted so tests can drive it
// without waiting on the deadman ticker.
func (s *Scheduler) applySchedulerConfigWatchTick(ctx context.Context) configWatchApplyResult {
	var result configWatchApplyResult
	if s == nil || s.projectRoot == emptyValue {
		return result
	}
	if !s.IsRunning() {
		return result
	}
	reloadRequested := ReloadConfigRequestExists(s.projectRoot)
	if reloadRequested {
		ConsumeReloadConfigRequest(s.projectRoot)
		SchedulerLifecycleLog(s.logger).Debug(LogEventSchedulerLifecycleConfigReloadCLIRequested).Log()
	}
	result.ReloadRequested = reloadRequested
	configPath := schedulerConfigFilePath(s.projectRoot)
	stamp := stampmemo.Of(configPath)
	var config *SchedulerConfig
	if reloadRequested {
		schedulerConfigs.Delete(s.projectRoot)
	} else if cached, ok := schedulerConfigs.Peek(s.projectRoot, stamp); ok {
		config = cached
		result.PeekHit = true
	}
	if config == nil {
		var err error
		config, err = LoadSchedulerConfig(s.projectRoot)
		if err != nil {
			SchedulerLifecycleLog(s.logger).Debug(LogEventSchedulerLifecycleLoadConfigWatchFailed).
				WithError(err).
				Log()
			return result
		}
		result.Loaded = true
	}
	if config.JobsPaused != s.onlyManualJobs {
		s.SetOnlyManualJobs(config.JobsPaused)
		result.Applied = true
		SchedulerLifecycleLog(s.logger).Info(LogEventSchedulerLifecycleConfigUpdated).
			Bool("jobs_paused", config.JobsPaused).
			Log()
		if !config.JobsPaused {
			if err := s.loadAndScheduleJobs(ctx, true); err != nil {
				SchedulerLifecycleLog(s.logger).Warn(LogEventSchedulerLifecycleRescheduleAfterUnpauseFailed).
					WithError(err).
					Log()
			} else {
				SchedulerLifecycleLog(s.logger).Info(LogEventSchedulerLifecycleTimerJobsRescheduledFlowing).Log()
			}
		}
	}
	s.scanAdmissionTimeouts(ctx)
	// Drain INV started-without-complete audits so activity/history stop showing silent forever-started work.
	drained := s.DrainStuckStartedJobs(ctx, DefaultStuckJobDrainAfter)
	_ = drained
	return result
}

func (s *Scheduler) openSchedulerConfigWatcher(dir string) (*fsnotify.Watcher, <-chan fsnotify.Event, <-chan error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		SchedulerLifecycleLog(s.logger).Warn(LogEventSchedulerLifecycleConfigWatchFsnotifyFailed).
			WithError(err).
			Log()
		return nil, nil, nil
	}
	if addErr := watcher.Add(dir); addErr != nil {
		SchedulerLifecycleLog(s.logger).Warn(LogEventSchedulerLifecycleConfigWatchFsnotifyFailed).
			WithError(addErr).
			Log()
		logging.LogSwallowedError(watcher.Close())
		return nil, nil, nil
	}
	return watcher, watcher.Events, watcher.Errors
}

// watchSchedulerConfig watches the scheduler config directory with fsnotify. CREATE/WRITE/RENAME
// of reload_config_request or config.yaml applies immediately. stampmemo Peek skips Load when
// config.yaml mtime is unchanged. A ≥30s ticker is miss-recovery only; if fsnotify cannot start,
// the loop falls back to that deadman and logs once.
func (s *Scheduler) watchSchedulerConfig(ctx context.Context) {
	if s.projectRoot == emptyValue {
		return
	}
	dir := schedulerConfigDir(s.projectRoot)
	if err := fileutil.EnsureDir(dir); err != nil {
		SchedulerLifecycleLog(s.logger).Debug(LogEventSchedulerLifecycleConfigWatchFsnotifyFailed).
			WithError(err).
			Log()
	}

	watcher, events, errs := s.openSchedulerConfigWatcher(dir)
	if watcher != nil {
		defer func() {
			logging.LogSwallowedError(watcher.Close())
		}()
	}

	signalConfigWatchReady(s)

	ticker := time.NewTicker(configWatchDeadmanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if !isSchedulerConfigWatchEvent(ev) {
				continue
			}
			s.applySchedulerConfigWatchTick(ctx)
		case watchErr, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			if watchErr != nil {
				SchedulerLifecycleLog(s.logger).Debug(LogEventSchedulerLifecycleConfigWatchFsnotifyError).
					WithError(watchErr).
					Log()
			}
		case <-ticker.C:
			s.applySchedulerConfigWatchTick(ctx)
		}
	}
}

// keepAliveHeartbeat periodically writes a keep-alive timestamp
// This allows external health checks to detect if the daemon is alive
func (s *Scheduler) keepAliveHeartbeat(ctx context.Context) {
	if s.projectRoot == emptyValue {
		return // Can't write keep-alive without project root
	}

	interval := DefaultKeepAliveInterval
	if s.keepAliveTickerInterval > 0 {
		interval = s.keepAliveTickerInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Write initial keep-alive
	logging.LogSwallowedError(writeKeepAlive(s.projectRoot))

	for {
		select {
		case <-ctx.Done():
			// Remove keep-alive file on shutdown
			logging.LogSwallowedError(removeKeepAlive(s.projectRoot))
			return
		case <-ticker.C:
			if s.IsRunning() {
				// Only write keep-alive if scheduler is actually running
				if err := writeKeepAlive(s.projectRoot); err != nil {
					SchedulerLifecycleLog(s.logger).Debug(LogEventSchedulerLifecycleKeepAliveWriteFailed).
						WithError(err).
						Log()
				}
			}
		}
	}
}
