package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

type healthCheckExitError struct {
	code int
	msg  string
}

func (e *healthCheckExitError) Error() string {
	return e.msg
}

func (e *healthCheckExitError) ExitCode() int {
	return e.code
}

// healthCheckReport is the structured stdout payload for `zqk scheduler health-check`.
type healthCheckReport struct {
	Status             string `json:"status" yaml:"status"`
	Healthy            bool   `json:"healthy" yaml:"healthy"`
	ExitCode           int    `json:"exit_code" yaml:"exit_code"`
	Alive              bool   `json:"alive" yaml:"alive"`
	EnabledTimerJobs   int    `json:"enabled_timer_jobs" yaml:"enabled_timer_jobs"`
	LastKeepAlive      string `json:"last_keep_alive,omitempty" yaml:"last_keep_alive,omitempty"`
	Age                string `json:"age,omitempty" yaml:"age,omitempty"`
	Reason             string `json:"reason,omitempty" yaml:"reason,omitempty"`
	Message            string `json:"message" yaml:"message"`
	RemediationCommand string `json:"remediation_command,omitempty" yaml:"remediation_command,omitempty"`
}

// NewHealthCheckCmd creates the health-check command
// This command runs externally (not inside the scheduler daemon) to check if the daemon is alive
// It can be run via cron or other external monitoring tools
func NewHealthCheckCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Check scheduler daemon health (external health check)",
		"Check if the scheduler daemon is running and healthy.",
		"",
		"This command runs externally (not inside the scheduler daemon) and can be used",
		"by monitoring systems, cron jobs, or other external tools to detect if the",
		"scheduler daemon is down.",
		"",
		"Exit codes:",
		"  0 - Scheduler is healthy (running and responsive)",
		"  1 - Scheduler is unhealthy (down but should be running, or keep-alive is stale)",
		"  2 - Error checking scheduler status",
		"",
		"This command checks:",
		"  - PID file exists and process is running",
		"  - Keep-alive file is fresh (updated within last 2 minutes)",
		"  - If enabled timer jobs exist, daemon must be running",
	).
		ExcludeCommonFlags()

	healthCheckCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSchedulerHealthCheckCommandBuilder(), &cobra.Command{
		Use:           "health-check",
		SilenceErrors: true,
		SilenceUsage:  true,
	})
	cli.BindAsyncProgress(healthCheckCmd, runHealthCheck)

	// Apply help builder to command
	helpBuilder.ApplyToCommand(healthCheckCmd)

	// Add common flags
	cli.AddCommonFlags(healthCheckCmd)

	return healthCheckCmd
}

