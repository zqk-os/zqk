package logging

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// RollingPolicy defines how log files should be rotated
type RollingPolicy struct {
	// Strategy determines the rotation strategy
	// Options: "size", "time", "size_and_time", "none"
	// Default: "size"
	Strategy string `yaml:"strategy"`

	// Size-based rotation (used by "size" and "size_and_time" strategies)
	MaxSize  int64 `yaml:"max_size"`  // Maximum file size in bytes before rotation (default: 10MB)
	MaxFiles int   `yaml:"max_files"` // Maximum number of rotated files to retain (default: 5)

	// Time-based rotation (used by "time" and "size_and_time" strategies)
	MaxAge      string `yaml:"max_age"`      // Maximum age of log files (e.g., "24h", "7d", "30d")
	RotateEvery string `yaml:"rotate_every"` // Rotate every N time units (e.g., "1d", "1h")
}

// DefaultRollingPolicy returns a default rolling policy (2MB max per file, 3 rotated backups)
// so human and structured logs stay bounded and agent-readable.
func DefaultRollingPolicy() RollingPolicy {
	return RollingPolicy{
		Strategy: "size",
		MaxSize:  2 * 1024 * 1024, // 2MB
		MaxFiles: 3,
	}
}

// RollingWriter is an interface for rolling log writers
type RollingWriter interface {
	io.Writer
	io.Closer
	Sync() error
}

// RollingWriterFactory creates rolling writers based on policy
type RollingWriterFactory struct{}

// NewRollingWriterFactory creates a new factory
func NewRollingWriterFactory() *RollingWriterFactory {
	return &RollingWriterFactory{}
}

// CreateWriter creates a rolling writer based on the policy
func (f *RollingWriterFactory) CreateWriter(filePath string, policy RollingPolicy) (RollingWriter, error) {
	// Normalize strategy
	strategy := strings.ToLower(policy.Strategy)
	if strategy == emptyValue {
		strategy = "size"
	}

	switch strategy {
	case "none", "disabled":
		// No rolling - use simple file writer
		return f.createSimpleWriter(filePath)
	case "size":
		return f.createSizeBasedWriter(filePath, policy)
	case "time":
		return f.createTimeBasedWriter(filePath, policy)
	case "size_and_time":
		return f.createSizeAndTimeWriter(filePath, policy)
	default:
		// Default to size-based
		return f.createSizeBasedWriter(filePath, policy)
	}
}

