package seatworker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLinuxUnit_PreventsDirectiveInjectionAndQuotesSpaces(t *testing.T) {
	unit := linuxUnit(
		"/tmp/my repo\nExecStartPre=/bin/evil",
		"root123",
		"/usr/local/bin/zqk",
		"seat-1\r\nUser=root",
		"PER-TEST",
		10,
		true,
	)
	if strings.Contains(unit, "\nExecStartPre=") {
		t.Fatalf("newline directive injection was not neutralized:\n%s", unit)
	}
	if strings.Contains(unit, "\nUser=root") {
		t.Fatalf("CRLF directive injection was not neutralized:\n%s", unit)
	}
	if !strings.Contains(unit, `WorkingDirectory="/tmp/my repoExecStartPre=/bin/evil"`) {
		t.Fatalf("expected quoted WorkingDirectory with spaces, got:\n%s", unit)
	}
}

func TestDarwinPlist_EmptyPathFallbackAndLegacyRemovalWriteOnly(t *testing.T) {
	t.Setenv("PATH", "")
	plist := darwinPlist("/tmp/root", "rid", "/tmp/bin/zqk", "seat-a", "PER-A", 5, false, "/tmp/logs")
	if !strings.Contains(plist, "/usr/bin:/bin:/usr/sbin:/sbin") {
		t.Fatalf("expected default PATH fallback in plist, got:\n%s", plist)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	legacyPath, err := darwinPlistPath(LegacyUnitLabel("seat-legacy"))
	if err != nil {
		t.Fatalf("darwinPlistPath failed: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Dir(legacyPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := fileutil.WriteFile(legacyPath, []byte("legacy"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := removeLegacySeatUnit(context.Background(), "seat-legacy", true); err != nil {
		t.Fatalf("removeLegacySeatUnit(writeOnly) failed: %v", err)
	}
	if fileutil.Exists(legacyPath) {
		t.Fatalf("expected legacy plist %s to be removed", legacyPath)
	}
}

func TestInstall_ErrorGuards(t *testing.T) {
	if err := Install(context.Background(), InstallConfig{ProjectRoot: ""}); err == nil {
		t.Fatal("expected error for empty ProjectRoot")
	}
	if _, err := resolveWorkerBinary(t.TempDir(), filepath.Join(t.TempDir(), "nonexistent-bin")); err == nil {
		t.Fatal("expected error for missing worker binary")
	}
}
