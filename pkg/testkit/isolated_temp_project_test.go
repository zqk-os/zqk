package testkit

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPrepareIsolatedTempProject_DefaultLayout(t *testing.T) {
	p := PrepareIsolatedTempProject(t, nil)
	if p.Root == "" {
		t.Fatal("empty Root")
	}
	if p.FileStorage == nil {
		t.Fatal("nil FileStorage")
	}
	processDir := datacell.ProcessPrimaryDir(p.Root)
	if st, err := fileutil.Stat(processDir); err != nil || !st.IsDir() {
		t.Fatalf("expected process dir %s: stat=%v err=%v", paths.ProcessDir, st, err)
	}
}

func TestPrepareIsolatedTempProject_CleanupDrainsBackgroundWriters(t *testing.T) {
	prevHandler := storage.GetChangeNotificationHandler()
	t.Cleanup(func() {
		storage.SetChangeNotificationHandler(prevHandler)
	})

	var root string
	var handlerRan atomic.Bool
	storage.SetChangeNotificationHandler(func(ctx context.Context, operation, kind, id string, objectData map[string]any) error {
		time.Sleep(40 * time.Millisecond)
		if root != "" {
			markerDir := filepath.Join(root, paths.ProcessDir, "metrics")
			if err := fileutil.MkdirAll(markerDir, paths.DirPerm755); err != nil {
				return err
			}
			if err := fileutil.WriteFile(filepath.Join(markerDir, "late_writer.txt"), []byte("late"), paths.FilePerm644); err != nil {
				return err
			}
			handlerRan.Store(true)
		}
		return nil
	})

	t.Run("isolated_project_with_async_writers", func(t *testing.T) {
		env := PrepareIsolatedTempProject(t, &IsolatedTempProjectOptions{
			ForceRemoveRootOnCleanup: true,
			SeedSchemaPlane:          true,
		})
		root = env.Root

		ctx := pkgctx.NewSystemContext()
		secCtx := pkgctx.NewSystemSecurityContext()
		obj := map[string]any{
			objects.FieldKeyKind:         objects.KindRemoteKernel,
			objects.FieldKeyTitle:        "Peer: DRAIN-TEST",
			objects.FieldKeyID:           "REM-DRAIN-TEST",
			objects.FieldKeyEndpoint:     "http://peer-drain.mesh/mcp",
			objects.FieldKeyPublicKey:    "MOCK-KEY",
			objects.FieldKeyCapabilities: []string{"storage"},
			objects.FieldKeyStatus:       objects.ObjectStatusImplemented,
			objects.FieldKeyTrustLevel:   "verified",
		}
		if err := env.FileStorage.Create(ctx, secCtx, obj); err != nil {
			t.Fatalf("Create failed: %v", err)
		}
	})

	if !handlerRan.Load() {
		t.Fatal("expected async change notification handler to complete during cleanup before root removal")
	}
	if _, err := fileutil.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("expected temp root %s to be removed after cleanup, got err=%v", root, err)
	}

	// Wait past any debounce/async window and assert .zqk/ is never repopulated.
	time.Sleep(100 * time.Millisecond)
	if _, err := fileutil.Stat(filepath.Join(root, paths.ProcessDir)); !os.IsNotExist(err) {
		t.Fatalf("expected .zqk under %s to stay absent after cleanup, got err=%v", root, err)
	}
	if _, err := fileutil.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("expected temp root %s to stay absent after cleanup, got err=%v", root, err)
	}
}