// createSimpleWriter creates a simple file writer without rolling
func (f *RollingWriterFactory) createSimpleWriter(filePath string) (RollingWriter, error) {
	if err := fileutil.EnsureDir(filepath.Dir(filePath)); err != nil {
		return nil, errfmt.Newf("failed to create log directory").Wrap(err)
	}

	file, err := fileutil.OpenFile(filePath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if err != nil {
		return nil, errfmt.Newf("failed to open log file").Wrap(err)
	}

	return &simpleFileWriter{file: file}, nil
}

func normalizeSizeBasedRollingConfig(config SizeBasedRollingConfig) SizeBasedRollingConfig {
	defaults := DefaultRollingPolicy()
	if config.MaxSize <= 0 {
		config.MaxSize = defaults.MaxSize
	}
	if config.MaxFiles <= 0 {
		config.MaxFiles = defaults.MaxFiles
	}
	return config
}

// createSizeBasedWriter creates a size-based rolling writer
func (f *RollingWriterFactory) createSizeBasedWriter(filePath string, policy RollingPolicy) (RollingWriter, error) {
	config := normalizeSizeBasedRollingConfig(SizeBasedRollingConfig{
		MaxSize:  policy.MaxSize,
		MaxFiles: policy.MaxFiles,
	})
	return NewSizeBasedRollingWriter(filePath, config)
}

// createTimeBasedWriter creates a time-based rolling writer
func (f *RollingWriterFactory) createTimeBasedWriter(filePath string, policy RollingPolicy) (RollingWriter, error) {
	interval, err := rotationInterval(policy)
	if err != nil {
		return nil, err
	}
	base, err := f.createSizeBasedWriter(filePath, RollingPolicy{
		MaxSize:  1 << 62,
		MaxFiles: policy.MaxFiles,
	})
	if err != nil {
		return nil, err
	}
	sizeWriter, ok := base.(*SizeBasedRollingWriter)
	if !ok {
		return nil, errfmt.Errorf("time-based rotation requires a size-based writer")
	}
	return &timeBasedRollingWriter{SizeBasedRollingWriter: sizeWriter, interval: interval, openedAt: time.Now()}, nil
}

// createSizeAndTimeWriter creates a combined size and time-based rolling writer
func (f *RollingWriterFactory) createSizeAndTimeWriter(filePath string, policy RollingPolicy) (RollingWriter, error) {
	interval, err := rotationInterval(policy)
	if err != nil {
		return nil, err
	}
	base, err := f.createSizeBasedWriter(filePath, policy)
	if err != nil {
		return nil, err
	}
	sizeWriter, ok := base.(*SizeBasedRollingWriter)
	if !ok {
		return nil, errfmt.Errorf("combined rotation requires a size-based writer")
	}
	return &timeBasedRollingWriter{SizeBasedRollingWriter: sizeWriter, interval: interval, openedAt: time.Now()}, nil
}

func rotationInterval(policy RollingPolicy) (time.Duration, error) {
	spec := strings.TrimSpace(policy.RotateEvery)
	if spec == "" {
		spec = strings.TrimSpace(policy.MaxAge)
	}
	if spec == "" {
		return 24 * time.Hour, nil
	}
	if strings.HasSuffix(spec, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(spec, "d"))
		if err != nil || days <= 0 {
			return 0, errfmt.Errorf("invalid rotation interval %q", spec)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(spec)
	if err != nil || d <= 0 {
		return 0, errfmt.Errorf("invalid rotation interval %q", spec)
	}
	return d, nil
}

type timeBasedRollingWriter struct {
	*SizeBasedRollingWriter
	interval time.Duration
	openedAt time.Time
}

func (w *timeBasedRollingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.currentFile != nil && w.currentSize > 0 && time.Since(w.openedAt) >= w.interval {
		if err := w.rotateLocked(); err != nil {
			w.mu.Unlock()
			return 0, errfmt.Newf("failed to rotate log file by time").Wrap(err)
		}
		w.openedAt = time.Now()
	}
	w.mu.Unlock()
	return w.SizeBasedRollingWriter.Write(p)
}

// simpleFileWriter is a simple file writer without rolling
type simpleFileWriter struct {
	file *fileutil.File
	mu   sync.Mutex
}

func (w *simpleFileWriter) Write(p []byte) (n int, err error) {
	var writeN int
	var writeErr error
	err = concurrency.WithLockCtx(
		&w.mu,
		pkgctx.NewSystemContext(),
		"simple_file_writer_write",
		func() error {
			if w.file == nil {
				return errfmt.Errorf("cannot write to closed log writer")
			}
			writeN, writeErr = w.file.Write(p)
			return writeErr
		},
	)
	return writeN, err
}

func (w *simpleFileWriter) Close() error {
	var file *fileutil.File
	if err := concurrency.WithLockCtx(
		&w.mu,
		pkgctx.NewSystemContext(),
		"simple_file_writer_close",
		func() error {
			file = w.file
			w.file = nil
			return nil
		},
	); err != nil {
		return err
	}
	if file != nil {
		return file.Close()
	}
	return nil
}

func (w *simpleFileWriter) Sync() error {
	var file *fileutil.File
	if err := concurrency.WithLockCtx(
		&w.mu,
		pkgctx.NewSystemContext(),
		"simple_file_writer_sync",
		func() error {
			file = w.file
			return nil
		},
	); err != nil {
		return err
	}
	if file != nil {
		return file.Sync()
	}
	return nil
}

// SizeBasedRollingConfig configures size-based rolling behavior
type SizeBasedRollingConfig struct {
	MaxSize  int64 // Maximum file size before rotation (bytes)
	MaxFiles int   // Maximum number of rotated files to retain
}

// SizeBasedRollingWriter implements size-based rolling
type SizeBasedRollingWriter struct {
	basePath      string
	maxSize       int64
	maxFiles      int
	currentFile   *fileutil.File
	currentSize   int64
	mu            sync.Mutex
	rotationCount int
}

// NewSizeBasedRollingWriter creates a new size-based rolling writer
func NewSizeBasedRollingWriter(basePath string, config SizeBasedRollingConfig) (*SizeBasedRollingWriter, error) {
	config = normalizeSizeBasedRollingConfig(config)

	// Create directory if needed
	if err := fileutil.EnsureDir(filepath.Dir(basePath)); err != nil {
		return nil, errfmt.Newf("failed to create log directory").Wrap(err)
	}

	// Open or create the initial file
	f, err := fileutil.OpenFile(basePath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if err != nil {
		return nil, errfmt.Newf("failed to open log file").Wrap(err)
	}

	// Get current file size
	stat, err := f.Stat()
	if err != nil {
		recordInternalLoggingError(f.Close())
		return nil, errfmt.Newf("failed to stat log file").Wrap(err)
	}

	rtw := &SizeBasedRollingWriter{
		basePath:      basePath,
		maxSize:       config.MaxSize,
		maxFiles:      config.MaxFiles,
		currentFile:   f,
		currentSize:   stat.Size(),
		rotationCount: 0,
	}

	return rtw, nil
}

// Write implements io.Writer interface
func (rtw *SizeBasedRollingWriter) Write(p []byte) (n int, err error) {
	var writeN int
	var writeErr error
	err = concurrency.WithLockCtx(
		&rtw.mu,
		pkgctx.NewSystemContext(),
		"rolling_writer_write",
		func() error {
			if rtw.currentFile == nil {
				return errfmt.Errorf("cannot write to closed rolling log writer")
			}
			// Refresh on-disk size so concurrent processes appending to the same log file
			// cannot bypass the configured size budget.
			if stat, statErr := fileutil.Stat(rtw.basePath); statErr == nil {
				if stat.Size() > rtw.currentSize {
					rtw.currentSize = stat.Size()
				}
			} else if fileutil.IsNotExist(statErr) {
				if rtw.currentFile != nil {
					recordInternalLoggingError(rtw.currentFile.Close())
				}
				f, openErr := fileutil.OpenFile(rtw.basePath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
				if openErr != nil {
					return errfmt.Newf("failed to reopen rotated log file").Wrap(openErr)
				}
				rtw.currentFile = f
				rtw.currentSize = 0
			}

			// Check if we need to rotate before writing
			if rtw.currentSize+int64(len(p)) > rtw.maxSize {
				if rotateErr := rtw.rotateLocked(); rotateErr != nil {
					return errfmt.Newf("failed to rotate log file").Wrap(rotateErr)
				}
			}

			// Write to current file
			writeN, writeErr = rtw.currentFile.Write(p)
			if writeErr != nil {
				return writeErr
			}

			// Update size
			rtw.currentSize += int64(writeN)

			// Check if we need to rotate after writing
			if rtw.currentSize > rtw.maxSize {
				if rotateErr := rtw.rotateLocked(); rotateErr != nil {
					return errfmt.Newf("failed to rotate log file after write").Wrap(rotateErr)
				}
			}

			return nil
		},
	)
	return writeN, err
}

// rotateLocked rotates the log file (must be called with mu held)
func (rtw *SizeBasedRollingWriter) rotateLocked() error {
	// Close current file
	if rtw.currentFile != nil {
		err := rtw.currentFile.Close()
		rtw.currentFile = nil
		if err != nil {
			return errfmt.Newf("failed to close current log file").Wrap(err)
		}
	}

	// Generate rotated filename with timestamp
	rtw.rotationCount++
	rotatedPath := rtw.getRotatedPath(rtw.rotationCount)

	// Rename current file to rotated name
	if err := fileutil.Rename(rtw.basePath, rotatedPath); err != nil {
		// If rename fails, try to continue with new file
		LogSwallowedError(err)
	}

	// Clean up old rotated files
	if err := rtw.cleanupOldFilesLocked(); err != nil {
		// Log error but don't fail rotation
		LogSwallowedError(err)
	}

	// Open new file
	f, err := fileutil.OpenFile(rtw.basePath, fileutil.O_CREATE|fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if err != nil {
		return errfmt.Newf("failed to open new log file after rotation").Wrap(err)
	}

	rtw.currentFile = f
	rtw.currentSize = 0

	return nil
}

func splitRollingBasePath(basePath string) (dir, nameWithoutExt, ext string) {
	dir = filepath.Dir(basePath)
	baseName := filepath.Base(basePath)
	ext = filepath.Ext(baseName)
	return dir, strings.TrimSuffix(baseName, ext), ext
}

// getRotatedPath generates a path for a rotated file
func (rtw *SizeBasedRollingWriter) getRotatedPath(rotationNum int) string {
	dir, nameWithoutExt, ext := splitRollingBasePath(rtw.basePath)

	// Format: <name>-<timestamp>-<rotation>.ext
	timestamp := zqktime.NowLayoutUTC(zqktime.LayoutLogRotateStamp)
	return filepath.Join(dir, fmt.Sprintf("%s-%s-%d%s", nameWithoutExt, timestamp, rotationNum, ext))
}

// cleanupOldFilesLocked removes old rotated files beyond maxFiles limit (must be called with mu held)
func (rtw *SizeBasedRollingWriter) cleanupOldFilesLocked() error {
	dir, nameWithoutExt, ext := splitRollingBasePath(rtw.basePath)

	// Pattern: <name>-<timestamp>-<rotation>.ext
	pattern := nameWithoutExt + "-*-*" + ext

	// Find all rotated files matching the pattern
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		return errfmt.Newf("failed to glob rotated files").Wrap(err)
	}

	// Sort by modification time (oldest first)
	sort.Slice(matches, func(i, j int) bool {
		statI, errI := fileutil.Stat(matches[i])
		statJ, errJ := fileutil.Stat(matches[j])
		if errI != nil || errJ != nil {
			return false
		}
		return statI.ModTime().Before(statJ.ModTime())
	})

	// Delete oldest files if we exceed maxFiles
	if len(matches) > rtw.maxFiles {
		for i := 0; i < len(matches)-rtw.maxFiles; i++ {
			if err := fileutil.Remove(matches[i]); err != nil {
				continue
			}
		}
	}

	return nil
}

// Close implements io.Closer interface
func (rtw *SizeBasedRollingWriter) Close() error {
	var file *fileutil.File
	if err := concurrency.WithLockCtx(
		&rtw.mu,
		pkgctx.NewSystemContext(),
		"rolling_writer_close",
		func() error {
			file = rtw.currentFile
			rtw.currentFile = nil
			return nil
		},
	); err != nil {
		return err
	}

	if file != nil {
		return file.Close()
	}

	return nil
}

// Sync flushes the current file to disk
func (rtw *SizeBasedRollingWriter) Sync() error {
	var file *fileutil.File
	if err := concurrency.WithLockCtx(
		&rtw.mu,
		pkgctx.NewSystemContext(),
		"rolling_writer_sync",
		func() error {
			file = rtw.currentFile
			return nil
		},
	); err != nil {
		return err
	}

	if file != nil {
		return file.Sync()
	}

	return nil
}
