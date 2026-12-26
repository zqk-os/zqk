package mcp

import (
	"github.com/zqk-os/zqk/pkg/logging"
)

// RollingTraceWriter implements a rolling file appender for trace logs.
// It delegates size-based rotation and retention cleanup to logging.SizeBasedRollingWriter.
type RollingTraceWriter struct {
	maxSize  int64
	maxFiles int
	writer   *logging.SizeBasedRollingWriter
}

// RollingTraceConfig configures rolling trace writer behavior.
type RollingTraceConfig struct {
	// MaxSize is the maximum file size before rotation (e.g., 10MB = 10 * 1024 * 1024).
	// Default: 10MB.
	MaxSize int64 `yaml:"max_size"`

	// MaxFiles is the maximum number of rotated files to retain.
	// Oldest files are deleted when this limit is exceeded.
	// Default: 5.
	MaxFiles int `yaml:"max_files"`
}

// DefaultRollingTraceConfig returns default rolling trace configuration.
func DefaultRollingTraceConfig() RollingTraceConfig {
	return RollingTraceConfig{
		MaxSize:  10 * 1024 * 1024, // 10MB
		MaxFiles: 5,                // Keep 5 rotated files
	}
}

// NewRollingTraceWriter creates a new rolling trace writer.
func NewRollingTraceWriter(basePath string, config RollingTraceConfig) (*RollingTraceWriter, error) {
	defaults := DefaultRollingTraceConfig()
	if config.MaxSize <= 0 {
		config.MaxSize = defaults.MaxSize
	}
	if config.MaxFiles <= 0 {
		config.MaxFiles = defaults.MaxFiles
	}

	writer, err := logging.NewSizeBasedRollingWriter(basePath, logging.SizeBasedRollingConfig{
		MaxSize:  config.MaxSize,
		MaxFiles: config.MaxFiles,
	})
	if err != nil {
		return nil, err
	}

	return &RollingTraceWriter{
		maxSize:  config.MaxSize,
		maxFiles: config.MaxFiles,
		writer:   writer,
	}, nil
}

// Write implements io.Writer interface.
func (rtw *RollingTraceWriter) Write(p []byte) (int, error) {
	return rtw.writer.Write(p)
}

// Close implements io.Closer interface.
func (rtw *RollingTraceWriter) Close() error {
	return rtw.writer.Close()
}

// Sync flushes the current file to disk.
func (rtw *RollingTraceWriter) Sync() error {
	return rtw.writer.Sync()
}
