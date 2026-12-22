package scheduler

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/appledouble"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// LogRotator cleans up logs older than retention period
type LogRotator struct {
	logDir string
	logger logging.Logger
}

// NewLogRotator creates a new log rotator
func NewLogRotator(logDir string, logger logging.Logger) LogRotatorInterface {
	return &LogRotator{logDir: logDir, logger: logger}
}

func (r *LogRotator) Rotate(ctx context.Context, retention time.Duration) error {
	if r == nil {
		return fmt.Errorf("log rotator is nil")
	}
	logDir := strings.TrimSpace(r.logDir)
	if logDir == "" {
		return fmt.Errorf("log rotator directory is empty")
	}
	if retention <= 0 {
		return fmt.Errorf("log retention must be positive, got %v", retention)
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	cutoff := time.Now().Add(-retention)
	return filepath.Walk(logDir, func(path string, info fileutil.FileInfo, err error) error { //nolint:gosec // G122: walks scheduler-owned log directory skipping non-regular files
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || info == nil {
			logging.LogSwallowedError(err)
			return nil
		}
		if !info.Mode().IsRegular() || appledouble.SkipPathInTreeWalk(path) {
			return nil
		}
		if info.ModTime().Before(cutoff) {
			return fileutil.Remove(path)
		}
		return nil
	})
}
