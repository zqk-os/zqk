package zqksession

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupProvenanceSessionProject(t *testing.T) (string, storage.ObjectStorageProvider) {
	t.Helper()
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	projectRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	if err := storage.EnsurePathAliasCacheReady(projectRoot); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady: %v", err)
	}
	sp, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(projectRoot, sp))
	})
	return projectRoot, sp
}

func waitNextRFC3339Second(t *testing.T, prevUpdated string) {
	t.Helper()
	prevSec := time.Now().Unix()
	if parsed, err := time.Parse(time.RFC3339Nano, prevUpdated); err == nil {
		if parsed.Unix() > prevSec {
			prevSec = parsed.Unix()
		}
	}
	nextBoundary := time.Unix(prevSec+1, 10*int64(time.Millisecond))
	wait := time.Until(nextBoundary)
	if wait <= 0 {
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	<-timer.C
}

func readProvenanceSession(t *testing.T, sp storage.ObjectStorageProvider, id string) map[string]any {
	t.Helper()
	obj, err := sp.Read(context.Background(), pkgctx.NewSystemSecurityContext(), id)
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	return obj
}

func TestTouch_RefreshesActivityAfterProvenanceSecondChanges(t *testing.T) {
	projectRoot, sp := setupProvenanceSessionProject(t)
	ctx := pkgctx.NewSystemContext()

	for _, tc := range []struct {
		name       string
		startTitle string
		touchTitle string
	}{
		{name: "with title", startTitle: "touch-with-title", touchTitle: "touch-with-title"},
		{name: "without title argument", startTitle: "touch-stored-title", touchTitle: ""},
		{name: "without any title", startTitle: "", touchTitle: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := StartCLISession(ctx, projectRoot, tc.startTitle, pkgctx.SystemAccountID, sp)
			if id == "" {
				t.Fatal("StartCLISession returned empty")
			}
			before := readProvenanceSession(t, sp, id)
			beforeUpdated, _ := before[objects.FieldKeyUpdatedAt].(string)

			// Cross the RFC3339 second boundary deterministically via a boundary timer.
			waitNextRFC3339Second(t, beforeUpdated)
			if err := Touch(ctx, projectRoot, id, tc.touchTitle, "ACC-SYSTEM", sp); err != nil {
				t.Fatalf("Touch returned error: %v", err)
			}

			after := readProvenanceSession(t, sp, id)
			afterUpdated, _ := after[objects.FieldKeyUpdatedAt].(string)
			if afterUpdated == "" || afterUpdated == beforeUpdated {
				t.Fatalf("Touch did not refresh updated_at: before=%q after=%q", beforeUpdated, afterUpdated)
			}
			if got := objects.GetString(after, objects.FieldKeyStatus); got != StatusActive {
				t.Fatalf("status after Touch = %q, want %q", got, StatusActive)
			}
			if got := objects.GetString(after, objects.FieldKeyTitle); got != tc.startTitle {
				t.Fatalf("title after Touch = %q, want %q", got, tc.startTitle)
			}
			if got := objects.GetString(after, objects.FieldKeyUpdatedBy); got != pkgctx.SystemAccountID {
				t.Fatalf("updated_by after Touch = %q, want %q", got, pkgctx.SystemAccountID)
			}
			parsed, err := time.Parse(time.RFC3339Nano, afterUpdated)
			if err != nil {
				t.Fatalf("parse updated_at %q: %v", afterUpdated, err)
			}
			if time.Since(parsed) > GetIdleTimeout(projectRoot) {
				t.Fatalf("refreshed session is outside idle timeout: updated_at=%q", afterUpdated)
			}
		})
	}
}

