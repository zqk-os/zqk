package cleanup

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// RunQuarantine scans ctx.QuarantineRoot and removes (or reports in dry-run mode)
// YAML files older than ctx.OlderThan.
func RunQuarantine(ctx *QuarantineContext) (removed int, errs []error) {
	if ctx == nil {
		return 0, []error{errfmt.Errorf("cleanup quarantine context is nil")}
	}
	if strings.TrimSpace(ctx.QuarantineRoot) == "" {
		return 0, []error{errfmt.Errorf("quarantine root is empty")}
	}
	if ctx.OlderThan < 0 {
		return 0, []error{errfmt.Errorf("older-than duration must be non-negative: %s", ctx.OlderThan)}
	}
	info, err := fileutil.Stat(ctx.QuarantineRoot)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return 0, nil
		}
		return 0, []error{err}
	}
	if !info.IsDir() {
		return 0, []error{errfmt.Errorf("quarantine path is not a directory: %s", ctx.QuarantineRoot)}
	}

	logger := resolveLogger(ctx.Logger)
	cutoff := time.Now().Add(-ctx.OlderThan)
	walkErr := filepath.Walk(ctx.QuarantineRoot, func(path string, entry fileutil.FileInfo, err error) error {
		if err != nil {
			logging.LogSwallowedError(err)
			return nil
		}
		if entry.IsDir() || !fileutil.IsYAMLPath(path) || entry.ModTime().After(cutoff) {
			return nil
		}
		if ctx.DryRun {
			if ctx.Verbose {
				logging.Fluent(logger).Info("Would remove (older than threshold)").
					Path(path).
					String("mod_time", entry.ModTime().Format(time.RFC3339)).
					Log()
			}
			removed++
			return nil
		}
		if rmErr := fileutil.Remove(path); rmErr != nil {
			errs = append(errs, errfmt.Errorf("remove %s: %w", path, rmErr))
			return nil
		}
		removed++
		if ctx.Verbose {
			logging.Fluent(logger).Debug("Removed quarantined file").Path(path).Log()
		}
		return nil
	})
	if walkErr != nil {
		errs = append(errs, walkErr)
	}
	return removed, errs
}
