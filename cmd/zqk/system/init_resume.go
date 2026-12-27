package system

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// initIncompleteMarkerName lives under .zqk/state while a greenfield init has not passed its
// final durability barrier, so a rerun after an interruption resumes instead of refusing with
// "project already initialized".
const initIncompleteMarkerName = "init_incomplete.json"

func initIncompleteMarkerPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, initIncompleteMarkerName)
}

func hasInitIncompleteMarker(projectRoot string) bool {
	return fileutil.Exists(initIncompleteMarkerPath(projectRoot))
}

func markInitIncomplete(projectRoot string) error {
	payload := fmt.Sprintf("{\"started_at\":%q}\n", time.Now().UTC().Format(time.RFC3339))
	if err := fileutil.WriteDurableFile(initIncompleteMarkerPath(projectRoot), []byte(payload), paths.FilePerm644); err != nil {
		return errfmt.Newf("write init progress marker").Wrap(err)
	}
	return nil
}

func clearInitIncomplete(projectRoot string) error {
	markerPath := initIncompleteMarkerPath(projectRoot)
	if err := fileutil.RemoveFile(markerPath); err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return errfmt.Newf("remove init progress marker").Wrap(err)
	}
	return fileutil.SyncDir(filepath.Dir(markerPath))
}

// resumeInterruptedGreenfieldInit reports whether a previous greenfield init stopped before its
// durability barrier; the rerun then rewrites the init-owned files as if --force were given.
func resumeInterruptedGreenfieldInit(projectRoot string, force bool, logger logging.Logger) bool {
	if force || !hasInitIncompleteMarker(projectRoot) {
		return force
	}
	logging.Fluent(logger).Warn("Resuming interrupted initialization; re-running all init steps").
		String(initLogFieldPath, initIncompleteMarkerPath(projectRoot)).
		Log()
	return true
}

// initDurabilityBarrierTimeout bounds the end-of-init barrier. The barrier ignores cancellation of
// the command context (the CLI idle watchdog cancels it after quiet periods under host load).
const initDurabilityBarrierTimeout = 2 * time.Minute

// commitInitDurability runs the single end-of-init durability barrier and then clears the
// progress marker. On failure the marker stays so the next init resumes.
func commitInitDurability(ctx context.Context, projectRoot string, barrier func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	barrierCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), initDurabilityBarrierTimeout)
	defer cancel()
	if err := barrier(barrierCtx); err != nil {
		return errfmt.Newf("init durability barrier failed; re-run init to resume").Wrap(err)
	}
	return clearInitIncomplete(projectRoot)
}
