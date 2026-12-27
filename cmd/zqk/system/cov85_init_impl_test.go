package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCov85Init_ResolveInitProjectRoot_CwdFallbackRejectsNestedRoot(t *testing.T) {
	cwd := cov85InitUnboundRoots(t)
	cov85InitMkdir(t, filepath.Join(cwd, "child", paths.ProjectDataDir))

	_, _, err := resolveInitProjectRootAndName("")
	if err == nil || !strings.Contains(err.Error(), "cannot initialize project") {
		t.Fatalf("resolveInitProjectRootAndName with nested child root = %v, want nesting error", err)
	}
}

func TestCov85Init_ValidateInitSeedOptions_ExistingSeed(t *testing.T) {
	root := t.TempDir()
	seed := filepath.Join(root, "house.csnap")
	cov85InitWriteFile(t, seed, "placeholder")

	resolved, policy, err := validateInitSeedOptions(root, "", seed, string(storage.ConflictPolicySkip))
	if err != nil || resolved != seed || policy != storage.ConflictPolicySkip {
		t.Fatalf("validateInitSeedOptions = (%q, %q, %v), want (%q, skip, nil)", resolved, policy, err, seed)
	}
}

func TestCov85Init_ResolveInitMode_DetectsLegacyCodebase(t *testing.T) {
	root := t.TempDir()
	cov85InitWriteFile(t, filepath.Join(root, "main.go"), "package main\n")

	mode, legacy := resolveInitMode(root, "", false, false, cov85InitLogger())
	if mode != InitModeLegacy || !legacy {
		t.Fatalf("resolveInitMode on existing codebase = (%s, %v), want (legacy, true)", mode, legacy)
	}
}

func TestCov85Init_NewInitRunProgress_StructuredFormatIsNonInteractive(t *testing.T) {
	cmd := &cobra.Command{Use: "init"}
	cmd.Flags().String(cli.FlagFormat, "", "output format")
	if err := cmd.Flags().Set(cli.FlagFormat, string(cli.FormatJSON)); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd.SetOut(&out)

	_, writer, progress := newInitRunProgress(cmd, true)
	if progress.interactive {
		t.Error("--format json init progress should be non-interactive")
	}
	if writer != &out || !progress.noStarter {
		t.Errorf("progress writer/noStarter = (%v, %v), want command output and true", writer, progress.noStarter)
	}
}

func TestCov85Init_SeedInitDefaultPacks_EmptyRootIsNonFatal(t *testing.T) {
	seated, err := seedInitDefaultPacks(context.Background(), "", cov85InitLogger())
	if err != nil || seated {
		t.Fatalf("seedInitDefaultPacks(\"\") = (%v, %v), want (false, nil)", seated, err)
	}
}

func TestCov85Init_EnsurePostInitSchedulerJobs_EmptyRoot(t *testing.T) {
	err := ensurePostInitSchedulerJobs("", true, false, cov85InitLogger())
	if err == nil || !strings.Contains(err.Error(), "init --with-maintenance-jobs failed") {
		t.Fatalf("with maintenance jobs = %v, want fail-loud error", err)
	}
	if err := ensurePostInitSchedulerJobs("", false, false, cov85InitLogger()); err != nil {
		t.Errorf("without maintenance jobs should only warn, got %v", err)
	}
}

func TestCov85Init_EnsureInitGitignoreAndBootstrapDirErrors(t *testing.T) {
	root := t.TempDir()
	cov85InitMkdir(t, filepath.Join(root, ".gitignore"))
	ensureInitGitignore(root, cov85InitLogger())
	if info, err := fileutil.Stat(filepath.Join(root, ".gitignore")); err != nil || !info.IsDir() {
		t.Errorf(".gitignore directory should be left untouched: %v", err)
	}

	cov85InitWriteFile(t, filepath.Join(root, paths.ProjectDataDir), "not a directory")
	err := extractInitBootstrapDir(root, false, cov85InitLogger())
	if err == nil || !strings.Contains(err.Error(), "failed to create specs directory") {
		t.Fatalf("extractInitBootstrapDir under a file = %v, want specs directory error", err)
	}
}

