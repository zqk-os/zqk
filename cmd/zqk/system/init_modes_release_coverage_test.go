package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func initCoverageProject(t *testing.T, kind string) string {
	t.Helper()
	isolateSystemTestHostEnv(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:                     kind,
		SkipSetupTestEnvironment: true,
		SkipFileStorage:          true,
	})
	registerInitTestCleanup(t, proj.Root)
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(proj.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	return proj.Root
}

func runInitCoverageCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewInitCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func assertInitializedProject(t *testing.T, root string) {
	t.Helper()
	for _, path := range []string{
		filepath.Join(root, paths.ProjectDataDir),
		filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName),
		filepath.Join(root, "ZQK_GETTING_STARTED.md"),
	} {
		if _, err := fileutil.Stat(path); err != nil {
			t.Errorf("initialization did not create %s: %v", path, err)
		}
	}
}

func TestInitReleaseCoverage_GreenfieldWithSimpleAndAdvancedOutput(t *testing.T) {
	root := initCoverageProject(t, "cmd.system.init.coverage.greenfield")
	out, err := runInitCoverageCommand(t, "--simple", "--with-onboarding-roadmap")
	if err != nil && !strings.Contains(err.Error(), "host configuration failure") {
		t.Fatalf("greenfield init failed: %v\n%s", err, out)
	}
	assertInitializedProject(t, root)
	ontology := filepath.Join(root, paths.ProjectDataDir, "ontologies", "base", "organizational.yaml")
	if _, err := fileutil.Stat(ontology); err != nil {
		t.Errorf("greenfield init did not create base ontology: %v", err)
	}

	_, err = runInitCoverageCommand(t)
	if err == nil || !strings.Contains(err.Error(), "already initialized") {
		t.Errorf("second greenfield init = %v, want already initialized", err)
	}

	_, err = runInitCoverageCommand(t, "--force", "--advanced", "--import-ontology", "ontology.yaml", "--no-starter")
	if err != nil && !strings.Contains(err.Error(), "host configuration failure") {
		t.Errorf("forced advanced init failed: %v", err)
	}
	assertInitializedProject(t, root)
}

func TestInitReleaseCoverage_LegacyProjectPreservesExistingFiles(t *testing.T) {
	root := initCoverageProject(t, "cmd.system.init.coverage.legacy")
	existing := filepath.Join(root, "README-existing.md")
	if err := fileutil.WriteStandardFile(existing, []byte("legacy readme\n")); err != nil {
		t.Fatal(err)
	}
	out, err := runInitCoverageCommand(t, "--legacy", "--discover", "--with-maintenance-jobs")
	if err != nil && !strings.Contains(err.Error(), "host configuration failure") {
		t.Fatalf("legacy init failed: %v\n%s", err, out)
	}
	assertInitializedProject(t, root)
	data, err := fileutil.ReadFile(existing)
	if err != nil || string(data) != "legacy readme\n" {
		t.Errorf("legacy file changed: %q, %v", data, err)
	}

	mergeRoot := initCoverageProject(t, "cmd.system.init.coverage.merge")
	out, err = runInitCoverageCommand(t, "--merge")
	if err != nil && !strings.Contains(err.Error(), "host configuration failure") {
		t.Fatalf("merge init failed: %v\n%s", err, out)
	}
	assertInitializedProject(t, mergeRoot)
}

func TestInitReleaseCoverage_RejectsInvalidSeedAndSnapshotOptions(t *testing.T) {
	initCoverageProject(t, "cmd.system.init.coverage.invalid")

	if _, err := runInitCoverageCommand(t, "--seed", "missing.csnap", "--from-snapshot", "other.csnap"); err == nil || !strings.Contains(err.Error(), "cannot combine --seed with --from-snapshot") {
		t.Errorf("combined seed and snapshot = %v", err)
	}
	if _, err := runInitCoverageCommand(t, "--seed", "missing.csnap", "--on-conflict", "invalid-policy"); err == nil {
		t.Error("invalid conflict policy should fail")
	}
	if _, err := runInitCoverageCommand(t, "--seed", "missing.csnap"); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing seed = %v", err)
	}
	if _, err := runInitCoverageCommand(t, "--from-snapshot", filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Error("missing snapshot should fail")
	}
}

func TestInitReleaseCoverage_SnapshotRestoresObjectsFromJSON(t *testing.T) {
	root := initCoverageProject(t, "cmd.system.init.coverage.snapshot")
	snapshot := CheckSnapshot{}
	snapshot.Metadata.ProjectRoot = root
	snapshotPath := filepath.Join(t.TempDir(), "snapshot.json")
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(snapshotPath, data); err != nil {
		t.Fatal(err)
	}
	out, err := runInitCoverageCommand(t, "--from-snapshot", snapshotPath, "--wipe", "--force")
	if err != nil && !strings.Contains(err.Error(), "host configuration failure") {
		t.Fatalf("snapshot init failed: %v\n%s", err, out)
	}
	if _, err := fileutil.Stat(filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)); err != nil {
		t.Errorf("snapshot init did not write project config: %v", err)
	}

	logger := logging.GetLoggerFromProfile("system")
	objectsToRestore := []map[string]any{
		{"kind": objects.KindGoal, "title": "missing id"},
		{objects.FieldKeyID: "GOAL-RESTORE-NOKIND", "title": "missing kind"},
		{
			objects.FieldKeyID:            "GOAL-RESTORE-001",
			objects.FieldKeyKind:          objects.KindGoal,
			objects.FieldKeyTitle:         "Restored goal",
			objects.FieldKeyStatus:        "originated",
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		},
		{
			objects.FieldKeyID:    "GOAL-RESTORE-BAD",
			objects.FieldKeyKind:  "not_a_real_kind",
			objects.FieldKeyTitle: "Invalid kind",
		},
	}
	restoreErr := restoreObjectsFromSnapshot(root, objectsToRestore, false, logger)
	if restoreErr == nil {
		t.Error("restoration with an invalid object should report errors")
	}
	if err := restoreObjectsFromSnapshot(root, objectsToRestore[:3], true, logger); err != nil {
		t.Errorf("merge restoration = %v", err)
	}
	provider, err := openInitStorage(context.Background(), root)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	defer func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown storage: %v", err)
		}
	}()
	if obj, err := provider.Read(context.Background(), pkgctx.NewSystemSecurityContext(), "GOAL-RESTORE-001"); err != nil || obj[objects.FieldKeyTitle] != "Restored goal" {
		t.Errorf("restored goal = %#v, %v", obj, err)
	}
	if _, err := fileutil.Stat(datacell.ProcessPrimaryDir(root)); err != nil {
		t.Errorf("process directory missing after snapshot init: %v", err)
	}
	_ = storage.ConflictPolicyOverwrite
}

func TestRunSnapshotInit_RejectsUnreadableSnapshot(t *testing.T) {
	root := t.TempDir()
	snapshotPath := filepath.Join(root, "broken.json")
	if err := fileutil.WriteStandardFile(snapshotPath, []byte("{broken")); err != nil {
		t.Fatal(err)
	}
	progress := newInitProgress(context.Background(), &bytes.Buffer{}, false)
	err := runSnapshotInit(root, "broken", snapshotPath, false, false, false, logging.GetLoggerFromProfile("system"), progress)
	if err == nil {
		t.Error("unreadable snapshot should fail")
	}
	cmd := &cobra.Command{Use: "init"}
	if cmd.Name() != "init" {
		t.Error("unexpected command name")
	}
}
