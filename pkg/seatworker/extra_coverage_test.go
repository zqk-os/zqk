// BLI-STARTER-COMMUNITY-031 / PRI-STARTER-COMMUNITY-031 coverage elevation
package seatworker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestInstall_EmptyRoot(t *testing.T) {
	t.Parallel()
	if err := Install(context.Background(), InstallConfig{}); err == nil {
		t.Fatal("empty root")
	}
}

func TestSanitizeAndUnitLabel(t *testing.T) {
	t.Parallel()
	if sanitizeSeat("  ") != "seat" {
		t.Fatal("blank")
	}
	if got := sanitizeSeat("peer/agent 1"); strings.Contains(got, "/") || strings.Contains(got, " ") {
		t.Fatalf("sanitize %q", got)
	}
	if !strings.Contains(UnitLabel("deadbeefdeadbeef", "peer-1"), "peer-1") {
		t.Fatal("label")
	}
}

func TestResolveSeats_Requested(t *testing.T) {
	t.Parallel()
	got, err := resolveSeats("/tmp", []string{" a ", "", "b"})
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := resolveSeats("/tmp", []string{" ", ""}); err == nil {
		t.Fatal("all blank")
	}
}

func TestLinuxUnit_ExecuteNonComms(t *testing.T) {
	t.Parallel()
	body := linuxUnit("/proj", "deadbeefdeadbeef", "/bin/zqk", "s1", objects.ConstPersonaDefaultOperator, 12, true)
	if !strings.Contains(body, "--execute-non-comms") {
		t.Fatal(body)
	}
	if !strings.Contains(body, "ExecStart=") {
		t.Fatal("unit")
	}
}

func TestPersonaForSeatDefault(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Dir(paths.PeerSeatsPath(root)), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := agentfeed.SavePeerSeats(root, agentfeed.PeerSeatsFile{SchemaVersion: "1", Seats: map[string]agentfeed.PeerSeatRecord{}}); err != nil {
		t.Fatal(err)
	}
	if personaForSeat(root, "missing") != objects.ConstPersonaDefaultOperator {
		t.Fatal("default persona")
	}
}

func TestResolveWorkerBinary_Missing(t *testing.T) {
	t.Parallel()
	if _, err := resolveWorkerBinary(t.TempDir(), filepath.Join(t.TempDir(), "no-such-cli")); err == nil {
		t.Fatal("missing binary")
	}
}

