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

func newNonTestTempBase(t *testing.T, suffix string) string {
	t.Helper()
	base := filepath.Join(fileutil.TempDir(), fmt.Sprintf("zqk-sw-bnd-%s-%d", suffix, os.Getpid()))
	if err := fileutil.RemoveAll(base); err != nil && !fileutil.IsNotExist(err) {
		t.Fatalf("pre-clean %s: %v", base, err)
	}
	if err := fileutil.MkdirAll(base, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", base, err)
	}
	t.Cleanup(func() {
		if err := fileutil.RemoveAll(base); err != nil && !fileutil.IsNotExist(err) {
			t.Errorf("cleanup %s: %v", base, err)
		}
	})
	return base
}

func TestInstall_BoundaryErrors(t *testing.T) {
	base := newNonTestTempBase(t, "install-err")
	root := filepath.Join(base, "kernel")
	if err := fileutil.MkdirAll(root, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}

	// 1. RefuseMeshSeatWorkerBinary: binary outside the seated project root is refused.
	outsideBin := filepath.Join(base, "outside-zqk")
	if err := fileutil.WriteFile(outsideBin, []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755); err != nil {
		t.Fatalf("write outside bin: %v", err)
	}
	if err := Install(context.Background(), InstallConfig{
		ProjectRoot: root,
		Binary:      outsideBin,
		Seats:       []string{"seat-a"},
		WriteOnly:   true,
	}); err == nil {
		t.Fatal("expected Install to refuse worker binary outside seated root")
	}

	insideBin := filepath.Join(root, "zqk-cli")
	if err := fileutil.WriteFile(insideBin, []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755); err != nil {
		t.Fatalf("write inside bin: %v", err)
	}

	// 2. persistSeatPersona error when peer_seats.json is corrupt JSON.
	peerPath := paths.PeerSeatsPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(peerPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir peer dir: %v", err)
	}
	if err := fileutil.WriteFile(peerPath, []byte("{corrupt-json"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt peer_seats: %v", err)
	}
	if err := Install(context.Background(), InstallConfig{
		ProjectRoot: root,
		Binary:      insideBin,
		Seats:       []string{"seat-a"},
		WriteOnly:   true,
	}); err == nil {
		t.Fatal("expected Install to fail when peer_seats.json is corrupt")
	}

	// 3. installOne error when HOME and LaunchAgentsDir are empty.
	if err := agentfeed.SavePeerSeats(root, agentfeed.PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]agentfeed.PeerSeatRecord{
			"seat-a": {Wake: agentfeed.WakeMembraneAgentAPI},
		},
	}); err != nil {
		t.Fatalf("SavePeerSeats: %v", err)
	}
	t.Setenv("HOME", "")
	t.Setenv(zqkenv.LaunchAgentsDir().Name(), "")
	if err := Install(context.Background(), InstallConfig{
		ProjectRoot: root,
		Binary:      insideBin,
		Seats:       []string{"seat-a"},
		WriteOnly:   true,
	}); err == nil {
		t.Fatal("expected Install to fail when installOne cannot resolve unit path")
	}
}

