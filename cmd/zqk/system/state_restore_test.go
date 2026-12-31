package system

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStateRestoreStorageUnwrap(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	fileStorage := storage.UnwrapToFileObjectStorage(proj.FileStorage)
	if fileStorage == nil {
		t.Fatalf("UnwrapToFileObjectStorage returned nil for isolated temp project storage")
	}

	if fileStorage.GetProjectRoot() != proj.Root {
		t.Errorf("expected project root %s, got %s", proj.Root, fileStorage.GetProjectRoot())
	}
}

func setupRestoreTest(t *testing.T) string {
	t.Helper()
	t.Parallel()
	tmpDir := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tmpDir, nil)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProcessDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755))
	return tmpDir
}

func executeRestoreCmd(projectRoot string, args ...string) (string, error) {
	cmd := NewStateRestoreCmd()
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	if args == nil {
		// A nil argument slice makes Cobra fall back to os.Args, which contains
		// the test runner flags when the command runs inside a test binary.
		args = []string{}
	}
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func createTestRestoreCSnap(t *testing.T, dir, filename string, objs []map[string]any) string {
	t.Helper()
	logger := logging.GetLoggerFromProfile("debug")
	now := time.Now().UTC()
	cs, err := storage.CreateCompressedSnapshot(objs, now, logger)
	require.NoError(t, err)
	if key, keyErr := authcred.EnsureCredentialSigningKey(); keyErr == nil {
		require.NoError(t, storage.SignCompressedSnapshot(cs, key))
	}

	snapshotPath := filepath.Join(dir, filename)
	require.NoError(t, storage.WriteCompressedSnapshot(cs, snapshotPath))
	return snapshotPath
}

func TestNewStateRestoreCmd_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	cmd := NewStateRestoreCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "state-restore", cmd.Use)
	assert.NotNil(t, cmd.RunE)
	assert.NotNil(t, cmd.Flags().Lookup("input"))
	assert.NotNil(t, cmd.Flags().Lookup("prune"))
	assert.NotNil(t, cmd.Flags().Lookup("confirm-prune"))
}

func TestStateRestore_NegativeAdversarialBoundary_MissingInput(t *testing.T) {
	tmpDir := setupRestoreTest(t)

	_, err := executeRestoreCmd(tmpDir, "--input", filepath.Join(tmpDir, "missing_snapshot.csnap"))
	require.Error(t, err)
}

func TestStateRestore_OperationalDynamicProof_RestoreSnapshot(t *testing.T) {
	tmpDir := setupRestoreTest(t)

	objs := []map[string]any{
		{
			"id":          "GOAL-RESTORE-1",
			"kind":        "goal",
			"title":       "Restored Goal",
			"status":      "open",
			"description": "A goal restored from compressed snapshot",
		},
	}

	snapshotPath := createTestRestoreCSnap(t, tmpDir, "restore_test.csnap", objs)

	output, err := executeRestoreCmd(tmpDir, "--input", snapshotPath)
	require.NoError(t, err)

	assert.Contains(t, output, "Restore complete")
	assert.Contains(t, output, "1 objects written")
}

func TestStateRestore_NegativeAdversarialBoundary_PruneWithoutConfirmPrune(t *testing.T) {
	tmpDir := setupRestoreTest(t)

	objs := []map[string]any{
		{"id": "GOAL-RESTORE-2", "kind": "goal", "title": "Goal 2"},
	}

	snapshotPath := createTestRestoreCSnap(t, tmpDir, "restore_prune_test.csnap", objs)

	_, err := executeRestoreCmd(tmpDir, "--input", snapshotPath, "--prune")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--prune requires --confirm-prune")
}

