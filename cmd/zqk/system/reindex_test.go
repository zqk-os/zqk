package system

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func executeReindexCmd(projectRoot string, args ...string) (string, error) {
	cmd := NewReindexCmd()
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	cmd.SetContext(ctx)
	if projectRoot != "" {
		cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	}
	if args == nil {
		args = []string{}
	}
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestNewReindexCmd_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	cmd := NewReindexCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "reindex", cmd.Use)
	assert.True(t, cli.SessionOptional(cmd), "reindex must be session-optional so it can recover missing .account.index")
	assert.NotNil(t, cmd.Flags().Lookup("kind"))
	assert.NotNil(t, cmd.Flags().Lookup("dry-run"))
}

func newReindexTempProject(t *testing.T) (tmpDir, backlogDir string) {
	t.Helper()
	tmpDir = t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tmpDir, nil)
	backlogDir = filepath.Join(tmpDir, paths.ProcessBacklogDir)
	require.NoError(t, fileutil.MkdirAll(backlogDir, paths.DirPerm755))
	return tmpDir, backlogDir
}

func TestReindexCmd_OperationalDynamicProof_RebuildsWithoutInit(t *testing.T) {
	t.Parallel()

	tmpDir, backlogDir := newReindexTempProject(t)
	goalsDir := filepath.Join(tmpDir, paths.ProcessDir, "goals")
	require.NoError(t, fileutil.MkdirAll(goalsDir, paths.DirPerm755))

	writeObj := func(dir, id, kind string) string {
		content := []byte(fmt.Sprintf("id: %s\nkind: %s\ntitle: %s\n", id, kind, id))
		sum := sha256.Sum256(content)
		h := hex.EncodeToString(sum[:])
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, h+".yaml"), content, paths.FilePerm644))
		return h
	}

	bliHash := writeObj(backlogDir, "BLI-REINDEX-1", "backlog_item")
	goalHash := writeObj(goalsDir, "GOAL-REINDEX-1", "goal")

	// Dry-run must not write .index or .hashes.
	outDry, err := executeReindexCmd(tmpDir, "--dry-run")
	require.NoError(t, err)
	assert.Contains(t, outDry, "DRY RUN:")
	_, statErr := fileutil.Stat(filepath.Join(backlogDir, ".backlog_item.index"))
	assert.True(t, fileutil.IsNotExist(statErr))

	// Single-kind reindex builds only backlog_item .index/.hashes.
	outSingle, err := executeReindexCmd(tmpDir, "--kind", "backlog_item")
	require.NoError(t, err)
	assert.Contains(t, outSingle, "Reindexed 1 kind(s)")
	_, statErr = fileutil.Stat(filepath.Join(backlogDir, ".backlog_item.index"))
	assert.NoError(t, statErr)
	_, statErr = fileutil.Stat(filepath.Join(backlogDir, ".backlog_item.hashes"))
	assert.NoError(t, statErr)
	_, statErr = fileutil.Stat(filepath.Join(goalsDir, ".goal.index"))
	assert.True(t, fileutil.IsNotExist(statErr))

	// Full reindex builds all kinds and touches nothing else (no starter objects seeded).
	outAll, err := executeReindexCmd(tmpDir)
	require.NoError(t, err)
	assert.Contains(t, outAll, "Reindexed 2 kind(s)")

	// Confirm no starter priority_plans or policies were seeded.
	_, starterErr := fileutil.Stat(filepath.Join(tmpDir, paths.ProcessDir, "priority_plans"))
	assert.True(t, fileutil.IsNotExist(starterErr), "reindex must not seed starter objects")

	store, err := storage.GetFileObjectStorageForTest(tmpDir)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, tmpDir, store)
	gotBLIPath, err := store.GetObjectFilePath("BLI-REINDEX-1", "backlog_item")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(backlogDir, bliHash+".yaml"), gotBLIPath)

	gotGoalPath, err := store.GetObjectFilePath("GOAL-REINDEX-1", "goal")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(goalsDir, goalHash+".yaml"), gotGoalPath)
}

func TestReindexCmd_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	// Missing .zqk/process directory.
	emptyRoot := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, emptyRoot, nil)
	_, err := executeReindexCmd(emptyRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "process directory")

	// Unknown kind.
	tmpDir, backlogDir := newReindexTempProject(t)
	_, errUnknown := executeReindexCmd(tmpDir, "--kind", "nonexistent_kind_xyz")
	require.Error(t, errUnknown)
	assert.Contains(t, errUnknown.Error(), "unknown object kind")

	// Corrupt CAS YAML.
	corruptFile := filepath.Join(backlogDir, strings.Repeat("c", 64)+".yaml")
	require.NoError(t, fileutil.WriteFile(corruptFile, []byte("id: [broken\n"), paths.FilePerm644))
	_, errCorrupt := executeReindexCmd(tmpDir, "--kind", "backlog_item")
	require.Error(t, errCorrupt)
	assert.Contains(t, errCorrupt.Error(), "corrupt CAS YAML")
}
