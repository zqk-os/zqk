// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestMCPRoleSymlink_MultiOSBinaryStoreResolution verifies that MCP role symlinks
// and resolveMCPServerCommand work cleanly across both macOS host (darwin-arm64)
// and Linux container (linux-amd64 / linux-arm64) ~/.zqk/<os>-<arch>/bin layouts.
func TestMCPRoleSymlink_MultiOSBinaryStoreResolution(t *testing.T) {
	t.Parallel()

	exeName := brand.ExecutableName()
	layouts := []string{"darwin-arm64", "linux-amd64", "linux-arm64"}

	for _, layout := range layouts {
		layout := layout
		t.Run(layout, func(t *testing.T) {
			t.Parallel()
			workspace := t.TempDir()
			projectRoot := filepath.Join(workspace, "repo")
			require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, paths.RepoBinDir), paths.DirPerm755))

			homeDir := filepath.Join(workspace, "home")
			archBinDir := filepath.Join(homeDir, paths.ProjectDataDir, layout, paths.RepoBinDir)
			require.NoError(t, fileutil.MkdirAll(archBinDir, paths.DirPerm755))

			targetBin := filepath.Join(archBinDir, exeName)
			require.NoError(t, fileutil.WriteFile(targetBin, []byte("#!/bin/sh\necho ok\n"), paths.FilePerm755))

			homeBinLink := filepath.Join(homeDir, paths.ProjectDataDir, paths.RepoBinDir)
			_, err := fileutil.EnsureSymlink(homeBinLink, archBinDir)
			require.NoError(t, err)

			// EnsureMCPRoleSymlink resolves ~/.zqk/bin/<exe> -> ~/.zqk/<os>-<arch>/bin/<exe>
			roleLink, err := EnsureMCPRoleSymlink(projectRoot, MCPRoleDaemon, filepath.Join(homeBinLink, exeName))
			require.NoError(t, err)

			resolvedRole, err := filepath.EvalSymlinks(roleLink)
			require.NoError(t, err)
			wantTarget, err := filepath.EvalSymlinks(targetBin)
			require.NoError(t, err)
			assert.Equal(t, wantTarget, resolvedRole)

			// resolveMCPServerCommand preserves the resolved OS/arch-scoped binary path
			// when it is outside projectRoot and not shadowed on PATH.
			gotCmd := resolveMCPServerCommand(filepath.Join(homeBinLink, exeName), projectRoot)
			assert.Equal(t, wantTarget, gotCmd)
		})
	}
}

// TestPortableMCPServeCommand_SkipsForeignHostBinaryInSharedRepo simulates a
// macOS host repo bind-mounted into a Linux container: $ROOT/bin/zqk is a
// non-runnable foreign binary, while the container's ~/.zqk/bin/zqk (symlinked
// to ~/.zqk/linux-amd64/bin/zqk) is on PATH. portableMCPServeCommand must skip
// the foreign binary and execute the container binary with ZQK_PROJECT_ROOT set.
func TestPortableMCPServeCommand_SkipsForeignHostBinaryInSharedRepo(t *testing.T) {
	t.Parallel()

	exeName := brand.ExecutableName()
	workspace := t.TempDir()
	sharedRepo := filepath.Join(workspace, "shared-repo")
	repoBinDir := filepath.Join(sharedRepo, paths.RepoBinDir)
	require.NoError(t, fileutil.MkdirAll(repoBinDir, paths.DirPerm755))

	// Simulate foreign macOS binary at $ROOT/bin/zqk that fails `--version`.
	foreignRepoBin := filepath.Join(repoBinDir, exeName)
	require.NoError(t, fileutil.WriteFile(foreignRepoBin, []byte("#!/bin/sh\nexit 126\n"), paths.FilePerm755))

	// Simulate container ~/.zqk/linux-amd64/bin/zqk + ~/.zqk/bin symlink on PATH.
	containerHome := filepath.Join(workspace, "container-home")
	containerArchBinDir := filepath.Join(containerHome, paths.ProjectDataDir, "linux-amd64", paths.RepoBinDir)
	require.NoError(t, fileutil.MkdirAll(containerArchBinDir, paths.DirPerm755))
	containerBin := filepath.Join(containerArchBinDir, exeName)
	markerScript := "#!/bin/sh\nprintf 'container-ok:%s\\n' \"$ZQK_PROJECT_ROOT\"\n"
	require.NoError(t, fileutil.WriteFile(containerBin, []byte(markerScript), paths.FilePerm755))

	containerBinLink := filepath.Join(containerHome, paths.ProjectDataDir, paths.RepoBinDir)
	_, err := fileutil.EnsureSymlink(containerBinLink, containerArchBinDir)
	require.NoError(t, err)

	shellCmd, shellArgs := portableMCPServeCommand(exeName)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	cmd := testkit.ManagedCommand(t, ctx, shellCmd, shellArgs...)
	cmd.Dir = sharedRepo
	cmd.Env = []string{
		"PATH=" + containerBinLink + ":/usr/bin:/bin",
		"CLAUDE_PROJECT_DIR=" + sharedRepo,
		"HOME=" + containerHome,
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "output: %s", string(out))
	assert.Equal(t, "container-ok:"+sharedRepo, strings.TrimSpace(string(out)))

	// Verify PATH did not accidentally execute the foreign binary.
	_, statErr := os.Stat(foreignRepoBin)
	require.NoError(t, statErr)
}