func runHealthCheck(cmd *cobra.Command, _ []string) error {
	defer func() {
		if closeErr := logging.CloseGlobalRouter(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	projectRoot, err := resolveCommandProjectRoot(cmd)
	if err != nil {
		return err
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	isAlive, lastKeepAlive, err := scheduler.IsSchedulerAlive(projectRoot)
	if err != nil {
		logging.Fluent(logger).Error("Failed to check scheduler status", err).Log()
		return failHealthCheckError(cmd, 2, false, "status_check_failed", fmt.Sprintf("Failed to check scheduler status: %v", err))
	}

	storageProvider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(pkgctx.NewSystemContext(), projectRoot)
	if err != nil {
		logging.Fluent(logger).Error("Failed to create storage factory", err).Log()
		return failHealthCheckError(cmd, 2, isAlive, "storage_init_failed", fmt.Sprintf("Failed to create storage factory: %v", err))
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	enabledTimerJobs, err := countEnabledTimerJobs(storageProvider, secCtx)
	if err != nil {
		logging.Fluent(logger).Error("Failed to query scheduler jobs", err).Log()
		return failHealthCheckError(cmd, 2, isAlive, "job_query_failed", fmt.Sprintf("Failed to query scheduler jobs: %v", err))
	}

	hasEnabledTimerJobs := enabledTimerJobs > 0
	now := time.Now().UTC()
	lastKeepAliveStr, ageStr, age := formatKeepAliveAge(lastKeepAlive)

	if !isAlive {
		return handleHealthCheckNotAlive(cmd, logger, projectRoot, storageProvider, secCtx, now, enabledTimerJobs, hasEnabledTimerJobs, lastKeepAlive, lastKeepAliveStr, ageStr)
	}

	if !lastKeepAlive.IsZero() && age > scheduler.DefaultKeepAliveTimeout {
		return handleHealthCheckStaleKeepAlive(cmd, logger, projectRoot, storageProvider, secCtx, now, enabledTimerJobs, lastKeepAliveStr, ageStr)
	}

	return handleHealthCheckHealthy(cmd, logger, projectRoot, enabledTimerJobs, hasEnabledTimerJobs, lastKeepAlive, lastKeepAliveStr, ageStr)
}

func failHealthCheckError(cmd *cobra.Command, exitCode int, isAlive bool, reason, message string) error {
	rep := healthCheckReport{
		Status:   "error",
		Healthy:  false,
		ExitCode: exitCode,
		Alive:    isAlive,
		Reason:   reason,
		Message:  message,
	}
	if emitErr := emitHealthCheckReport(cmd, rep); emitErr != nil {
		return emitErr
	}
	return &healthCheckExitError{code: exitCode, msg: rep.Message}
}

func countEnabledTimerJobs(storageProvider storagepkg.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) (int, error) {
	storageCtx := pkgctx.GetStorageContext()
	filters := map[string]any{
		objects.FieldKeyEnabled:            true,
		objects.FieldKeyTriggerType:        schedulerTriggerTimer,
		objects.FieldKeyScheduleExpression: map[string]any{"$ne": ""},
	}
	jobResult, err := storageProvider.List(pkgctx.NewSystemContext(), secCtx, storageCtx, storagepkg.ListFilter{
		Kind:    schedulerKindJob,
		Filters: filters,
	})
	if err != nil {
		return 0, err
	}
	return len(jobResult.Objects), nil
}

func formatKeepAliveAge(lastKeepAlive time.Time) (lastKeepAliveStr, ageStr string, age time.Duration) {
	if !lastKeepAlive.IsZero() {
		age = time.Since(lastKeepAlive)
		lastKeepAliveStr = lastKeepAlive.Format(time.RFC3339)
		ageStr = age.Round(time.Second).String()
	}
	return lastKeepAliveStr, ageStr, age
}

func handleHealthCheckNotAlive(
	cmd *cobra.Command,
	logger logging.Logger,
	projectRoot string,
	storageProvider storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	now time.Time,
	enabledTimerJobs int,
	hasEnabledTimerJobs bool,
	lastKeepAlive time.Time,
	lastKeepAliveStr, ageStr string,
) error {
	if hasEnabledTimerJobs {
		recordExternalHealthMetric(storageProvider, secCtx, now, 1, enabledTimerJobs, 0, 0, 0)
		msg := "Scheduler daemon is not running but has enabled timer jobs"
		writeDaemonUnhealthyFile(projectRoot, "daemon_not_running", enabledTimerJobs, msg)
		logging.Fluent(logger).Error("CRITICAL: Scheduler daemon is not running but has enabled timer jobs", nil).
			Int("enabled_timer_jobs", enabledTimerJobs).
			Log()
		if !lastKeepAlive.IsZero() {
			logging.Fluent(logger).Warn("Last keep-alive").
				String("last_keep_alive", lastKeepAliveStr).
				String("age", ageStr).
				Log()
		}
		logging.Fluent(logger).Info(paths.RewriteCanonicalCLIInvocations("Start the daemon with: zqk scheduler start")).Log()
		rep := healthCheckReport{
			Status:             "unhealthy",
			Healthy:            false,
			ExitCode:           1,
			Alive:              false,
			EnabledTimerJobs:   enabledTimerJobs,
			LastKeepAlive:      lastKeepAliveStr,
			Age:                ageStr,
			Reason:             "daemon_not_running",
			Message:            msg,
			RemediationCommand: paths.CLIUsage("scheduler", "start"),
		}
		if emitErr := emitHealthCheckReport(cmd, rep); emitErr != nil {
			return emitErr
		}
		return &healthCheckExitError{code: 1, msg: msg}
	}
	removeDaemonUnhealthyFile(projectRoot)
	msg := "Scheduler daemon is not running (no enabled timer jobs)"
	logging.Fluent(logger).Info("OK: " + msg).Log()
	rep := healthCheckReport{
		Status:           "healthy",
		Healthy:          true,
		ExitCode:         0,
		Alive:            false,
		EnabledTimerJobs: 0,
		LastKeepAlive:    lastKeepAliveStr,
		Age:              ageStr,
		Message:          msg,
	}
	return emitHealthCheckReport(cmd, rep)
}

func handleHealthCheckStaleKeepAlive(
	cmd *cobra.Command,
	logger logging.Logger,
	projectRoot string,
	storageProvider storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	now time.Time,
	enabledTimerJobs int,
	lastKeepAliveStr, ageStr string,
) error {
	recordExternalHealthMetric(storageProvider, secCtx, now, 1, enabledTimerJobs, 0, 0, 0)
	msg := "Scheduler keep-alive is stale; daemon may be hung or dead"
	writeDaemonUnhealthyFile(projectRoot, "keep_alive_stale", enabledTimerJobs, msg)
	logging.Fluent(logger).Warn("Scheduler keep-alive is stale").
		String("age", ageStr).
		String("max", scheduler.DefaultKeepAliveTimeout.String()).
		String("last_keep_alive", lastKeepAliveStr).
		Log()
	rep := healthCheckReport{
		Status:             "unhealthy",
		Healthy:            false,
		ExitCode:           1,
		Alive:              true,
		EnabledTimerJobs:   enabledTimerJobs,
		LastKeepAlive:      lastKeepAliveStr,
		Age:                ageStr,
		Reason:             "keep_alive_stale",
		Message:            msg,
		RemediationCommand: paths.CLIUsage("scheduler", "start"),
	}
	if emitErr := emitHealthCheckReport(cmd, rep); emitErr != nil {
		return emitErr
	}
	return &healthCheckExitError{code: 1, msg: msg}
}

func handleHealthCheckHealthy(
	cmd *cobra.Command,
	logger logging.Logger,
	projectRoot string,
	enabledTimerJobs int,
	hasEnabledTimerJobs bool,
	lastKeepAlive time.Time,
	lastKeepAliveStr, ageStr string,
) error {
	removeDaemonUnhealthyFile(projectRoot)
	msg := "Scheduler daemon is healthy"
	logging.Fluent(logger).Info("OK: " + msg).Log()
	if !lastKeepAlive.IsZero() {
		logging.Fluent(logger).Info("Last keep-alive").
			String("last_keep_alive", lastKeepAliveStr).
			String("age", ageStr).
			Log()
	}
	if hasEnabledTimerJobs {
		logging.Fluent(logger).Info("Enabled timer jobs").
			Int("count", enabledTimerJobs).
			Log()
	}
	rep := healthCheckReport{
		Status:           "healthy",
		Healthy:          true,
		ExitCode:         0,
		Alive:            true,
		EnabledTimerJobs: enabledTimerJobs,
		LastKeepAlive:    lastKeepAliveStr,
		Age:              ageStr,
		Message:          msg,
	}
	return emitHealthCheckReport(cmd, rep)
}

func emitHealthCheckReport(cmd *cobra.Command, rep healthCheckReport) error {
	format := cli.GetFormat(cmd)
	switch format {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, rep)
	default:
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %s\n", strings.ToUpper(rep.Status), rep.Message)
		if rep.Reason != "" {
			fmt.Fprintf(&b, "reason: %s\n", rep.Reason)
		}
		if rep.LastKeepAlive != "" {
			fmt.Fprintf(&b, "last_keep_alive: %s (age: %s)\n", rep.LastKeepAlive, rep.Age)
		}
		fmt.Fprintf(&b, "alive: %t, enabled_timer_jobs: %d\n", rep.Alive, rep.EnabledTimerJobs)
		return cli.WriteOutput(cmd, []byte(b.String()))
	}
}

// daemonUnhealthyPayload is the JSON written to .zqk/scheduler/daemon-unhealthy.json when health-check finds the daemon down or stale.
type daemonUnhealthyPayload struct {
	Reason             string `json:"reason"`
	CheckedAt          string `json:"checked_at"`
	EnabledTimerJobs   int    `json:"enabled_timer_jobs"`
	Message            string `json:"message"`
	RemediationCommand string `json:"remediation_command"`
}

func daemonUnhealthyPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerDir, paths.SchedulerDaemonUnhealthyFile)
}

func writeDaemonUnhealthyFile(projectRoot, reason string, enabledTimerJobs int, message string) {
	path := daemonUnhealthyPath(projectRoot)
	dir := filepath.Dir(path)
	if err := fileutil.MkdirAll(dir, paths.DirPerm750); err != nil {
		return
	}
	payload := daemonUnhealthyPayload{
		Reason:             reason,
		CheckedAt:          zqktime.NowRFC3339UTC(),
		EnabledTimerJobs:   enabledTimerJobs,
		Message:            message,
		RemediationCommand: paths.CLIUsage("scheduler", "start"),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if err := fileutil.WriteFile(path, data, paths.FilePerm600); err != nil {
		logging.LogSwallowedError(err)
	}
}

func removeDaemonUnhealthyFile(projectRoot string) {
	if err := fileutil.Remove(daemonUnhealthyPath(projectRoot)); err != nil && !errors.Is(err, os.ErrNotExist) {
		logging.LogSwallowedError(err)
	}
}

// recordExternalHealthMetric records a scheduler health metric from outside the daemon
// This is used by the external health check command to record critical issues
func recordExternalHealthMetric(storageProvider storagepkg.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, timestamp time.Time, healthChecks, missedTriggers, recoveredJobs, cronRestarts int, healthCheckDuration time.Duration) {
	// Only record if there are non-zero values (to avoid noise)
	if healthChecks == 0 && missedTriggers == 0 && recoveredJobs == 0 && cronRestarts == 0 {
		return
	}

	// Determine actor
	actor := secCtx.AccountID
	if actor == emptyValue {
		actor = "system"
	}

	// Generate metric ID - scheduler_health_metric uses SHM- prefix
	metricID := fmt.Sprintf("SHM-%d", timestamp.Unix())

	// Create metric object using scheduler_health_metric spec
	metricData := map[string]any{
		objects.FieldKeyID:              metricID,
		objects.FieldKeyKind:            objects.KindSchedulerHealthMetric,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:          objects.ObjectStatusActive,
		objects.FieldKeyCreatedAt:       timestamp.Format(time.RFC3339),
		objects.FieldKeyCreatedBy:       actor,
		objects.FieldKeyUpdatedAt:       timestamp.Format(time.RFC3339),
		objects.FieldKeyUpdatedBy:       actor,
		objects.FieldKeyMetricType:      "system", // Required: enum value
		objects.FieldKeySource:          "scheduler_external_health_check",
		objects.FieldKeyCollectionCount: 1,                              // Required: non-negative integer
		objects.FieldKeyFirstSeen:       timestamp.Format(time.RFC3339), // Required: ISO 8601 timestamp
		objects.FieldKeyLastSeen:        timestamp.Format(time.RFC3339), // Required: ISO 8601 timestamp
		objects.FieldKeyTags:            []string{"scheduler", "health", "monitoring", "external"},
		// Health-specific fields (from scheduler_health_metric spec)
		objects.FieldKeyHealthChecks:           healthChecks,
		objects.FieldKeyMissedTriggers:         missedTriggers,
		objects.FieldKeyRecoveredJobs:          recoveredJobs,
		objects.FieldKeyCronRestarts:           cronRestarts,
		objects.FieldKeyHealthCheckDurationMs:  float64(healthCheckDuration.Milliseconds()),
		objects.FieldKeyMeasurementWindowStart: timestamp.Format(time.RFC3339),
		objects.FieldKeyMeasurementWindowEnd:   timestamp.Format(time.RFC3339),
	}

	// Try to create the metric object (best effort - don't fail if it errors)
	ctx := pkgctx.NewSystemContext()
	if err := storageProvider.Create(ctx, secCtx, metricData); err != nil {
		// Silently fail - metrics are best effort and we don't want to break the health check
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error("Failed to record external health metric", err).Log()
	}
}
