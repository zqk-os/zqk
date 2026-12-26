package scheduler

import (
	"context"
	"fmt"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// stopScheduler stops the scheduler daemon.
// Idempotent: if the daemon is not running, returns success (already stopped).
// For an external daemon we send SIGTERM first, then emit coordinator events, so we never block
// on storage/coordinator while the daemon holds project-root resources (which caused "command timed out").
// If cmd is non-nil, success/status messages are written via cli.WriteOutput so the user sees feedback (MCP/test routing).
func stopScheduler(ctx *cli.Context, cmd *cobra.Command) error {
	// Outer pipeline wall-clock must cover inner --wait/--max-wait polling plus coordinator/storage tail work;
	// otherwise runSchedulerControlWithTimeout caps at schedulerControlTimeout (20s) and aborts mid-wait.
	forceKill, waitForExit, maxWait, err := parseStopSchedulerFlags(cmd)
	if err != nil {
		return err
	}
	wall := schedulerStopWallTimeout(forceKill, waitForExit, maxWait)

	return runSchedulerControlWithTimeoutDur("scheduler stop", wall, func() error {
		projectRoot := resolveSchedulerCLIProjectRoot(ctx)
		stopHostServiceIfRegistered(projectRoot)

		status, err := getSchedulerStatus(ctx)
		if err != nil {
			return err
		}
		if !status.Running {
			return handleAlreadyStoppedScheduler(ctx, cmd, projectRoot)
		}

		profile, err := validateSchedulerProjectRootAndBrand(ctx, projectRoot)
		if err != nil {
			return err
		}

		if status.InProcess && stopInProcessScheduler(projectRoot, profile) {
			return nil
		}

		reportStopCompleted, err := dispatchExternalDaemonStopSignal(ctx, cmd, projectRoot, status, forceKill, waitForExit, maxWait)
		if err != nil {
			return err
		}

		emitExternalStopCoordinatorAndLogs(ctx, cmd, projectRoot, profile, status, forceKill, waitForExit, reportStopCompleted)
		return nil
	})
}

func parseStopSchedulerFlags(cmd *cobra.Command) (forceKill, waitForExit bool, maxWait time.Duration, err error) {
	maxWait = schedulerpkg.StopSchedulerShutdownWait
	if cmd == nil {
		return false, false, maxWait, nil
	}
	var flags clipkg.FlagBag
	forceKill = flags.Bool(cmd, schedulerFlagForce)
	waitForExit = flags.Bool(cmd, schedulerFlagWait)
	maxWait = flags.DurationOrDefault(cmd, "max-wait", schedulerpkg.StopSchedulerShutdownWait)
	if err := flags.Err(); err != nil {
		return false, false, 0, err
	}
	return forceKill, waitForExit, maxWait, nil
}

func schedulerStopWallTimeout(forceKill, waitForExit bool, maxWait time.Duration) time.Duration {
	wall := schedulerControlTimeout
	if waitForExit && !forceKill {
		const stopWaitTailSlack = 20 * time.Second
		w := maxWait + schedulerCoordinatorTimeout + stopWaitTailSlack
		if w > wall {
			wall = w
		}
	}
	return wall
}

func stopHostServiceIfRegistered(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	entry, err := hostservice.ResolveEntry(projectRoot)
	if err != nil || entry.UnitLabel == "" {
		return
	}
	adapter := hostservice.NewAdapter()
	if stopErr := adapter.Stop(entry); stopErr != nil {
		logging.LogSwallowedError(stopErr)
	}
	if _, stateErr := hostservice.SetEntryDesiredState(entry.RootID, hostservice.DesiredStateDisabled); stateErr != nil {
		logging.LogSwallowedError(stateErr)
	}
}

func handleAlreadyStoppedScheduler(ctx *cli.Context, cmd *cobra.Command, projectRoot string) error {
	logger := logging.GetLoggerFromProfile(strutil.OrDefault(ctx.Profile, schedulerProfileSystem))
	// Cross-project safety (#1455): safely remove any foreign scheduler lock/PID
	// copied from another project without signaling its PID.
	if projectRoot != emptyValue {
		lockPath := singleton.LockFilePath(projectRoot, "scheduler")
		if isForeign, _, errForeign := singleton.IsForeignLockFile(lockPath, projectRoot); errForeign == nil && isForeign {
			if rmErr := fileutil.Remove(lockPath); rmErr != nil {
				logging.LogSwallowedError(rmErr)
			}
			if pidErr := schedulerpkg.RemovePIDFile(projectRoot); pidErr != nil {
				logging.LogSwallowedError(pidErr)
			}
		}
	}
	logging.Fluent(logger).Info("Scheduler daemon is not running (already stopped)").Log()
	if cmd != nil {
		if err := cli.WriteOutput(cmd, []byte("Scheduler daemon is not running (already stopped).\n")); err != nil {
			schedulerpkg.SLog(logger).Debug("Failed to write stopped status to output").WithError(err).Log()
		}
	}
	// Still write no-auto-restart so ensure-scheduler-running.sh (cron) does not restart until user runs start
	if projectRoot != emptyValue {
		if err := schedulerpkg.WriteNoAutoRestartFile(projectRoot); err != nil {
			schedulerpkg.SLog(logger).Debug("Failed to write no-auto-restart file during idempotent stop").WithError(err).Log()
		}
	}
	return nil
}

func stopInProcessScheduler(projectRoot, profile string) bool {
	sched := schedulerpkg.GetGlobalScheduler()
	if sched == nil {
		return false
	}
	logger := logging.GetLoggerFromProfile(profile)
	storageProvider := getStorageProviderForCoordinator(projectRoot)
	stopFields := buildConfigAtShutdownFields(projectRoot)
	emitSchedulerStopEventViaCoordinator(
		pkgctx.NewSystemContext(),
		projectRoot,
		storageProvider,
		"Stopping scheduler daemon (in this process)",
		0,
		profile,
		stopFields,
	)
	sched.Stop()
	if err := schedulerpkg.WriteNoAutoRestartFile(projectRoot); err != nil {
		schedulerpkg.SLog(logger).Debug("Failed to write no-auto-restart file after in-process stop").WithError(err).Log()
	}
	return true
}

func dispatchExternalDaemonStopSignal(ctx *cli.Context, cmd *cobra.Command, projectRoot string, status *SchedulerStatus, forceKill, waitForExit bool, maxWait time.Duration) (bool, error) {
	// Send SIGTERM immediately so the daemon gets the signal before we touch storage.
	// Creating storage or emitting events can block while the daemon holds project-root resources.
	switch {
	case forceKill:
		if err := schedulerpkg.ForceKillSchedulerByPID(status.ProjectRoot); err != nil {
			return false, errfmt.Newf("failed to force kill scheduler daemon").Wrap(err)
		}
		if cmd != nil {
			if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf(schedulerStopForceMsgFmt, status.ProcessID))); err != nil {
				return false, err
			}
		}
		return true, nil
	case waitForExit:
		// SIGTERM once, then poll until exit or maxWait (same budget as StopSchedulerByPIDWithWait).
		pid, sigErr := schedulerpkg.SignalSchedulerByPID(status.ProjectRoot, syscall.SIGTERM)
		if sigErr != nil {
			return false, errfmt.Errorf(schedulerErrStopDaemonFmt, sigErr)
		}
		if cmd != nil {
			if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf(schedulerStopMessageFmt, pid, maxWait))); err != nil {
				return false, err
			}
		}
		if err := schedulerpkg.WaitForSchedulerDaemonExit(status.ProjectRoot, pid, maxWait); err != nil {
			logger := logging.GetLoggerFromProfile(strutil.OrDefault(ctx.Profile, schedulerProfileSystem))
			if errWrite := schedulerpkg.WriteNoAutoRestartFile(projectRoot); errWrite != nil {
				schedulerpkg.SLog(logger).Debug("Failed to write no-auto-restart file after wait timeout").WithError(errWrite).Log()
			}
			if cmd != nil {
				if errOutput := cli.WriteOutput(cmd, []byte(fmt.Sprintf(
					"Daemon (PID %d) still running after %v wait (SIGTERM). PID file was kept so you can run stop again.\n"+paths.RewriteCanonicalCLIInvocations("Next: zqk scheduler stop --wait --max-wait <longer>, or zqk scheduler stop --force if stuck. Common causes: storage/hash drain, in-flight jobs, metrics flush.\n"),
					pid, maxWait))); errOutput != nil {
					schedulerpkg.SLog(logger).Debug("Failed to write stop timeout warning").WithError(errOutput).Log()
				}
			}
			return false, err
		}
		return true, nil
	default:
		pid, sigErr := schedulerpkg.SignalSchedulerByPID(status.ProjectRoot, syscall.SIGTERM)
		if sigErr != nil {
			return false, errfmt.Errorf(schedulerErrStopDaemonFmt, sigErr)
		}
		if cmd != nil {
			if err := cli.WriteOutput(cmd, []byte(fmt.Sprintf(schedulerStopSigtermMsgFmt, pid))); err != nil {
				return false, err
			}
			if err := cli.WriteOutput(cmd, []byte(paths.RewriteCanonicalCLIInvocations("Shutdown is in progress; check: zqk scheduler status. To wait: zqk scheduler stop --wait. To force: zqk scheduler stop --force.\n"))); err != nil {
				return false, err
			}
		}
		return false, nil
	}
}

