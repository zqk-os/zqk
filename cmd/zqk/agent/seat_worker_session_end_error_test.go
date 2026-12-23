package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

func TestSeatWorker_SessionEndFailureIsReturned(t *testing.T) {
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	if err := fileutil.WriteFile(filepath.Join(root, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := storage.EnsurePathAliasCacheReady(root); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady: %v", err)
	}
	sp, err := storage.NewFileObjectStorageForTest(root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(root, sp))
	})
	ctx := pkgctx.NewSystemContext()

	id := zqksession.StartCLISession(ctx, root, "seat-worker-session", pkgctx.SystemAccountID, sp)
	if id == "" {
		t.Fatal("StartCLISession returned empty")
	}
	if err := endSeatWorkerSession(ctx, root, id, zqksession.StatusCompleted, pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("ending an active seat-worker session failed: %v", err)
	}
	obj, err := sp.Read(context.Background(), pkgctx.NewSystemSecurityContext(), id)
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != zqksession.StatusCompleted {
		t.Fatalf("status = %q, want %q", got, zqksession.StatusCompleted)
	}

	err = endSeatWorkerSession(ctx, root, "ZQK-999999", zqksession.StatusCompleted, pkgctx.SystemAccountID, sp)
	if err == nil {
		t.Fatal("ending a missing seat-worker session returned nil")
	}
	if !strings.Contains(err.Error(), "end seat-worker session") {
		t.Fatalf("error = %q, want seat-worker session end failure", err)
	}
}