func TestPersistSeatPersona_MCPDuty(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Dir(paths.PeerSeatsPath(root)), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := agentfeed.SavePeerSeats(root, agentfeed.PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]agentfeed.PeerSeatRecord{
			"coord": {Wake: agentfeed.WakeMembraneMCP},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := persistSeatPersona(root, "coord", objects.ConstPersonaDefaultOperator); err != nil {
		t.Fatal(err)
	}
	loaded, err := agentfeed.LoadPeerSeats(root)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Seats["coord"].Duty != agentfeed.SeatKindCoordinator {
		t.Fatalf("duty=%q", loaded.Seats["coord"].Duty)
	}
}

func TestResolveSeats_NoAgentAPI(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Dir(paths.PeerSeatsPath(root)), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := agentfeed.SavePeerSeats(root, agentfeed.PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]agentfeed.PeerSeatRecord{
			"stamp": {Wake: agentfeed.WakeMembraneStamp},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveSeats(root, nil); err == nil {
		t.Fatal("stamp-only")
	}
}

func TestProgramArgsAndUnitPaths(t *testing.T) {
	t.Parallel()
	xml := programArgsXML("/bin/zqk", "s1", "p", 9, true)
	if !strings.Contains(xml, "--execute-non-comms") || !strings.Contains(xml, "<string>") {
		t.Fatal(xml)
	}
	if _, err := linuxUnitPath("com.zqk.mesh.seat-worker.s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := darwinPlistPath("com.zqk.mesh.seat-worker.s1"); err != nil {
		t.Fatal(err)
	}
}

func TestExtraInstallWriteOnlyAndLoadDarwinCancel(t *testing.T) {
	base := filepath.Join(fileutil.TempDir(), fmt.Sprintf("zqk-seatworker-extra-cov-%d", os.Getpid()))
	_ = fileutil.RemoveAll(base)
	t.Cleanup(func() { _ = fileutil.RemoveAll(base) })
	home := filepath.Join(base, "home")
	t.Setenv("HOME", home)
	t.Setenv(zqkenv.LaunchAgentsDir().Name(), filepath.Join(home, "Library", "LaunchAgents"))
	root := filepath.Join(base, "kernel")
	if err := fileutil.MkdirAll(root, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if paths.IsAgentWorktreePath(root) {
		t.Skip("temp dir classified as worktree")
	}
	bin := filepath.Join(root, "fake-cli")
	if err := fileutil.WriteFile(bin, []byte("#!/bin/sh\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), InstallConfig{
		ProjectRoot:     root,
		Seats:           []string{"peer-1", "peer/2"},
		PersonaRef:      objects.ConstPersonaDefaultOperator,
		ExecuteNonComms: true,
		PollSeconds:     0,
		Binary:          bin,
		WriteOnly:       true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := Install(context.Background(), InstallConfig{
		ProjectRoot: filepath.Join(fileutil.TempDir(), "zqk-worktrees", "x"),
	}); err == nil {
		t.Fatal("expected worktree refuse")
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv(zqkenv.Bin().Name(), "")
	t.Setenv(zqkenv.StableBinaryPath().Name(), "")
	if _, err := resolveWorkerBinary(root, ""); err == nil {
		t.Fatal("missing product CLI")
	}
	if _, err := resolveWorkerBinary(root, root); err == nil {
		t.Fatal("dir is not binary")
	}
	_ = xmlText(`<>&"`)
	rootID := hostservice.RootID(root)
	_ = darwinPlist(root, rootID, bin, "peer-1", objects.ConstPersonaDefaultOperator, 5, true, filepath.Join(root, "logs"))
	_ = linuxUnit(root, rootID, bin, "peer-1", objects.ConstPersonaDefaultOperator, 5, true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	label := UnitLabel(rootID, "extra-cov-061")
	_ = loadDarwin(ctx, label, filepath.Join(t.TempDir(), "missing.plist"))
	_ = loadDarwin(context.Background(), UnitLabel(rootID, "extra-cov-061-retry"), filepath.Join(t.TempDir(), "missing.plist"))
	if err := Install(context.Background(), InstallConfig{
		ProjectRoot: root,
		Seats:       []string{"  "},
		Binary:      bin,
		WriteOnly:   true,
	}); err == nil {
		t.Fatal("expected no seats requested")
	}
	if err := Install(context.Background(), InstallConfig{
		ProjectRoot: root,
		Seats:       []string{"peer-empty-persona"},
		Binary:      bin,
		WriteOnly:   true,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestExtra_CrossOSLoadAndLegacyRemoval(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	launchDir := filepath.Join(home, "Library", "LaunchAgents")
	t.Setenv("HOME", home)
	t.Setenv(zqkenv.LaunchAgentsDir().Name(), launchDir)

	root := filepath.Join(base, "proj")
	if err := fileutil.MkdirAll(root, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(base, "bin")
	if err := fileutil.MkdirAll(binDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	fakeCLI := filepath.Join(binDir, "fake-zqk")
	if err := fileutil.WriteFile(fakeCLI, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake launchctl & systemctl that succeed.
	fakeLaunchctl := filepath.Join(binDir, "launchctl")
	fakeSystemctl := filepath.Join(binDir, "systemctl")
	if err := fileutil.WriteFile(fakeLaunchctl, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(fakeSystemctl, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	// resolveWorkerBinary via LookPath with relative binary name.
	resolved, err := resolveWorkerBinary(root, "fake-zqk")
	if err != nil || resolved != fakeCLI {
		t.Fatalf("resolveWorkerBinary relative: got (%q, %v), want %q", resolved, err, fakeCLI)
	}

	rootID := hostservice.RootID(root)

	// removeLegacySeatUnit (wrapper for current GOOS).
	if err := removeLegacySeatUnit(context.Background(), "legacy-seat", true); err != nil {
		t.Fatalf("removeLegacySeatUnit: %v", err)
	}

	// Darwin installOneForGOOS with writeOnly=false (uses fake launchctl).
	if err := installOneForGOOS(context.Background(), "darwin", root, rootID, fakeCLI, "seat-darwin", objects.ConstPersonaDefaultOperator, 15, false, false); err != nil {
		t.Fatalf("installOneForGOOS darwin: %v", err)
	}

	// Linux installOneForGOOS with writeOnly=false (uses fake systemctl -> success).
	if err := installOneForGOOS(context.Background(), "linux", root, rootID, fakeCLI, "seat-linux", objects.ConstPersonaDefaultOperator, 15, true, false); err != nil {
		t.Fatalf("installOneForGOOS linux success: %v", err)
	}

	// Linux installOneForGOOS with failing systemctl -> returns error.
	if err := fileutil.WriteFile(fakeSystemctl, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installOneForGOOS(context.Background(), "linux", root, rootID, fakeCLI, "seat-linux-fail", objects.ConstPersonaDefaultOperator, 15, false, false); err == nil {
		t.Fatal("expected error when systemctl enable --now fails")
	}

	// personaForSeat with explicit PersonaRef in peer_seats.json.
	if err := fileutil.MkdirAll(filepath.Dir(paths.PeerSeatsPath(root)), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := agentfeed.SavePeerSeats(root, agentfeed.PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]agentfeed.PeerSeatRecord{
			"worker-1": {Wake: agentfeed.WakeMembraneAgentAPI, PersonaRef: "PER-CUSTOM"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if got := personaForSeat(root, "worker-1"); got != "PER-CUSTOM" {
		t.Fatalf("personaForSeat: got %q, want PER-CUSTOM", got)
	}
	if err := persistSeatPersona(root, "worker-1", "PER-CUSTOM"); err != nil {
		t.Fatalf("persistSeatPersona worker: %v", err)
	}
	loaded, err := agentfeed.LoadPeerSeats(root)
	if err != nil || loaded.Seats["worker-1"].Duty != agentfeed.SeatKindWorker {
		t.Fatalf("expected worker duty, got %+v err=%v", loaded.Seats["worker-1"], err)
	}

	// linuxUnitPath / darwinPlistPath error branches when HOME and LaunchAgentsDir are empty.
	t.Setenv("HOME", "")
	t.Setenv(zqkenv.LaunchAgentsDir().Name(), "")
	if _, err := linuxUnitPath("com.zqk.mesh.seat-worker.x"); err == nil {
		t.Fatal("expected linuxUnitPath error when HOME is empty")
	}
	if _, err := darwinPlistPath("com.zqk.mesh.seat-worker.x"); err == nil {
		t.Fatal("expected darwinPlistPath error when HOME and LaunchAgentsDir are empty")
	}
}
