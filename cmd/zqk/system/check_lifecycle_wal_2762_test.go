package system

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckLifecycleWALConsistency_TransientRaceClearsOnReread(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer lifecycle.InvalidateWALStatusCache(root)

	wal, err := lifecycle.NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       "scheduler_job",
		ID:         "SCH-race-001",
		FromStatus: "originated",
		ToStatus:   "active",
		Ts:         time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	// File on disk already has status: active (simulating a concurrent scheduler write),
	// while the stale pre-read content/obj passed into checkLifecycleWALConsistency still
	// observed status: originated.
	kindDir := filepath.Join(root, paths.ProcessDir, "scheduler_job")
	if err := fileutil.EnsureDir(kindDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	diskPath := filepath.Join(kindDir, "SCH-race-001.yaml")
	if err := fileutil.WriteSecureFile(diskPath, []byte("id: SCH-race-001\nkind: scheduler_job\nstatus: active\n")); err != nil {
		t.Fatalf("WriteSecureFile: %v", err)
	}

	staleObj := &parser.ParsedObject{ID: "SCH-race-001", Status: "originated"}
	staleContent := []byte("id: SCH-race-001\nkind: scheduler_job\nstatus: originated\n")

	issues := checkLifecycleWALConsistency(root, staleObj, "scheduler_job", "SCH-race-001", kindDir, diskPath, staleContent, nil)
	if len(issues) != 0 {
		t.Fatalf("expected transient race to clear on re-read, got %+v", issues)
	}
}

func TestCheckLifecycleWALConsistency_PersistentMismatchIncludesTimestamps(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer lifecycle.InvalidateWALStatusCache(root)

	wal, err := lifecycle.NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	walTS := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       "scheduler_job",
		ID:         "SCH-mismatch-001",
		FromStatus: "originated",
		ToStatus:   "active",
		Ts:         walTS,
	}); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	kindDir := filepath.Join(root, paths.ProcessDir, "scheduler_job")
	if err := fileutil.EnsureDir(kindDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	diskPath := filepath.Join(kindDir, "SCH-mismatch-001.yaml")
	diskContent := []byte("id: SCH-mismatch-001\nkind: scheduler_job\nstatus: originated\n")
	if err := fileutil.WriteSecureFile(diskPath, diskContent); err != nil {
		t.Fatalf("WriteSecureFile: %v", err)
	}

	obj := &parser.ParsedObject{ID: "SCH-mismatch-001", Status: "originated"}
	issues := checkLifecycleWALConsistency(root, obj, "scheduler_job", "SCH-mismatch-001", kindDir, diskPath, diskContent, nil)
	if len(issues) != 1 {
		t.Fatalf("expected 1 persistent mismatch issue, got %+v", issues)
	}
	msg := issues[0].Message
	if !strings.Contains(msg, "wal_ts=") || strings.Contains(msg, "wal_ts=unknown") {
		t.Errorf("expected concrete wal_ts in mismatch message, got: %s", msg)
	}
	if !strings.Contains(msg, "cas_mtime=") || strings.Contains(msg, "cas_mtime=unknown") {
		t.Errorf("expected concrete cas_mtime in mismatch message, got: %s", msg)
	}
}
