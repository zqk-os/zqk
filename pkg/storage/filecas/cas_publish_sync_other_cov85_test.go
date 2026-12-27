//go:build !darwin

package filecas

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func openCov85PublishFixture(t *testing.T) *fileutil.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cas-object.yaml")
	if err := fileutil.WriteFile(path, []byte("id: OBJ-1\n"), fileutil.StandardFilePerm); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	f, err := fileutil.Open(path)
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	return f
}

func TestCasPublishSyncFileOS_OtherSyncsOpenFileAndAcceptsNil(t *testing.T) {
	if err := CasPublishSyncFileOS(nil); err != nil {
		t.Fatalf("nil file: %v", err)
	}
	f := openCov85PublishFixture(t)
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Errorf("close fixture: %v", err)
		}
	})
	if err := CasPublishSyncFileOS(f); err != nil {
		t.Fatalf("sync open file: %v", err)
	}
	if err := CasPublishSyncFileCoalescedOS(f); err != nil {
		t.Fatalf("coalesced sync must delegate synchronously: %v", err)
	}
}

func TestCasPublishSyncFileOS_OtherWrapsSyncFailure(t *testing.T) {
	f := openCov85PublishFixture(t)
	if err := f.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	err := CasPublishSyncFileOS(f)
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("sync of closed file = %v, want wrapped os.ErrClosed", err)
	}
}

func TestCasPublishSyncDirOS_OtherSyncsDirAndFailsOnMissingDir(t *testing.T) {
	dir := t.TempDir()
	if err := CasPublishSyncDirOS(dir); err != nil {
		t.Fatalf("sync existing dir: %v", err)
	}
	err := CasPublishSyncDirOS(filepath.Join(dir, "missing"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sync missing dir = %v, want wrapped os.ErrNotExist", err)
	}
}

func TestDarwinSyncQueue_OtherPlatformIsDrainedNoOp(t *testing.T) {
	if err := DrainDarwinSyncQueue(); err != nil {
		t.Fatalf("DrainDarwinSyncQueue: %v", err)
	}
	if err := DrainDarwinSyncQueueContext(context.Background()); err != nil {
		t.Fatalf("DrainDarwinSyncQueueContext: %v", err)
	}
	if err := InitiateDarwinSyncShutdown(); err != nil {
		t.Fatalf("InitiateDarwinSyncShutdown: %v", err)
	}
	ResetDarwinSyncShutdownForTesting()
	if !IsDarwinSyncQueueDrained() {
		t.Fatal("non-darwin sync queue must always report drained")
	}
	if n := DarwinSyncQueuePendingCount(); n != 0 {
		t.Fatalf("pending count = %d, want 0", n)
	}
	SetDarwinStrictSync(true)
	if IsDarwinStrictSync() {
		t.Fatal("strict darwin sync must stay off on non-darwin platforms")
	}
}