func TestStateRestore_OperationalDynamicProof_PruneWithConfirmPrune(t *testing.T) {
	tmpDir := setupRestoreTest(t)

	orphanDir := filepath.Join(tmpDir, paths.ProcessDir, "custom")
	require.NoError(t, fileutil.MkdirAll(orphanDir, paths.DirPerm755))
	orphanFile := filepath.Join(orphanDir, "orphan.yaml")
	require.NoError(t, fileutil.WriteFile(orphanFile, []byte("title: orphan"), paths.FilePerm644))

	objs := []map[string]any{
		{"id": "GOAL-RESTORE-3", "kind": "goal", "title": "Goal 3"},
	}

	snapshotPath := createTestRestoreCSnap(t, tmpDir, "restore_prune_confirm_test.csnap", objs)

	output, err := executeRestoreCmd(tmpDir, "--input", snapshotPath, "--prune", "--confirm-prune")
	require.NoError(t, err)

	assert.Contains(t, output, "Restore complete")
	assert.False(t, fileutil.Exists(orphanFile))
}

func TestStateRestore_ProcessExpandedSnapshotParallel_WorkerPanicReturnsError(t *testing.T) {
	t.Parallel()

	expanded := []map[string]any{
		{"id": "GOAL-PANIC-1", "kind": "goal", "title": "Panic Object"},
	}

	stats, err := processExpandedSnapshotParallel(
		context.Background(),
		expanded,
		expandedObjectProcessorConfig{
			NumWorkers:   4,
			RoutineLabel: "state_restore_panic_test",
			Timeout:      5 * time.Second,
		},
		func(_, _ string, _ map[string]any) error {
			panic("simulated worker panic")
		},
	)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "simulated worker panic")
	assert.Equal(t, 0, stats.Written)
}

func TestStateRestore_SignatureVerificationAndSafeConflictDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		ForceRemoveRootOnCleanup: true,
		SeedSchemaPlane:          true,
	})
	logger := logging.GetLoggerFromProfile("debug")

	// 1. Unsigned snapshot must fail closed by default.
	unsignedCS, err := storage.CreateCompressedSnapshot([]map[string]any{
		{"id": "GOAL-UNSIGNED-1", "kind": "goal", "title": "Unsigned Goal"},
	}, time.Now().UTC(), logger)
	require.NoError(t, err)
	unsignedPath := filepath.Join(proj.Root, "unsigned.csnap")
	require.NoError(t, storage.WriteCompressedSnapshot(unsignedCS, unsignedPath))

	_, err = executeRestoreCmd(proj.Root, "--input", unsignedPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsigned")

	// 2. --allow-unsigned overrides signature check.
	outAllow, err := executeRestoreCmd(proj.Root, "--input", unsignedPath, "--allow-unsigned")
	require.NoError(t, err)
	assert.Contains(t, outAllow, "Restore complete")

	// 3. Tampered signature must fail closed.
	tamperedCS, err := storage.CreateCompressedSnapshot([]map[string]any{
		{"id": "GOAL-TAMPER-1", "kind": "goal", "title": "Tampered Goal"},
	}, time.Now().UTC(), logger)
	require.NoError(t, err)
	tamperedCS.Header.Signature = "hmac-sha256:0000000000000000000000000000000000000000000000000000000000000000"
	tamperedPath := filepath.Join(proj.Root, "tampered.csnap")
	require.NoError(t, storage.WriteCompressedSnapshot(tamperedCS, tamperedPath))

	_, err = executeRestoreCmd(proj.Root, "--input", tamperedPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "untrusted")

	// 4. Default --on-conflict must be "skip" (never silently overwrite existing objects).
	cmd := NewStateRestoreCmd()
	onConflictFlag := cmd.Flags().Lookup("on-conflict")
	require.NotNil(t, onConflictFlag)
	assert.Equal(t, string(storage.ConflictPolicySkip), onConflictFlag.DefValue)

	signedOverwriteAttempt := createTestRestoreCSnap(t, proj.Root, "conflict.csnap", []map[string]any{
		{"id": "GOAL-UNSIGNED-1", "kind": "goal", "title": "Silently Overwritten Title"},
	})
	outDefault, err := executeRestoreCmd(proj.Root, "--input", signedOverwriteAttempt)
	require.NoError(t, err)
	assert.Contains(t, outDefault, "0 objects written (0 created, 0 updated), 1 skipped")
}
