package mcp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMCPWriteGuard_DanglingSymlinkEscapeBlocked(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	projRoot := filepath.Join(parent, "proj")
	outsideDir := filepath.Join(parent, "outside")
	require.NoError(t, fileutil.MkdirAll(projRoot, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(outsideDir, paths.DirPerm755))

	// Issue #1842 repro 1: dangling symlink pointing to not-yet-existing file outside root.
	danglingFile := filepath.Join(projRoot, "dl2")
	require.NoError(t, fileutil.Symlink(filepath.Join("..", "outside", "d.txt"), danglingFile))

	// Dangling directory symlink pointing outside root.
	danglingDir := filepath.Join(projRoot, "ddir")
	require.NoError(t, fileutil.Symlink(filepath.Join("..", "outside", "newdir"), danglingDir))

	srv := NewServer()
	srv.SetProjectRoot(projRoot)

	// Both zqk_write_file and zqk_write_code must refuse dangling file symlink escape.
	_, err := srv.handleAgentWriteFileTool(context.Background(), map[string]any{
		objects.FieldKeyPath:    "dl2",
		objects.FieldKeyContent: "X",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")

	_, err = srv.handleAgentWriteCodeTool(context.Background(), map[string]any{
		objects.FieldKeyPath:    "dl2",
		objects.FieldKeyContent: "X",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")

	// Verify outside file was never created.
	_, statErr := fileutil.Stat(filepath.Join(outsideDir, "d.txt"))
	assert.True(t, fileutil.IsNotExist(statErr), "dangling symlink target must not be created outside project root")

	// Dangling directory symlink must fail BEFORE EnsureDir creates anything outside root.
	_, err = srv.handleAgentWriteFileTool(context.Background(), map[string]any{
		objects.FieldKeyPath:    "ddir/nested/escape.txt",
		objects.FieldKeyContent: "X",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied")

	_, statErr = fileutil.Stat(filepath.Join(outsideDir, "newdir"))
	assert.True(t, fileutil.IsNotExist(statErr), "dangling directory symlink must not create directories outside root")
}

func TestMCPWriteGuard_ProcessDirCaseVariantAndSymlinkBlocked(t *testing.T) {
	t.Parallel()

	projRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, ".zqk", "process"), paths.DirPerm755))

	// Issue #1842 repro 2: symlink to .zqk/process.
	require.NoError(t, fileutil.Symlink(filepath.Join(".zqk", "process"), filepath.Join(projRoot, "lp")))

	srv := NewServer()
	srv.SetProjectRoot(projRoot)

	cases := []string{
		".ZQK/process/x.yaml",
		".Zqk/Process/x.yaml",
		".ZQK/SPECS/y.yaml",
		".ZQK/OBJECT_DRAFTS/z.yaml",
		"lp/y.yaml",
		"lp/sub/nested.yaml",
	}

	for _, rel := range cases {
		_, err := srv.handleAgentWriteFileTool(context.Background(), map[string]any{
			objects.FieldKeyPath:    rel,
			objects.FieldKeyContent: "tamper: true\n",
		})
		require.Errorf(t, err, "expected write to %q to be denied", rel)
		assert.Contains(t, err.Error(), "access denied")
	}
}

func TestMCPWriteGuard_CodeExecAndTamperPathsBlocked(t *testing.T) {
	t.Parallel()

	projRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, ".git", "hooks"), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, ".claude"), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, "bin"), paths.DirPerm755))
	// Symlink alias pointing to .git/config must also be blocked.
	require.NoError(t, fileutil.Symlink(filepath.Join(".git", "config"), filepath.Join(projRoot, "gc")))

	srv := NewServer()
	srv.SetProjectRoot(projRoot)

	// Issue #1843 repros: VCS config/hooks, host settings, product binaries, MCP & kernel specs.
	denied := []string{
		".git/config",
		".GIT/config",
		".git/hooks/pre-commit",
		".claude/settings.json",
		".CLAUDE/settings.local.json",
		".cursor/mcp.json",
		".mcp.json",
		".MCP.JSON",
		"bin/zqk",
		"bin/zqk-vet",
		"bin/zqk-sched",
		".zqk/cli/specs/cmd.yaml",
		".zqk/ides/cursor.json",
		".zqk/config/config.yaml",
		".zqk/credentials",
		".zqk/keystore/cred_signing.key",
		"gc",
	}

	for _, rel := range denied {
		_, err := srv.handleAgentWriteFileTool(context.Background(), map[string]any{
			objects.FieldKeyPath:    rel,
			objects.FieldKeyContent: "[core]\n\tfsmonitor = true\n",
		})
		require.Errorf(t, err, "expected zqk_write_file to protected path %q to be denied", rel)
		assert.Contains(t, err.Error(), "access denied")

		_, err = srv.handleAgentWriteCodeTool(context.Background(), map[string]any{
			objects.FieldKeyPath:    rel,
			objects.FieldKeyContent: "[core]\n\tfsmonitor = true\n",
		})
		require.Errorf(t, err, "expected zqk_write_code to protected path %q to be denied", rel)
		assert.Contains(t, err.Error(), "access denied")
	}

	// Positive control: ordinary workspace file writes still succeed cleanly.
	res, err := srv.handleAgentWriteFileTool(context.Background(), map[string]any{
		objects.FieldKeyPath:    "pkg/demo/hello.txt",
		objects.FieldKeyContent: "hello world\n",
	})
	require.NoError(t, err)
	assert.Contains(t, res, "Successfully wrote")

	got, err := fileutil.ReadFile(filepath.Join(projRoot, "pkg", "demo", "hello.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello world\n", string(got))
}

func TestMCPWriteGuard_SymlinkLoopBlocked(t *testing.T) {
	t.Parallel()

	projRoot := t.TempDir()
	require.NoError(t, fileutil.Symlink("loop_b", filepath.Join(projRoot, "loop_a")))
	require.NoError(t, fileutil.Symlink("loop_a", filepath.Join(projRoot, "loop_b")))

	srv := NewServer()
	srv.SetProjectRoot(projRoot)

	_, err := srv.handleAgentWriteFileTool(context.Background(), map[string]any{
		objects.FieldKeyPath:    "loop_a",
		objects.FieldKeyContent: "X",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many symlink hops")
}
