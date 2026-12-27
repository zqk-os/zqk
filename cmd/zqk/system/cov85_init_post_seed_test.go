package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestCov85Init_RunPostInitSeeding_MissingAnswerFileAndSeedArchive(t *testing.T) {
	cwd := cov85InitUnboundRoots(t)
	var out bytes.Buffer
	progress := newInitProgress(context.Background(), &out, false)
	seated, err := runPostInitSeedingAndDiscovery(context.Background(), "",
		filepath.Join(cwd, "missing-answers.yaml"), filepath.Join(cwd, "missing.csnap"),
		storage.ConflictPolicyOverwrite, false, false, cov85InitLogger(), &out, progress)
	if err == nil || !strings.Contains(err.Error(), "failed to apply seed archive") {
		t.Fatalf("runPostInitSeedingAndDiscovery = (%v, %v), want seed archive error", seated, err)
	}
	if seated {
		t.Error("seating reported as seeded without a project root")
	}
}

func TestCov85Init_RunSnapshotInit_RejectsUnsafeTargets(t *testing.T) {
	original := cov85InitSeededProject(t, "cmd.system.cov85.init.snapshot")
	snap := CheckSnapshot{}
	snap.Metadata.ProjectRoot = original
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	snapshotPath := filepath.Join(t.TempDir(), "snapshot.json")
	cov85InitWriteFile(t, snapshotPath, string(data))

	cases := []struct {
		name    string
		setup   func(t *testing.T, target string)
		wipe    bool
		wantErr string
	}{
		{
			name:    "wipe without force",
			setup:   func(t *testing.T, target string) { cov85InitMkdir(t, datacell.ProcessPrimaryDir(target)) },
			wipe:    true,
			wantErr: "wipe mode requires --force",
		},
		{
			name: "data dir is a file",
			setup: func(t *testing.T, target string) {
				cov85InitWriteFile(t, filepath.Join(target, paths.ProjectDataDir), "file")
			},
			wantErr: "failed to create project data directory",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := t.TempDir()
			tc.setup(t, target)
			progress := newInitProgress(context.Background(), &bytes.Buffer{}, false)
			err := runSnapshotInit(target, "cov85-snapshot", snapshotPath, false, tc.wipe, false, cov85InitLogger(), progress)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("runSnapshotInit = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestCov85Init_RunLegacyInit_EarlyFailures(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(t *testing.T, root string)
		force   bool
		wantErr string
	}{
		{
			name: "data dir is a file",
			setup: func(t *testing.T, root string) {
				cov85InitWriteFile(t, filepath.Join(root, paths.ProjectDataDir), "file")
			},
			wantErr: "failed to create project data directory",
		},
		{
			name: "forced config rewrite over a directory",
			setup: func(t *testing.T, root string) {
				cov85InitMkdir(t, filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName))
			},
			force:   true,
			wantErr: "failed to update config file",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.setup(t, root)
			progress := newInitProgress(context.Background(), &bytes.Buffer{}, false)
			err := runLegacyInit(root, "cov85-legacy", "standard", tc.force, true, cov85InitLogger(), progress)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("runLegacyInit = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