func TestCov85Init_EnsureLegacyInitDirectories(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, paths.ProjectDataDir)
	processDir := datacell.ProcessPrimaryDir(root)
	cov85InitMkdir(t, processDir)
	if err := ensureLegacyInitDirectories(dataDir, processDir, cov85InitLogger()); err != nil {
		t.Fatalf("existing process dir: %v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(processDir, "policies")); err != nil {
		t.Errorf("missing process subdirectories should be added: %v", err)
	}

	blocker := filepath.Join(root, "blocker")
	cov85InitWriteFile(t, blocker, "file")
	if err := ensureLegacyInitDirectories(dataDir, filepath.Join(blocker, "process"), cov85InitLogger()); err == nil {
		t.Error("process dir under a file should fail")
	}
	if err := ensureLegacyInitDirectories(filepath.Join(blocker, paths.ProjectDataDir), processDir, cov85InitLogger()); err == nil {
		t.Error("project data dir under a file should fail")
	}
}

func TestCov85Init_SyncLegacyInitConfigFiles(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, paths.ProjectDataDir)
	configPath := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
	cov85InitWriteFile(t, configPath, "project:\n  name: keep-me\n")

	if err := syncLegacyInitConfigFiles(root, dataDir, "legacy", "standard", false, cov85InitLogger()); err != nil {
		t.Fatalf("sync without force: %v", err)
	}
	if !strings.Contains(cov85InitReadFile(t, configPath), "keep-me") {
		t.Error("existing config should be preserved without --force")
	}
	if err := syncLegacyInitConfigFiles(root, dataDir, "legacy", "standard", true, cov85InitLogger()); err != nil {
		t.Fatalf("sync with force: %v", err)
	}
	if !strings.Contains(cov85InitReadFile(t, configPath), "name: legacy") {
		t.Error("--force should rewrite the project config")
	}
}

func TestCov85Init_NeedsLegacyBootstrapExtraction(t *testing.T) {
	root := t.TempDir()
	if !needsLegacyBootstrapExtraction(root, true) {
		t.Error("--force should always extract")
	}
	cov85InitMkdir(t, filepath.Join(root, paths.ProcessInternalObjectSpecsDir))
	if !needsLegacyBootstrapExtraction(root, false) {
		t.Error("empty object specs dir should extract")
	}
	cov85InitWriteFile(t, filepath.Join(root, paths.ProcessInternalObjectSpecsDir, "goal.yaml"), "kind: object_spec\n")
	if needsLegacyBootstrapExtraction(root, false) {
		t.Error("populated object specs dir should not extract")
	}
}

func TestCov85Init_LoadSnapshotInitObjects_CorruptCompressedSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.csnap")
	cov85InitWriteFile(t, path, "not a compressed snapshot")

	if objs, err := loadSnapshotInitObjects(path, cov85InitLogger()); err == nil {
		t.Fatalf("corrupt .csnap = %d objects, want error", len(objs))
	}
}

func TestCov85Init_RunGreenfieldInit_EarlyFailures(t *testing.T) {
	cases := []struct {
		name, blocker, wantErr string
	}{
		{name: "marker", blocker: paths.ProjectDataDir, wantErr: "write init progress marker"},
		{name: "data dir", blocker: filepath.Join(paths.ProjectDataDir, paths.CacheDir), wantErr: "failed to create project data directory"},
		{name: "process dir", blocker: paths.ProcessDir, wantErr: "failed to create"},
		{name: "config", blocker: paths.ConfigDir, wantErr: "failed to create config file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.blocker != paths.ProjectDataDir {
				cov85InitMkdir(t, filepath.Join(root, paths.ProjectDataDir, paths.StateDir))
			}
			cov85InitWriteFile(t, filepath.Join(root, tc.blocker), "blocks a directory")
			progress := newInitProgress(context.Background(), &bytes.Buffer{}, false)
			err := runGreenfieldInit(root, "cov85", "standard", false, true, cov85InitLogger(), progress)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("runGreenfieldInit = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestCov85Init_RestoreObjectsFromSnapshot_ExistingObjectIsSkipped(t *testing.T) {
	root := cov85InitSeededProject(t, "cmd.system.cov85.init.restore")
	goal := map[string]any{
		objects.FieldKeyID:            "GOAL-COV85-RESTORE",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Restored once",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if err := restoreObjectsFromSnapshot(root, []map[string]any{goal}, false, cov85InitLogger()); err != nil {
			t.Fatalf("restore attempt %d: %v", attempt, err)
		}
	}
}
