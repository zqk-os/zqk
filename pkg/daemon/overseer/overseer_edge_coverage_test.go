//go:build !windows

package overseer

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHealthMonitor_DefaultClampingAndTransitions(t *testing.T) {
	hm := NewHealthMonitor(0, 0)
	if hm.maxErrors != 3 || hm.timeout != 5*time.Second {
		t.Fatalf("expected default maxErrors=3 timeout=5s, got maxErrors=%d timeout=%v", hm.maxErrors, hm.timeout)
	}

	// Unregistered daemon with no heartbeat or probe is healthy.
	state, err := hm.CheckHealth(context.Background(), "ghost")
	if err != nil || state != HealthStateHealthy {
		t.Fatalf("expected healthy for unregistered daemon, got state=%s err=%v", state, err)
	}

	// Probe failures transition degraded -> unhealthy at maxErrors threshold.
	hmFast := NewHealthMonitor(2, 100*time.Millisecond)
	hmFast.RegisterProbe("worker", func(ctx context.Context) error {
		return errors.New("probe refused")
	})

	state, err = hmFast.CheckHealth(context.Background(), "worker")
	if state != HealthStateDegraded || err == nil {
		t.Fatalf("expected degraded on 1st error, got state=%s err=%v", state, err)
	}
	state, err = hmFast.CheckHealth(context.Background(), "worker")
	if state != HealthStateUnhealthy || !errors.Is(err, ErrDaemonUnhealthy) {
		t.Fatalf("expected unhealthy ErrDaemonUnhealthy on 2nd error, got state=%s err=%v", state, err)
	}

	// Heartbeat timeout triggers ErrDaemonHeartbeatTimeout.
	hmHB := NewHealthMonitor(2, 10*time.Millisecond)
	hmHB.RecordHeartbeat("hb-daemon")
	hmHB.mu.Lock()
	hmHB.heartbeats["hb-daemon"] = time.Now().Add(-1 * time.Second)
	hmHB.mu.Unlock()

	state, err = hmHB.CheckHealth(context.Background(), "hb-daemon")
	if state != HealthStateUnhealthy || !errors.Is(err, ErrDaemonHeartbeatTimeout) {
		t.Fatalf("expected ErrDaemonHeartbeatTimeout, got state=%s err=%v", state, err)
	}
}

func TestHostService_ShouldCleanLegacyPlistAndResolveLabel(t *testing.T) {
	if got := ResolveOverseerLabelForRoot("   "); got != OverseerLaunchAgentLabel {
		t.Fatalf("expected legacy overseer label for empty root, got %q", got)
	}
	rootA := filepath.Join(t.TempDir(), "proj-a")
	rootB := filepath.Join(t.TempDir(), "proj-b")
	labelA := ResolveOverseerLabelForRoot(rootA)
	if !IsOverseerLabel(labelA) || !strings.Contains(labelA, RootID(rootA)) {
		t.Fatalf("unexpected overseer label %q for root %q", labelA, rootA)
	}

	// Overseer units are never cleaned.
	if ShouldCleanLegacyPlistForRoot(labelA, rootA, rootA) {
		t.Fatalf("expected overseer label to be preserved")
	}
	// Non-legacy labels are ignored.
	if ShouldCleanLegacyPlistForRoot("com.apple.spotlight", rootA, rootA) {
		t.Fatalf("expected non-legacy label to be ignored")
	}

	// Legacy scheduler/mcp/privileged-writer matching vs foreign root.
	if !ShouldCleanLegacyPlistForRoot("com.zqk.scheduler.abc", rootA, rootA) {
		t.Fatalf("expected matching workingDir legacy scheduler plist to be cleaned")
	}
	if ShouldCleanLegacyPlistForRoot("com.zqk.scheduler.abc", rootB, rootA) {
		t.Fatalf("expected foreign workingDir legacy scheduler plist to be preserved")
	}
	if !ShouldCleanLegacyPlistForRoot("com.zqk.scheduler."+RootID(rootA), "", rootA) {
		t.Fatalf("expected legacy plist matching RootID suffix to be cleaned when workingDir empty")
	}
	if ShouldCleanLegacyPlistForRoot("com.zqk.scheduler.deadbeef", "", rootA) {
		t.Fatalf("expected legacy plist with foreign RootID suffix to be preserved")
	}
	if !ShouldCleanLegacyPlistForRoot("com.zqk.mcp.default", "", "") {
		t.Fatalf("expected legacy mcp plist to be cleaned when targetAbsRoot is empty")
	}

	// Mesh seat-worker labels: matching root cleaned, foreign root preserved.
	seatLabel := "com.zqk.mesh.seat-worker.peer-agent-1"
	if !ShouldCleanLegacyPlistForRoot(seatLabel, rootA, rootA) {
		t.Fatalf("expected matching mesh seat-worker label to be cleaned")
	}
	if ShouldCleanLegacyPlistForRoot(seatLabel, rootB, rootA) {
		t.Fatalf("expected foreign mesh seat-worker label to be preserved")
	}
	// Generic com.zqk.mesh.* with foreign workingDir preserved.
	if ShouldCleanLegacyPlistForRoot("com.zqk.mesh.custom-worker", rootB, rootA) {
		t.Fatalf("expected foreign com.zqk.mesh.* label to be preserved")
	}

	// OverseerServiceSpec renders cleanly with explicit exePath.
	spec := OverseerServiceSpec(rootA, "/usr/local/bin/zqk")
	if spec.Executable != "/usr/local/bin/zqk" || spec.WorkingDir != rootA {
		t.Fatalf("unexpected OverseerServiceSpec: %+v", spec)
	}
}

