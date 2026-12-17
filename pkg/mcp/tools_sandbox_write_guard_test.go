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
		".zqk/seating/credentials/seat.key",
		".ZQK/Seating/credentials/seat.key",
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

func TestMCPGuard_FSEC007_CredentialReadsDenied(t *testing.T) {
	t.Parallel()

	projRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, ".zqk", "keystore"), paths.DirPerm700))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, ".zqk", "seating", "credentials"), paths.DirPerm700))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, ".zqk", "process"), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, "pkg", "demo"), paths.DirPerm755))

	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, ".zqk", "credentials"), []byte("session-secret")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, ".zqk", "keystore", "cred_signing.key"), []byte("signing-secret")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, ".zqk", "seating", "credentials", "seat.key"), []byte("seat-secret")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, ".zqk", "process", "goals.yaml"), []byte("id: GOAL-1\n")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(projRoot, "pkg", "demo", "code.go"), []byte("package demo\n")))

	// Symlinks pointing to sensitive credential files/dirs inside project root.
	require.NoError(t, fileutil.Symlink(filepath.Join(".zqk", "keystore", "cred_signing.key"), filepath.Join(projRoot, "key_link")))
	require.NoError(t, fileutil.Symlink(filepath.Join(".zqk", "seating"), filepath.Join(projRoot, "seat_dir")))
	require.NoError(t, fileutil.Symlink(filepath.Join(".zqk", "seating", "missing.key"), filepath.Join(projRoot, "dangling_cred")))

	srv := NewServer()
	srv.SetProjectRoot(projRoot)
	ctx := context.Background()

	deniedReadPaths := []string{
		".zqk/credentials",
		".ZQK/CREDENTIALS",
		"./.zqk/credentials",
		".zqk/keystore/cred_signing.key",
		".zqk/Keystore/cred_signing.key",
		".zqk/seating/credentials/seat.key",
		".zqk/Seating/credentials/seat.key",
		"pkg/../.zqk/keystore/cred_signing.key",
		filepath.Join(projRoot, ".zqk", "credentials"),
		"key_link",
		"seat_dir/credentials/seat.key",
		"dangling_cred",
	}

	for _, rel := range deniedReadPaths {
		t.Run("read_file_"+rel, func(t *testing.T) {
			_, err := srv.handleAgentReadFileTool(ctx, map[string]any{objects.FieldKeyPath: rel})
			require.Errorf(t, err, "expected read_file on %q to be denied", rel)
			assert.Contains(t, err.Error(), "access denied")
		})

		t.Run("read_code_"+rel, func(t *testing.T) {
			_, err := srv.handleAgentReadCodeTool(ctx, map[string]any{objects.FieldKeyPath: rel})
			require.Errorf(t, err, "expected read_code on %q to be denied", rel)
			assert.Contains(t, err.Error(), "access denied")
		})
	}

	// Positive controls: legitimate workspace and non-secret .zqk/process reads still work.
	res, err := srv.handleAgentReadFileTool(ctx, map[string]any{objects.FieldKeyPath: ".zqk/process/goals.yaml"})
	require.NoError(t, err)
	assert.Contains(t, res, "GOAL-1")

	codeRes, err := srv.handleAgentReadCodeTool(ctx, map[string]any{objects.FieldKeyPath: "pkg/demo/code.go"})
	require.NoError(t, err)
	assert.Contains(t, codeRes, "package demo")

	// Bash sandbox command paths must also block reading sensitive credential files/dirs.
	deniedBashCmds := []string{
		"cat .zqk/credentials",
		"cat .ZQK/Credentials",
		"head -n 1 .zqk/keystore/cred_signing.key",
		"rg secret .zqk/seating",
		"grep -r secret .zqk/seating/credentials",
		"grep --file=.zqk/credentials secret pkg/demo/code.go",
		"grep -f.zqk/credentials secret pkg/demo/code.go",
		"cat pkg/../.zqk/keystore/cred_signing.key",
		"cat key_link",
		"cat seat_dir/credentials/seat.key",
		"cat dangling_cred",
	}
	for _, cmd := range deniedBashCmds {
		t.Run("bash_"+cmd, func(t *testing.T) {
			_, err := srv.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: cmd})
			require.Errorf(t, err, "expected execute_bash %q to be denied", cmd)
			assert.Contains(t, err.Error(), "access denied")
		})
	}

	t.Run("bash_dir_seating_denied", func(t *testing.T) {
		_, err := srv.handleAgentExecuteBashTool(ctx, map[string]any{
			objects.FieldKeyCommand: "ls",
			"dir":                   ".zqk/seating",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "access denied")
	})

	// Positive control: legitimate bash read commands still succeed.
	bashRes, err := srv.handleAgentExecuteBashTool(ctx, map[string]any{objects.FieldKeyCommand: "cat pkg/demo/code.go"})
	require.NoError(t, err)
	assert.Contains(t, bashRes, "package demo")
}
