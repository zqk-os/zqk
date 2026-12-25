package scheduler

import (
	"context"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

type LogRotatorHandler struct {
	projectRoot string
	logger      logging.Logger
}

// NewLogRotatorHandler creates a new log rotator handler
func NewLogRotatorHandler(projectRoot string, logger logging.Logger) LogRotatorHandlerInterface {
	return &LogRotatorHandler{projectRoot: projectRoot, logger: logger}
}

func (h *LogRotatorHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	rotator := NewLogRotator(filepath.Join(h.projectRoot, paths.ProjectDataDir, paths.LogsDir), h.logger)
	if err := rotator.Rotate(ctx, 7*24*time.Hour); err != nil {
		return err
	}

	// Stream Segment Garbage Collection
	for _, kind := range storage.StreamStorageEnabledKindsList() {
		if err := storage.CompactStreamRegistryForKind(h.projectRoot, kind); err != nil {
			SLog(h.logger).Warn("Failed to compact stream registry for kind").
				String("kind", kind).
				WithError(err).
				Log()
		}
	}
	storage.GCOrphanedStreamSegmentsForAllKinds(h.projectRoot)

	return nil
}
