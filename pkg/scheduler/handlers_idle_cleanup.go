package scheduler

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Stalled background process pid stamp files older than this are removed.
const stalePidFileAfter = 24 * time.Hour

type IdleCleanupHandler struct {
	projectRoot string
	logger      logging.Logger
	storage     storagepkg.ObjectStorageProvider
	// openFiles checks whether a worktree is in use; nil uses the system probe.
	openFiles diskmaint.OpenFileProbe
}

func NewIdleCleanupHandler(projectRoot string, logger logging.Logger, storage storagepkg.ObjectStorageProvider) *IdleCleanupHandler {
	return &IdleCleanupHandler{
		projectRoot: projectRoot,
		logger:      logger,
		storage:     storage,
	}
}

func (h *IdleCleanupHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	slog := SLog(h.logger)
	slog.Info("idle_cleanup_start").JobID(job.ID).Log()

	removed := h.reapEndedWorktrees(ctx, slog)

	// Terminate idle agents and stalled background builds (pid stamp files).
	files, err := fileutil.ReadDir(filepath.Join(h.projectRoot, paths.ProjectDataDir, "run"))
	if err == nil {
		for _, f := range files {
			if strings.HasSuffix(f.Name(), ".pid") {
				pidPath := filepath.Join(h.projectRoot, paths.ProjectDataDir, "run", f.Name())
				if stat, err := fileutil.Stat(pidPath); err == nil {
					if time.Since(stat.ModTime()) > stalePidFileAfter {
						slog.Info("Terminating stalled process from pid file").String("pid_file", pidPath).Log()
						logging.LogSwallowedError(fileutil.Remove(pidPath))
					}
				}
			}
		}
	}

	rootRemoved := 0
	var rootBytesReclaimed int64
	if strings.TrimSpace(h.projectRoot) != "" {
		sweep, sweepErr := resourcehygiene.CleanRootBuildArtifacts(h.projectRoot, resourcehygiene.DefaultRootBuildArtifactOptions())
		if sweepErr != nil {
			slog.Warn("idle_cleanup_root_artifacts_failed").JobID(job.ID).WithError(sweepErr).Log()
		} else if sweep != nil {
			rootRemoved = sweep.RemovedCount
			rootBytesReclaimed = sweep.BytesReclaimed
		}
	}

	slog.Info("idle_cleanup_complete").
		JobID(job.ID).
		Int("worktrees_removed", removed).
		Int("root_artifacts_removed", rootRemoved).
		Int("root_bytes_reclaimed", int(rootBytesReclaimed)).
		Log()
	return nil
}

// reapEndedWorktrees removes git worktrees only through the disk maintenance
// reaper: the task must have ended and the worktree must be clean, unlocked,
// unused and merged. Everything else is logged and kept.
func (h *IdleCleanupHandler) reapEndedWorktrees(ctx context.Context, slog *SchedulerLogRoot) int {
	if strings.TrimSpace(h.projectRoot) == "" {
		return 0
	}
	cfg, err := diskmaint.LoadConfig(h.projectRoot)
	if err != nil {
		slog.Warn("idle_cleanup_worktree_config_invalid").WithError(err).Log()
		return 0
	}
	if !cfg.Enabled || !cfg.Worktrees.Enabled {
		return 0
	}
	probe := h.openFiles
	if probe == nil {
		probe = diskmaint.DefaultOpenFileProbe()
	}
	res := diskmaint.ReapWorktrees(ctx, diskmaint.WorktreeRequest{
		RepoRoot:        h.projectRoot,
		BaseRef:         cfg.Worktrees.BaseRef,
		AgentContainers: diskmaint.AgentWorktreeContainers(h.projectRoot),
		TaskStatus:      diskmaint.StorageTaskStatus(h.storage, pkgctx.NewSystemSecurityContext()),
		Probe:           probe,
	})
	for _, rm := range res.Removals {
		slog.Info("Removed ended agent worktree").Path(rm.Path).String("task", rm.Task).String("reason", rm.Reason).Log()
	}
	for _, s := range res.Skipped {
		if s.Reason != diskmaint.SkipPrimaryCheckout {
			slog.Debug("Kept worktree").Path(s.Path).String("reason", s.Reason).String("detail", s.Detail).Log()
		}
	}
	if res.Error != "" {
		slog.Debug("idle_cleanup_worktree_reap_incomplete").String("error", res.Error).Log()
	}
	return len(res.Removals)
}

func runGitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := execwrap.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return string(out), err
}

func runGit(ctx context.Context, dir string, args ...string) error {
	cmd := execwrap.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	return cmd.Run()
}