func emitExternalStopCoordinatorAndLogs(ctx *cli.Context, cmd *cobra.Command, projectRoot, profile string, status *SchedulerStatus, forceKill, waitForExit, reportStopCompleted bool) {
	// Best-effort: emit stop event and log (may block briefly now that daemon is shutting down).
	// Use timeout to prevent hanging if storage initialization is slow
	stopCtx, stopCancel := context.WithTimeout(pkgctx.NewSystemContext(), schedulerCoordinatorTimeout)
	defer stopCancel()

	// Get storage provider with timeout to avoid blocking on slow initialization
	storageProviderCh := make(chan storagepkg.ObjectStorageProvider, 1)
	goroutinelabels.NewGoroutine("scheduler_core", "get storage provider").
		StartSimple(func() {
			storageProviderCh <- getStorageProviderForCoordinator(projectRoot)
		})
	var storageProvider storagepkg.ObjectStorageProvider
	select {
	case storageProvider = <-storageProviderCh:
	case <-stopCtx.Done():
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		logging.Fluent(logger).Warn("Storage provider initialization timed out during scheduler stop, continuing without event emission").Log()
	}

	if storageProvider != nil {
		stopFields := buildConfigAtShutdownFields(projectRoot)
		emitSchedulerStopEventViaCoordinator(
			stopCtx,
			projectRoot,
			storageProvider,
			"Stopping scheduler daemon",
			status.ProcessID,
			profile,
			stopFields,
		)
	}
	if err := schedulerpkg.WriteNoAutoRestartFile(projectRoot); err != nil {
		logger := logging.GetLoggerFromProfile(strutil.OrDefault(ctx.Profile, schedulerProfileSystem))
		schedulerpkg.SLog(logger).Debug("Failed to write no-auto-restart file after daemon stop").WithError(err).Log()
	}
	logger := logging.GetLoggerFromProfile(strutil.OrDefault(ctx.Profile, schedulerProfileSystem))
	if reportStopCompleted {
		schedulerpkg.SLog(logger).Info("Scheduler daemon stop requested (wait/force path completed)").
			Int("pid", status.ProcessID).
			Bool("force", forceKill).
			Bool("wait", waitForExit).
			Log()
		if cmd != nil {
			if err := cli.WriteOutput(cmd, []byte("Scheduler stop completed.\n")); err != nil {
				schedulerpkg.SLog(logger).Debug("Failed to write stop completion message").WithError(err).Log()
			}
		}
	} else if !forceKill && !waitForExit {
		schedulerpkg.SLog(logger).Info("Scheduler daemon stop initiated (async shutdown)").
			Int("pid", status.ProcessID).
			Log()
	}
}

// getStorageProviderForCoordinator returns a storage provider for coordinator events (best-effort).
// Uses global cache so we don't create another storage instance.
func getStorageProviderForCoordinator(projectRoot string) storagepkg.ObjectStorageProvider {
	if projectRoot == emptyValue {
		return nil
	}
	storageCtx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), 5*time.Second)
	defer cancel()
	provider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(storageCtx, projectRoot)
	if err != nil {
		return nil
	}
	return provider
}
