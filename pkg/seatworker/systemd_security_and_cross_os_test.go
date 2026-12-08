package seatworker

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestLinuxUnit_QuotesSpacesAndStripsInjectedNewlines(t *testing.T) {
	t.Parallel()
	root := "/srv/my project/repo\nExecStartPost=/bin/evil"
	bin := "/opt/my tools/zqk"
	seat := "peer-1\nUser=root"
	persona := "PER-OPERATOR\r\nEnvironment=PWN=1"
	unit := linuxUnit(root, "root123", bin, seat, persona, 15, true)

	if strings.Contains(unit, "\nExecStartPost=") {
		t.Fatalf("newline directive injection was not stripped:\n%s", unit)
	}
	if strings.Contains(unit, "\nUser=root") {
		t.Fatalf("seat newline directive injection was not stripped:\n%s", unit)
	}
	if strings.Contains(unit, "\nEnvironment=PWN=1") {
		t.Fatalf("persona newline directive injection was not stripped:\n%s", unit)
	}
	if !strings.Contains(unit, `ExecStart="/opt/my tools/zqk" `) {
		t.Fatalf("expected ExecStart binary path with spaces to be quoted:\n%s", unit)
	}
	if !strings.Contains(unit, `Environment="`+zqkenv.ProjectRoot().Name()+`=/srv/my project/repoExecStartPost=/bin/evil"`) {
		t.Fatalf("expected Environment value with spaces to be quoted:\n%s", unit)
	}
}

func TestInstallOneForGOOS_LinuxDarwinAndUnsupported(t *testing.T) {
	home, root := stableTestRoot(t)
	rootID := hostservice.RootID(root)
	bin := filepath.Join(root, "zqk")
	if err := fileutil.WriteFile(bin, []byte("#!/bin/sh\n"), paths.FilePerm755); err != nil {
		t.Fatal(err)
	}

	// Pre-create legacy linux unit to verify removal during installOneForGOOS("linux", ..., writeOnly=true)
	legacyLinux, err := linuxUnitPath(LegacyUnitLabel("peer-linux-1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Dir(legacyLinux), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(legacyLinux, []byte("legacy"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	if err := installOneForGOOS(context.Background(), "linux", root, rootID, bin, "peer-linux-1", "PER-OP", 20, false, true); err != nil {
		t.Fatalf("linux writeOnly install failed: %v", err)
	}
	if _, err := fileutil.Stat(legacyLinux); err == nil {
		t.Fatalf("expected legacy linux unit to be removed")
	}
	unitPath := filepath.Join(home, ".config", "systemd", "user", UnitLabel(rootID, "peer-linux-1")+".service")
	raw, err := fileutil.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("expected linux unit file at %s: %v", unitPath, err)
	}
	if !strings.Contains(string(raw), "ExecStart=") {
		t.Fatalf("linux unit missing ExecStart:\n%s", raw)
	}

	// Non-writeOnly linux path with stub systemctl on unix
	if runtime.GOOS != "windows" {
		fakeBin := filepath.Join(home, "fakebin")
		if err := fileutil.MkdirAll(fakeBin, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(fakeBin, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", fakeBin)
		if err := installOneForGOOS(context.Background(), "linux", root, rootID, bin, "peer-linux-2", "PER-OP", 20, false, false); err != nil {
			t.Fatalf("linux non-writeOnly with stub systemctl failed: %v", err)
		}

		// Failure branch of systemctl enable --now
		if err := fileutil.WriteFile(filepath.Join(fakeBin, "systemctl"), []byte("#!/bin/sh\nif [ \"$2\" = \"enable\" ]; then exit 1; fi\nexit 0\n"), paths.FilePerm700); err != nil {
			t.Fatal(err)
		}
		if err := installOneForGOOS(context.Background(), "linux", root, rootID, bin, "peer-linux-3", "PER-OP", 20, false, false); err == nil {
			t.Fatalf("expected error when systemctl enable --now fails")
		}
	}

	// Unsupported GOOS
	if err := installOneForGOOS(context.Background(), "plan9", root, rootID, bin, "peer-p9", "PER-OP", 20, false, true); err == nil {
		t.Fatalf("expected error for unsupported GOOS")
	}

	// darwinPlist empty PATH fallback
	t.Setenv("PATH", "")
	plist := darwinPlist(root, rootID, bin, "peer-darwin-1", "PER-OP", 15, false, filepath.Join(root, "logs"))
	if !strings.Contains(plist, "/usr/bin:/bin:/usr/sbin:/sbin") {
		t.Fatalf("expected default PATH fallback in darwinPlist")
	}
}

func TestPersistSeatPersona_DutyAssignment(t *testing.T) {
	_, root := stableTestRoot(t)
	if err := fileutil.MkdirAll(filepath.Dir(paths.PeerSeatsPath(root)), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	seats := agentfeed.PeerSeatsFile{
		SchemaVersion: "1",
		Seats: map[string]agentfeed.PeerSeatRecord{
			"mcp-seat":   {Wake: agentfeed.WakeMembraneMCP},
			"stamp-seat": {Wake: agentfeed.WakeMembraneStamp},
		},
	}
	if err := agentfeed.SavePeerSeats(root, seats); err != nil {
		t.Fatal(err)
	}
	if err := persistSeatPersona(root, "mcp-seat", "PER-COORD"); err != nil {
		t.Fatal(err)
	}
	if err := persistSeatPersona(root, "stamp-seat", "PER-WORK"); err != nil {
		t.Fatal(err)
	}
	loaded, err := agentfeed.LoadPeerSeats(root)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Seats["mcp-seat"].Duty != agentfeed.SeatKindCoordinator {
		t.Fatalf("expected coordinator duty for mcp seat, got %q", loaded.Seats["mcp-seat"].Duty)
	}
	if loaded.Seats["stamp-seat"].Duty != agentfeed.SeatKindWorker {
		t.Fatalf("expected worker duty for stamp seat, got %q", loaded.Seats["stamp-seat"].Duty)
	}
}
