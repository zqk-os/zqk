package scheduler

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v3/process"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// HourglassCleanupHandler enforces the Hourglass protocol by terminating stalled agent builds
// strictly scoped to the configured projectRoot.
type HourglassCleanupHandler struct {
	logger      logging.Logger
	slog        *SchedulerLogRoot
	projectRoot string
}

// NewHourglassCleanupHandler creates a new handler.
func NewHourglassCleanupHandler() *HourglassCleanupHandler {
	return NewHourglassCleanupHandlerForProject(emptyValue)
}

// NewHourglassCleanupHandlerForProject creates a new handler scoped to projectRoot.
func NewHourglassCleanupHandlerForProject(projectRoot string) *HourglassCleanupHandler {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	return &HourglassCleanupHandler{
		logger:      logger,
		slog:        SLog(logger),
		projectRoot: cleanProjectRootForMatch(projectRoot),
	}
}

// SetProjectRoot sets the project root boundary for process cleanup.
func (h *HourglassCleanupHandler) SetProjectRoot(projectRoot string) {
	h.projectRoot = cleanProjectRootForMatch(projectRoot)
}

// pathWithinProjectRoot reports whether candidate is equal to cleanRoot or strictly inside it
// using an explicit path-separator boundary (never substring matching).
func pathWithinProjectRoot(candidate, cleanRoot string) bool {
	if cleanRoot == emptyValue {
		return false
	}
	cleanCand := cleanProjectRootForMatch(candidate)
	if cleanCand == emptyValue {
		return false
	}
	if cleanCand == cleanRoot {
		return true
	}
	if cleanRoot == string(filepath.Separator) {
		return strings.HasPrefix(cleanCand, string(filepath.Separator))
	}
	return strings.HasPrefix(cleanCand, cleanRoot+string(filepath.Separator))
}

// hourglassProcessBelongsToProjectRoot verifies that a process belongs strictly to projectRoot
// via its working directory or tokenized command-line path arguments (exact separator boundary).
func hourglassProcessBelongsToProjectRoot(cmdline, procCwd, projectRoot string) bool {
	cleanRoot := cleanProjectRootForMatch(projectRoot)
	if cleanRoot == emptyValue {
		return false
	}
	if procCwd != emptyValue && pathWithinProjectRoot(procCwd, cleanRoot) {
		return true
	}
	for _, tok := range tokenizeCommandLine(cmdline) {
		val := tok
		if eqIdx := strings.IndexByte(tok, '='); eqIdx >= 0 && eqIdx+1 < len(tok) {
			val = tok[eqIdx+1:]
		}
		if !filepath.IsAbs(val) {
			continue
		}
		if pathWithinProjectRoot(val, cleanRoot) {
			return true
		}
	}
	return false
}

func (h *HourglassCleanupHandler) schedulerLog() *SchedulerLogRoot {
	if h.slog != nil {
		return h.slog
	}
	return SLog(h.logger)
}

func (h *HourglassCleanupHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	jobID := emptyValue
	if job != nil {
		jobID = job.ID
	}
	h.schedulerLog().Info("hourglass_cleanup_job_start").
		JobID(jobID).
		Log()

	projectRoot := cleanProjectRootForMatch(h.projectRoot)
	if projectRoot == emptyValue && job != nil && job.EnvironmentVariables != nil {
		projectRoot = cleanProjectRootForMatch(job.EnvironmentVariables[zqkenv.ProjectRoot().Name()])
	}
	if projectRoot == emptyValue {
		// Fail closed: never scan and kill host-wide test processes without a project root boundary.
		h.schedulerLog().Warn("hourglass_cleanup_skipped_no_project_root").
			JobID(jobID).
			Log()
		return nil
	}

	procs, err := process.Processes()
	if err != nil {
		h.schedulerLog().Error("hourglass_cleanup_proc_list_failed", err).Log()
		return err
	}

	cutoffMinutes := 5
	targetSubstrings := []string{"go test", "mcp.test"}

	if job != nil && job.EnvironmentVariables != nil {
		if val, ok := job.EnvironmentVariables["HOURGLASS_CUTOFF_MINUTES"]; ok && val != emptyValue {
			if parsed, err := strconv.Atoi(val); err == nil && parsed > 0 {
				cutoffMinutes = parsed
			}
		}
		if val, ok := job.EnvironmentVariables["HOURGLASS_TARGET_SUBSTRINGS"]; ok && val != emptyValue {
			parts := strings.Split(val, ",")
			targetSubstrings = make([]string, 0, len(parts))
			for _, p := range parts {
				trimmed := strings.TrimSpace(p)
				if trimmed != "" {
					targetSubstrings = append(targetSubstrings, trimmed)
				}
			}
		}
	}

	cutoff := time.Now().Add(-time.Duration(cutoffMinutes) * time.Minute)
	killed := 0

	for _, p := range procs {
		cmdline, err := p.Cmdline()
		if err != nil || cmdline == "" {
			continue
		}

		isTarget := false
		for _, sub := range targetSubstrings {
			if strings.Contains(cmdline, sub) {
				isTarget = true
				break
			}
		}

		if !isTarget {
			continue
		}

		procCwd, _ := p.Cwd()
		if !hourglassProcessBelongsToProjectRoot(cmdline, procCwd, projectRoot) {
			continue
		}

		createTime, err := p.CreateTime()
		if err != nil {
			continue
		}

		startTime := time.UnixMilli(createTime)
		if startTime.Before(cutoff) {
			// Time to reap — log target PID, project root, signal, and reason before signaling.
			h.schedulerLog().Info("hourglass_cleanup_killing_stalled_process").
				Int("target_pid", int(p.Pid)).
				ProjectRoot(projectRoot).
				String("signal", syscall.SIGKILL.String()).
				String("reason", "hourglass_stalled_test_cleanup").
				String("cmdline", cmdline).
				Log()

			// Terminate hanging process
			err = p.Kill()
			if err == nil {
				killed++
			}
		}
	}

	h.schedulerLog().Info("hourglass_cleanup_job_completed").
		JobID(jobID).
		ProjectRoot(projectRoot).
		Int("killed_processes", killed).
		Log()

	return nil
}
