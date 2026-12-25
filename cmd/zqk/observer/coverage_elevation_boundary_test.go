package observer

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	observerpkg "github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func prepareIsolatedObserverProject(t *testing.T) testkit.IsolatedTempProject {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	return proj
}

func TestObserverExtract_EmptyDirFlagDefaultsToCurrentDir(t *testing.T) {
	proj := prepareIsolatedObserverProject(t)

	sampleCode := "package sample\ntype DefaultDirEntity struct{}\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(proj.Root, "entity.go"), []byte(sampleCode), paths.FilePerm644))

	t.Chdir(proj.Root)
	out, err := executeObserverCmd(NewObserverCmd(), []string{"extract", "--dir", "", "--format", "json"})
	require.NoError(t, err)
	assert.Contains(t, out, "DefaultDirEntity")
}

func TestObserverPopulate_CanceledContextAndEmptyDirFlag(t *testing.T) {
	proj := prepareIsolatedObserverProject(t)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := executeObserverCmdWithCtx(canceledCtx, NewObserverCmd(), []string{"populate", "--dir", proj.Root})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)

	t.Setenv("ZQK_GRAPH_ENABLED", "true")
	t.Setenv("ZQK_MOCK_GRAPH", "true")
	t.Setenv("GRAPH_ENABLED", "true")

	sampleCode := "package sample\ntype EmptyDirRecord struct{}\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(proj.Root, "empty_dir.go"), []byte(sampleCode), paths.FilePerm644))

	t.Chdir(proj.Root)
	out, err := executeObserverCmd(NewObserverCmd(), []string{"populate", "--dir", "", "--extract-id", "empty-dir-1", "--format", "json"})
	require.NoError(t, err)
	assert.Contains(t, out, "NodesCreated")
}

func TestObserverInterpret_ContextRootAndFlagBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// Canceled context fails fast before project root resolution.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := executeObserverCmdWithCtx(canceledCtx, NewObserverCmd(), []string{"interpret"})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)

	// Unresolvable project root returns ResolveCommandProjectRoot error.
	emptyDir := t.TempDir()
	t.Chdir(emptyDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv("ZQK_TEST_ROOT", "")
	unrootedCmd := newInterpretCmd()
	unrootedCmd.SetContext(context.Background())
	cli.SetContext(unrootedCmd, cli.ContextForProjectRoot(""))
	err = runInterpretCmd(unrootedCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	// Whitespace-only project root fails ErrorOnBlank guard.
	blankCmd := newInterpretCmd()
	blankCmd.SetContext(context.Background())
	cli.SetContext(blankCmd, cli.ContextForProjectRoot("   "))
	err = runInterpretCmd(blankCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root is required")

	// Bare command missing registered flags hits FlagBag error branch.
	bareCmd := &cobra.Command{Use: "interpret"}
	bareCmd.SetContext(context.Background())
	cli.SetContext(bareCmd, cli.ContextForProjectRoot(emptyDir))
	err = runInterpretCmd(bareCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "flag")
}

func TestObserverInterpret_PromoteAcceptAndStreamErrorBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)

	// Blank whitespace --promote triggers PromotePatternToPolicy error.
	_, err := executeObserverCmd(NewObserverCmd(), []string{"interpret", "--promote", "   ", "--format", "json"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "patternID cannot be blank")

	// Unknown pattern --accept triggers MarkRecommendationAccepted error.
	_, err = executeObserverCmd(NewObserverCmd(), []string{"interpret", "--accept", "unknown-nonexistent-pattern", "--format", "json"})
	require.Error(t, err)

	// Directory at the events file path forces InterpretStream read error.
	eventsPath := observerpkg.StreamObserverEventsPath(root)
	require.NoError(t, fileutil.MkdirAll(eventsPath, paths.DirPerm755))
	_, err = executeObserverCmd(NewObserverCmd(), []string{"interpret", "--max-events", "5", "--format", "json"})
	require.Error(t, err)
}