func TestTouch_KeepsIdleTimeoutFromExpiringActiveSession(t *testing.T) {
	projectRoot, sp := setupProvenanceSessionProject(t)
	ctx := pkgctx.NewSystemContext()
	cfgDir := filepath.Join(projectRoot, paths.ConfigDir)
	if err := fileutil.EnsureDir(cfgDir); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	// updated_at has one-second precision, so the timeout leaves room for that
	// truncation and for scheduling delays while the test runs under load.
	if err := fileutil.WriteStandardFile(filepath.Join(cfgDir, paths.ZqkConfigFileName), []byte("session:\n  idle_timeout: 30s\n")); err != nil {
		t.Fatalf("write idle timeout: %v", err)
	}
	if got := GetIdleTimeout(projectRoot); got != 30*time.Second {
		t.Fatalf("idle timeout = %v, want 30s", got)
	}

	id := StartCLISession(ctx, projectRoot, "idle-touch", pkgctx.SystemAccountID, sp)
	createdUpdated, _ := readProvenanceSession(t, sp, id)[objects.FieldKeyUpdatedAt].(string)
	waitNextRFC3339Second(t, createdUpdated)
	if err := Touch(ctx, projectRoot, id, "", pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("Touch returned error: %v", err)
	}

	obj := readProvenanceSession(t, sp, id)
	updatedAt, _ := obj[objects.FieldKeyUpdatedAt].(string)
	if updatedAt == createdUpdated {
		t.Fatalf("Touch did not refresh updated_at: still %q", updatedAt)
	}
	parsed, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		t.Fatalf("parse updated_at %q: %v", updatedAt, err)
	}
	if elapsed := time.Since(parsed); elapsed > GetIdleTimeout(projectRoot) {
		t.Fatalf("session touched 1.1s ago is idle-expired: elapsed=%v updated_at=%q", elapsed, updatedAt)
	}
}

func TestTouch_ReturnsUpdateAndReadFailures(t *testing.T) {
	projectRoot, sp := setupProvenanceSessionProject(t)
	ctx := pkgctx.NewSystemContext()

	id := StartCLISession(ctx, projectRoot, "touch-error", pkgctx.SystemAccountID, sp)
	waitNextRFC3339Second(t, "")
	if err := Touch(ctx, projectRoot, id, "", pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("Touch of an active session returned error: %v", err)
	}
	if err := TouchIfNotThrottled(ctx, projectRoot, id, "touch-error", pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("TouchIfNotThrottled of an active session returned error: %v", err)
	}

	if err := Touch(ctx, projectRoot, "ZQK-999999", "missing", pkgctx.SystemAccountID, sp); err == nil {
		t.Fatal("Touch of a missing session with a title returned nil")
	}
	if err := Touch(ctx, projectRoot, "ZQK-999999", "", pkgctx.SystemAccountID, sp); err == nil {
		t.Fatal("Touch of a missing session without a title returned nil")
	}
	throttledRoot, throttledStore := setupProvenanceSessionProject(t)
	if err := TouchIfNotThrottled(ctx, throttledRoot, "ZQK-999999", "missing", pkgctx.SystemAccountID, throttledStore); err == nil {
		t.Fatal("TouchIfNotThrottled of a missing session returned nil")
	}
	if err := Touch(ctx, projectRoot, "", "", pkgctx.SystemAccountID, sp); err == nil {
		t.Fatal("Touch with an empty session ID returned nil")
	}
}

func TestEnd_ReturnsUpdateErrorAndPersistsCompletedStatus(t *testing.T) {
	projectRoot, sp := setupProvenanceSessionProject(t)
	ctx := pkgctx.NewSystemContext()

	id := StartCLISession(ctx, projectRoot, "end-after-delay", pkgctx.SystemAccountID, sp)
	waitNextRFC3339Second(t, "")
	if err := End(ctx, projectRoot, id, StatusCompleted, pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("End returned error for active session: %v", err)
	}
	if got := objects.GetString(readProvenanceSession(t, sp, id), objects.FieldKeyStatus); got != StatusCompleted {
		t.Fatalf("status after End = %q, want %q", got, StatusCompleted)
	}

	if err := End(ctx, projectRoot, "ZQK-999999", StatusCompleted, pkgctx.SystemAccountID, sp); err == nil {
		t.Fatal("End of a missing session returned nil; the failed update must be observable")
	}
	if err := End(ctx, projectRoot, "", StatusCompleted, pkgctx.SystemAccountID, sp); err == nil {
		t.Fatal("End with an empty session ID returned nil")
	}
	if err := End(ctx, "", id, StatusCompleted, pkgctx.SystemAccountID, nil); err == nil {
		t.Fatal("End with missing arguments returned nil")
	}
}
