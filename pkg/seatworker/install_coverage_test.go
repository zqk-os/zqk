package seatworker

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSeatWorker_InstallWriteOnly_And_LegacyRemoval(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	projectRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	// Pre-create a legacy seat unit in fakeHome to verify removeLegacySeatUnit removes it under writeOnly=true
	seat := "peer-agent-cov"
	legacyLabel := LegacyUnitLabel(seat)
	var legacyPath string
	switch runtime.GOOS {
	case "darwin":
		var err error
		legacyPath, err = darwinPlistPath(legacyLabel)
		if err != nil {
			t.Fatal(err)
		}
	case "linux":
		var err error
		legacyPath, err = linuxUnitPath(legacyLabel)
		if err != nil {
			t.Fatal(err)
		}
	}
	if legacyPath != "" {
		if err := fileutil.MkdirAll(filepath.Dir(legacyPath), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(legacyPath, []byte("legacy"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
	}

	// Empty project root fails closed
	if err := Install(context.Background(), InstallConfig{}); err == nil {
		t.Fatal("expected error for empty ProjectRoot")
	}

	// Install in WriteOnly mode with explicit seat, persona, and fake binary
	fakeBin := filepath.Join(projectRoot, "zqk-fake")
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Install refuses Go test TempDir roots (anti-contamination safety guard)
	if err := Install(context.Background(), InstallConfig{
		ProjectRoot: projectRoot,
		Binary:      fakeBin,
		Seats:       []string{seat},
		WriteOnly:   true,
	}); err == nil {
		t.Fatal("expected Install to refuse Go test TempDir root")
	}

	// installOne in writeOnly mode writes unit to fakeHome and cleans up legacy unit
	if err := installOne(context.Background(), projectRoot, "rid1", fakeBin, seat, "PER-COMMUNITY-TPM", 15, true, true); err != nil {
		t.Fatalf("installOne(writeOnly) failed: %v", err)
	}

	if legacyPath != "" {
		if _, err := fileutil.Stat(legacyPath); err == nil {
			t.Fatalf("expected legacy unit %s to be removed", legacyPath)
		}
	}

	// Error path: installOne with unwritable projectRoot (regular file blocking logs dir)
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := installOne(context.Background(), blocker, "rid", fakeBin, seat, "", 10, false, true); err == nil {
		t.Fatal("expected installOne error when log dir cannot be created")
	}

	// Render both darwinPlist and linuxUnit with execNC=true and persona set
	plist := darwinPlist(projectRoot, "rid1", fakeBin, seat, "PER-COMMUNITY-TPM", 15, true, filepath.Join(projectRoot, "logs"))
	if !strings.Contains(plist, "--execute-non-comms") || !strings.Contains(plist, "PER-COMMUNITY-TPM") {
		t.Fatalf("darwinPlist missing expected args:\n%s", plist)
	}
	unit := linuxUnit(projectRoot, "rid1", fakeBin, seat, "PER-COMMUNITY-TPM", 15, true)
	if !strings.Contains(unit, "--execute-non-comms") || !strings.Contains(unit, "PER-COMMUNITY-TPM") {
		t.Fatalf("linuxUnit missing expected args:\n%s", unit)
	}
}
