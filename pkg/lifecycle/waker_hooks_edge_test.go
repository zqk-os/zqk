package lifecycle

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestJobWakerRegistry_HasSubscribersDoubleCloseAndCancel(t *testing.T) {
	reg := NewJobWakerRegistry()
	if reg.HasSubscribers("JOB-1") {
		t.Fatal("expected no subscribers initially")
	}

	_, unsub := reg.Register("JOB-1")
	if !reg.HasSubscribers("JOB-1") {
		t.Fatal("expected HasSubscribers=true for subscribed job")
	}
	if reg.HasSubscribers("JOB-OTHER") {
		t.Fatal("expected HasSubscribers=false for other job")
	}
	unsub()
	if reg.HasSubscribers("JOB-1") {
		t.Fatal("expected HasSubscribers=false after unsubscribe")
	}

	_, unsubWild := reg.RegisterWildcard()
	if !reg.HasSubscribers("JOB-ANY") {
		t.Fatal("expected HasSubscribers=true when wildcard subscriber present")
	}
	unsubWild()

	// AwaitJob respects already-cancelled context.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := reg.AwaitJob(ctx, "JOB-CANCEL"); err == nil {
		t.Fatal("expected error from AwaitJob with cancelled context")
	}

	// Idempotent double Close with active subscriber cleans up without panic.
	_, _ = reg.Register("JOB-CLOSE")
	reg.Close()
	reg.Close()
}

func TestEffortStringUnset_EdgeValues(t *testing.T) {
	if !effortStringUnset("") || !effortStringUnset("   ") || !effortStringUnset("0") || !effortStringUnset("0h") {
		t.Fatal("expected empty/zero effort strings to be unset")
	}
	if effortStringUnset("2h") || effortStringUnset("1.5d") || effortStringUnset("not-a-number") {
		t.Fatal("expected non-zero and non-numeric effort strings to be treated as set")
	}
}

func TestNewLifecycleEventWAL_BlockedDirError(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir), []byte("file"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewLifecycleEventWAL(root); err == nil {
		t.Fatal("expected NewLifecycleEventWAL error when .zqk is a regular file")
	}
}
