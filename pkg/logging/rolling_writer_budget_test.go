package logging

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDefaultRollingPolicy_BoundedBudget(t *testing.T) {
	t.Parallel()

	pol := DefaultRollingPolicy()
	if pol.Strategy != "size" {
		t.Fatalf("expected size strategy, got %q", pol.Strategy)
	}
	if pol.MaxSize <= 0 || pol.MaxSize > 2*1024*1024 {
		t.Fatalf("expected DefaultRollingPolicy MaxSize <= 2MB, got %d", pol.MaxSize)
	}
	if pol.MaxFiles <= 0 || pol.MaxFiles > 5 {
		t.Fatalf("expected DefaultRollingPolicy MaxFiles in (0, 5], got %d", pol.MaxFiles)
	}
}

func TestSizeBasedRollingWriter_HumanLogRotationAndBackupBudget(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "log-events-human.log")

	writer, err := NewSizeBasedRollingWriter(logPath, SizeBasedRollingConfig{
		MaxSize:  256,
		MaxFiles: 2,
	})
	if err != nil {
		t.Fatalf("NewSizeBasedRollingWriter: %v", err)
	}
	defer func() { _ = writer.Close() }()

	line := []byte("[info] sample event payload line for rotation budget testing 0123456789\n")
	for i := 0; i < 20; i++ {
		if _, err := writer.Write(line); err != nil {
			t.Fatalf("Write #%d failed: %v", i, err)
		}
	}

	// Simulate an external process appending bytes directly to the same log file.
	extFile, err := fileutil.OpenFile(logPath, fileutil.O_WRONLY|fileutil.O_APPEND, paths.FilePerm600)
	if err != nil {
		t.Fatalf("open external append: %v", err)
	}
	_, err = extFile.Write([]byte(strings.Repeat("x", 300) + "\n"))
	_ = extFile.Close()
	if err != nil {
		t.Fatalf("external append write: %v", err)
	}

	// Next write must detect on-disk growth and rotate cleanly.
	if _, err := writer.Write(line); err != nil {
		t.Fatalf("Write after external append failed: %v", err)
	}

	stat, err := fileutil.Stat(logPath)
	if err != nil {
		t.Fatalf("stat active log file: %v", err)
	}
	if stat.Size() > 256 {
		t.Fatalf("expected active log-events-human.log <= 256 bytes after rotation, got %d", stat.Size())
	}

	rotated, err := filepath.Glob(filepath.Join(dir, "log-events-human-*-*.log"))
	if err != nil {
		t.Fatalf("glob rotated files: %v", err)
	}
	if len(rotated) == 0 {
		t.Fatalf("expected at least 1 rotated backup file")
	}
	if len(rotated) > 2 {
		t.Fatalf("expected at most 2 rotated backup files, got %d (%v)", len(rotated), rotated)
	}
}
