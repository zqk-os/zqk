package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestIdleCleanupHandler(t *testing.T) {
	root := t.TempDir()
	staleCov := filepath.Join(root, "coverage.out")
	keepSource := filepath.Join(root, "README.md")
	if err := fileutil.WriteFile(staleCov, []byte("cov\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(keepSource, []byte("readme\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := fileutil.Chtimes(staleCov, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.Chtimes(keepSource, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	logger := logging.GetLoggerFromProfile("test")
	handler := NewIdleCleanupHandler(root, logger, nil)

	job := &ScheduledJob{
		ID: "SCH-IDLE-TEST-1",
	}

	err := handler.Execute(context.Background(), job)
	if err != nil {
		t.Fatalf("Expected no error, got %v", err)
	}
	if _, err := fileutil.Lstat(staleCov); !fileutil.IsNotExist(err) {
		t.Fatalf("expected stale coverage.out to be removed by idle cleanup, err=%v", err)
	}
	if _, err := fileutil.Lstat(keepSource); err != nil {
		t.Fatalf("expected README.md to be preserved by idle cleanup: %v", err)
	}
}