func TestResolveSeatsAndPersistPersona_ErrorAndNilMapBoundaries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	peerPath := paths.PeerSeatsPath(root)
	if err := fileutil.MkdirAll(filepath.Dir(peerPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir peer dir: %v", err)
	}

	// Corrupt peer_seats.json triggers LoadPeerSeats errors in both resolveSeats and persistSeatPersona.
	if err := fileutil.WriteFile(peerPath, []byte("{bad"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt peer_seats: %v", err)
	}
	if _, err := resolveSeats(root, nil); err == nil {
		t.Fatal("expected resolveSeats error on corrupt peer_seats.json")
	}
	if err := persistSeatPersona(root, "seat-1", objects.ConstPersonaDefaultOperator); err == nil {
		t.Fatal("expected persistSeatPersona error on corrupt peer_seats.json")
	}

	// Valid JSON with omitted seats field leaves f.Seats == nil; persistSeatPersona initializes it.
	if err := fileutil.WriteFile(peerPath, []byte(`{"schema_version":"1"}`), paths.FilePerm644); err != nil {
		t.Fatalf("write nil-map peer_seats: %v", err)
	}
	if err := persistSeatPersona(root, "seat-init", "PER-TEST-INIT"); err != nil {
		t.Fatalf("persistSeatPersona nil-map: %v", err)
	}
	loaded, err := agentfeed.LoadPeerSeats(root)
	if err != nil {
		t.Fatalf("LoadPeerSeats: %v", err)
	}
	if loaded.Seats["seat-init"].PersonaRef != "PER-TEST-INIT" {
		t.Fatalf("got PersonaRef=%q, want PER-TEST-INIT", loaded.Seats["seat-init"].PersonaRef)
	}
}

func TestInstallOneForGOOS_AllErrorAndUnsupportedBranches(t *testing.T) {
	root := t.TempDir()
	rootID := hostservice.RootID(root)
	bin := filepath.Join(root, "zqk")
	if err := fileutil.WriteFile(bin, []byte("#!/bin/sh\n"), paths.DirPerm755); err != nil {
		t.Fatalf("write fake bin: %v", err)
	}

	// Unsupported GOOS fails closed.
	if err := installOneForGOOS(context.Background(), "plan9", root, rootID, bin, "seat-p9", objects.ConstPersonaDefaultOperator, 15, false, true); err == nil || !strings.Contains(err.Error(), "unsupported GOOS plan9") {
		t.Fatalf("expected unsupported GOOS error, got %v", err)
	}

	// Empty HOME + LaunchAgentsDir hits removeLegacySeatUnitForGOOS error + darwinPlistPath / linuxUnitPath errors.
	t.Setenv("HOME", "")
	t.Setenv(zqkenv.LaunchAgentsDir().Name(), "")
	if err := installOneForGOOS(context.Background(), "darwin", root, rootID, bin, "seat-d-nohome", objects.ConstPersonaDefaultOperator, 15, false, true); err == nil {
		t.Fatal("expected darwin install error when HOME and LaunchAgentsDir are empty")
	}
	if err := installOneForGOOS(context.Background(), "linux", root, rootID, bin, "seat-l-nohome", objects.ConstPersonaDefaultOperator, 15, false, true); err == nil {
		t.Fatal("expected linux install error when HOME is empty")
	}

	// Darwin MkdirAll error: LaunchAgentsDir is blocked by a regular file.
	blockerFile := filepath.Join(t.TempDir(), "file-not-dir")
	if err := fileutil.WriteFile(blockerFile, []byte("block"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv(zqkenv.LaunchAgentsDir().Name(), filepath.Join(blockerFile, "sub"))
	if err := installOneForGOOS(context.Background(), "darwin", root, rootID, bin, "seat-d-mkdir", objects.ConstPersonaDefaultOperator, 15, false, true); err == nil {
		t.Fatal("expected darwin MkdirAll error")
	}

	// Darwin WriteFile error: target plist path is an existing directory.
	launchDir := filepath.Join(t.TempDir(), "LaunchAgents")
	t.Setenv(zqkenv.LaunchAgentsDir().Name(), launchDir)
	darwinTarget := filepath.Join(launchDir, UnitLabel(rootID, "seat-d-dir")+".plist")
	if err := fileutil.MkdirAll(darwinTarget, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir darwin target: %v", err)
	}
	if err := installOneForGOOS(context.Background(), "darwin", root, rootID, bin, "seat-d-dir", objects.ConstPersonaDefaultOperator, 15, false, true); err == nil {
		t.Fatal("expected darwin WriteFile error when target plist is a directory")
	}

	// Linux MkdirAll error: $HOME/.config is a regular file.
	badHome := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badHome, ".config"), []byte("block"), paths.FilePerm644); err != nil {
		t.Fatalf("write .config blocker: %v", err)
	}
	t.Setenv("HOME", badHome)
	if err := installOneForGOOS(context.Background(), "linux", root, rootID, bin, "seat-l-mkdir", objects.ConstPersonaDefaultOperator, 15, false, true); err == nil {
		t.Fatal("expected linux MkdirAll error when $HOME/.config is a file")
	}

	// Linux WriteFile error: target .service path is an existing directory.
	goodHome := t.TempDir()
	t.Setenv("HOME", goodHome)
	linuxTarget, err := linuxUnitPath(UnitLabel(rootID, "seat-l-dir"))
	if err != nil {
		t.Fatalf("linuxUnitPath: %v", err)
	}
	if err := fileutil.MkdirAll(linuxTarget, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir linux target: %v", err)
	}
	if err := installOneForGOOS(context.Background(), "linux", root, rootID, bin, "seat-l-dir", objects.ConstPersonaDefaultOperator, 15, false, true); err == nil {
		t.Fatal("expected linux WriteFile error when target unit is a directory")
	}
}

func TestRemoveLegacySeatUnitForGOOS_AndDarwinPlistFallbacks(t *testing.T) {
	home := t.TempDir()
	launchDir := filepath.Join(home, "Library", "LaunchAgents")
	binDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(binDir, "launchctl"), []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755); err != nil {
		t.Fatalf("write fake launchctl: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(binDir, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755); err != nil {
		t.Fatalf("write fake systemctl: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv(zqkenv.LaunchAgentsDir().Name(), launchDir)
	t.Setenv("PATH", binDir)

	// Pre-create legacy darwin plist and linux unit; verify writeOnly=false removes both via fake supervisor tools.
	dPath, err := darwinPlistPath(LegacyUnitLabel("leg-darwin"))
	if err != nil {
		t.Fatalf("darwinPlistPath: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Dir(dPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir darwin legacy dir: %v", err)
	}
	if err := fileutil.WriteFile(dPath, []byte("old-plist"), paths.FilePerm644); err != nil {
		t.Fatalf("write legacy plist: %v", err)
	}
	if err := removeLegacySeatUnitForGOOS(context.Background(), "darwin", "leg-darwin", false); err != nil {
		t.Fatalf("removeLegacySeatUnitForGOOS darwin: %v", err)
	}
	if _, statErr := fileutil.Stat(dPath); statErr == nil {
		t.Fatalf("expected legacy darwin plist %s to be removed", dPath)
	}

	lPath, err := linuxUnitPath(LegacyUnitLabel("leg-linux"))
	if err != nil {
		t.Fatalf("linuxUnitPath: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Dir(lPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir linux legacy dir: %v", err)
	}
	if err := fileutil.WriteFile(lPath, []byte("old-unit"), paths.FilePerm644); err != nil {
		t.Fatalf("write legacy unit: %v", err)
	}
	if err := removeLegacySeatUnitForGOOS(context.Background(), "linux", "leg-linux", false); err != nil {
		t.Fatalf("removeLegacySeatUnitForGOOS linux: %v", err)
	}
	if _, statErr := fileutil.Stat(lPath); statErr == nil {
		t.Fatalf("expected legacy linux unit %s to be removed", lPath)
	}

	// darwinPlist with empty HOME and empty PATH hits UserHomeDir error swallow and default PATH fallback.
	t.Setenv("HOME", "")
	t.Setenv("PATH", "")
	plist := darwinPlist("/proj/root", "deadbeef", "/proj/root/bin/zqk", "seat-1", objects.ConstPersonaDefaultOperator, 30, false, "/proj/root/logs")
	if !strings.Contains(plist, "/usr/bin:/bin:/usr/sbin:/sbin") {
		t.Fatalf("expected default PATH fallback in plist:\n%s", plist)
	}
}
