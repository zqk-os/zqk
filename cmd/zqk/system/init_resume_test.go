package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestInitResume_MarkerLifecycleDrivesResumeDecision(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")
	root := t.TempDir()

	if resumeInterruptedGreenfieldInit(root, false, logger) {
		t.Fatal("no marker and no --force must not resume")
	}
	if !resumeInterruptedGreenfieldInit(root, true, logger) {
		t.Fatal("--force must be preserved")
	}

	if err := markInitIncomplete(root); err != nil {
		t.Fatalf("markInitIncomplete: %v", err)
	}
	if !hasInitIncompleteMarker(root) {
		t.Fatal("marker missing after markInitIncomplete")
	}
	data, err := fileutil.ReadFile(initIncompleteMarkerPath(root))
	if err != nil || !strings.Contains(string(data), "started_at") {
		t.Fatalf("marker payload = %q, %v", data, err)
	}
	if !resumeInterruptedGreenfieldInit(root, false, logger) {
		t.Fatal("marker present must resume as forced init")
	}

	if err := clearInitIncomplete(root); err != nil {
		t.Fatalf("clearInitIncomplete: %v", err)
	}
	if hasInitIncompleteMarker(root) {
		t.Fatal("marker still present after clearInitIncomplete")
	}
	if err := clearInitIncomplete(root); err != nil {
		t.Fatalf("clearing an absent marker must be idempotent: %v", err)
	}
	if resumeInterruptedGreenfieldInit(root, false, logger) {
		t.Fatal("cleared marker must not resume")
	}
}

func TestCommitInitDurability_RunsBarrierDespiteCancelledCommandContext(t *testing.T) {
	root := t.TempDir()
	if err := markInitIncomplete(root); err != nil {
		t.Fatal(err)
	}
	cmdCtx, cancel := context.WithCancel(context.Background())
	cancel()

	calls := 0
	barrier := func(ctx context.Context) error {
		calls++
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("barrier context must be bounded by a deadline")
		}
		return nil
	}
	if err := commitInitDurability(cmdCtx, root, barrier); err != nil {
		t.Fatalf("commitInitDurability: %v", err)
	}
	if calls != 1 {
		t.Fatalf("barrier calls = %d, want 1", calls)
	}
	if hasInitIncompleteMarker(root) {
		t.Fatal("marker must be cleared after a successful barrier")
	}
}

func TestCommitInitDurability_BarrierFailureFailsClosedAndKeepsMarker(t *testing.T) {
	root := t.TempDir()
	if err := markInitIncomplete(root); err != nil {
		t.Fatal(err)
	}
	errBarrier := errors.New("injected fsync failure")
	err := commitInitDurability(context.Background(), root, func(context.Context) error { return errBarrier })
	if !errors.Is(err, errBarrier) {
		t.Fatalf("commitInitDurability error = %v, want wrapped %v", err, errBarrier)
	}
	if !strings.Contains(err.Error(), "re-run init to resume") {
		t.Fatalf("error must tell the operator how to recover: %v", err)
	}
	if !hasInitIncompleteMarker(root) {
		t.Fatal("marker must survive a failed barrier so the next init resumes")
	}
}

func writeHalfMadeKernel(t *testing.T, root string) {
	t.Helper()
	configPath := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(configPath), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(configPath, []byte("version: 1\n")); err != nil {
		t.Fatal(err)
	}
	if err := markInitIncomplete(root); err != nil {
		t.Fatal(err)
	}
}

func TestInitResume_InterruptedGreenfieldInitRerunConverges(t *testing.T) {
	root := initCoverageProject(t, "cmd.system.init.resume.interrupted")
	writeHalfMadeKernel(t, root)

	out, err := runInitCoverageCommand(t)
	if err != nil && !strings.Contains(err.Error(), "host configuration failure") {
		t.Fatalf("rerun after interrupted init failed: %v\n%s", err, out)
	}
	assertInitializedProject(t, root)
	if hasInitIncompleteMarker(root) {
		t.Fatal("completed init must clear the progress marker")
	}

	_, err = runInitCoverageCommand(t)
	if err == nil || !strings.Contains(err.Error(), "already initialized") {
		t.Fatalf("init on a completed kernel = %v, want already initialized", err)
	}
}