func TestProcessGroupManager_PrepareRegisterAndGuards(t *testing.T) {
	mgr, err := NewProcessGroupManager(false)
	if err != nil {
		t.Fatalf("NewProcessGroupManager(false) failed: %v", err)
	}
	if mgr.PGID() <= 0 {
		t.Fatalf("expected positive PGID, got %d", mgr.PGID())
	}
	if mgr.IsLeader() {
		t.Fatalf("expected IsLeader=false when makeLeader=false")
	}

	// RegisterChild nil guard.
	mgr.RegisterChild(nil)
	mgr.RegisterChild(&exec.Cmd{})
	if len(mgr.TrackedChildren()) != 0 {
		t.Fatalf("expected 0 tracked children after nil guards")
	}

	// PrepareCommand with setOwnPGID=true.
	cmdOwn := &exec.Cmd{Path: "true"}
	mgr.PrepareCommand(cmdOwn, true)
	if cmdOwn.SysProcAttr == nil || !cmdOwn.SysProcAttr.Setpgid {
		t.Fatalf("expected Setpgid=true when setOwnPGID=true")
	}

	// PrepareCommand with isLeader=true and setOwnPGID=false joins manager PGID.
	mgr.isLeader = true
	cmdJoin := &exec.Cmd{Path: "true"}
	mgr.PrepareCommand(cmdJoin, false)
	if cmdJoin.SysProcAttr == nil || !cmdJoin.SysProcAttr.Setpgid || cmdJoin.SysProcAttr.Pgid != mgr.PGID() {
		t.Fatalf("expected child to join manager PGID %d, got %+v", mgr.PGID(), cmdJoin.SysProcAttr)
	}

	// SignalGroup refuses invalid PGID <= 1.
	mgrZero := &ProcessGroupManager{pgid: 1}
	if err := mgrZero.SignalGroup(0, syscall.SIGTERM); err == nil {
		t.Fatalf("expected SignalGroup to refuse pgid <= 1")
	}
}

func TestReadLockStartedAt_EdgeCases(t *testing.T) {
	tmp := t.TempDir()
	// Empty args return zero time.
	if ts := ReadLockStartedAt("", "scheduler"); !ts.IsZero() {
		t.Fatalf("expected zero time for empty root, got %v", ts)
	}
	if ts := ReadLockStartedAt(tmp, ""); !ts.IsZero() {
		t.Fatalf("expected zero time for empty daemon name, got %v", ts)
	}
	// Missing lock file returns zero time.
	if ts := ReadLockStartedAt(tmp, "scheduler"); !ts.IsZero() {
		t.Fatalf("expected zero time for missing lock, got %v", ts)
	}

	// Corrupt timestamp returns zero time.
	lockPath := singleton.LockFilePath(tmp, "scheduler")
	if err := fileutil.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		t.Fatalf("mkdir lock dir: %v", err)
	}
	if err := fileutil.WriteFile(lockPath, []byte("started_at: not-a-timestamp\n"), 0o600); err != nil {
		t.Fatalf("write bad lock: %v", err)
	}
	if ts := ReadLockStartedAt(tmp, "scheduler"); !ts.IsZero() {
		t.Fatalf("expected zero time for invalid timestamp, got %v", ts)
	}

	// Valid lock parses started_at timestamp.
	if err := fileutil.WriteFile(lockPath, []byte("pid: 1234\nstarted_at: 2026-12-05T12:00:00Z\n"), 0o600); err != nil {
		t.Fatalf("write good lock: %v", err)
	}
	if ts := ReadLockStartedAt(tmp, "scheduler"); ts.IsZero() {
		t.Fatalf("expected non-zero parsed timestamp from valid lock file")
	}
}

func TestRecycleProjectDaemons_ValidationAndCustomStarter(t *testing.T) {
	ctx := context.Background()

	// Empty project root must fail fast.
	if _, err := RecycleProjectDaemons(ctx, RecycleOptions{}); err == nil {
		t.Fatalf("expected error for empty ProjectRoot")
	}

	tmp := t.TempDir()
	// Custom StartOverseer error is propagated cleanly.
	_, err := RecycleProjectDaemons(ctx, RecycleOptions{
		ProjectRoot:  tmp,
		GracePeriod:  10 * time.Millisecond,
		StartTimeout: 50 * time.Millisecond,
		StartOverseer: func(context.Context, string, string) (int, error) {
			return 0, errors.New("start refused")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "start refused") {
		t.Fatalf("expected propagated start error, got %v", err)
	}

	// Custom StartOverseer returning a PID completes recycle and returns result.
	res, err := RecycleProjectDaemons(ctx, RecycleOptions{
		ProjectRoot:  tmp,
		GracePeriod:  10 * time.Millisecond,
		StartTimeout: 50 * time.Millisecond,
		StartOverseer: func(context.Context, string, string) (int, error) {
			return 424242, nil
		},
	})
	if err != nil {
		t.Fatalf("RecycleProjectDaemons with custom starter failed: %v", err)
	}
	if !res.OverseerStarted || res.OverseerPID != 424242 {
		t.Fatalf("unexpected recycle result: %+v", res)
	}
}
