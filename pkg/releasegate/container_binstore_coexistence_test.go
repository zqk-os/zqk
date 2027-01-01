// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package releasegate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestContainerDockerfiles_OSScopedBinaryStore verifies that Dockerfile.community
// and Dockerfile.standalone bake Linux binaries into OS/arch-scoped stores
// (~/.zqk/linux-<arch>/bin/zqk) with ~/.zqk/bin and /usr/local/bin/zqk symlinks,
// while preserving non-root USER 10001:10001 execution.
func TestContainerDockerfiles_OSScopedBinaryStore(t *testing.T) {
	t.Parallel()
	root := findModuleRoot(t)

	for _, name := range []string{"Dockerfile.community", "Dockerfile.standalone"} {
		name := name
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, err := fileutil.ReadFile(filepath.Join(root, name))
			require.NoError(t, err)
			content := string(raw)

			assert.Contains(t, content, "ARG TARGETARCH")
			assert.Contains(t, content, "/home/zqk/.zqk/linux-${ARCH}/bin")
			assert.Contains(t, content, "/root/.zqk/linux-${ARCH}/bin")
			assert.Contains(t, content, "ln -sfn \"/home/zqk/.zqk/linux-${ARCH}/bin\" /home/zqk/.zqk/bin")
			assert.Contains(t, content, "ln -sfn \"/root/.zqk/linux-${ARCH}/bin\" /root/.zqk/bin")
			assert.Contains(t, content, "ln -sfn /home/zqk/.zqk/bin/zqk /usr/local/bin/zqk")
			assert.Contains(t, content, `ENV PATH="/home/zqk/.zqk/bin:${PATH}"`)
			assert.Contains(t, content, "USER 10001:10001")
		})
	}
}

// TestMultiOSBinaryStore_SharedRepoCoexistence simulates a macOS host (darwin-arm64)
// and Linux containers (linux-amd64 / linux-arm64) sharing a mounted repository
// directory where ./bin/zqk points to the host's ~/.zqk/bin/zqk, verifying that
// each environment's OS/arch-scoped binary store remains isolated and non-colliding.
func TestMultiOSBinaryStore_SharedRepoCoexistence(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	repoDir := filepath.Join(workspace, "shared-repo")
	repoBinDir := filepath.Join(repoDir, paths.RepoBinDir)
	require.NoError(t, fileutil.MkdirAll(repoBinDir, paths.DirPerm755))

	// Simulated macOS host store (~/.zqk/darwin-arm64/bin/zqk)
	hostHome := filepath.Join(workspace, "macos-home")
	hostArchBinDir := filepath.Join(hostHome, paths.ProjectDataDir, "darwin-arm64", paths.RepoBinDir)
	require.NoError(t, fileutil.MkdirAll(hostArchBinDir, paths.DirPerm755))
	hostBin := filepath.Join(hostArchBinDir, "zqk")
	hostPayload := []byte("macho-darwin-arm64-binary")
	require.NoError(t, fileutil.WriteFile(hostBin, hostPayload, paths.FilePerm755))
	_, err := fileutil.EnsureSymlink(filepath.Join(hostHome, paths.ProjectDataDir, paths.RepoBinDir), hostArchBinDir)
	require.NoError(t, err)

	// Shared repo ./bin/zqk -> hostHome/.zqk/bin/zqk
	repoBinLink := filepath.Join(repoBinDir, "zqk")
	_, err = fileutil.EnsureSymlink(repoBinLink, filepath.Join(hostHome, paths.ProjectDataDir, paths.RepoBinDir, "zqk"))
	require.NoError(t, err)

	for _, arch := range []string{"amd64", "arm64"} {
		arch := arch
		t.Run("linux_"+arch, func(t *testing.T) {
			t.Parallel()
			containerHome := filepath.Join(workspace, "container-home-"+arch)
			containerArchBinDir := filepath.Join(containerHome, paths.ProjectDataDir, "linux-"+arch, paths.RepoBinDir)
			require.NoError(t, fileutil.MkdirAll(containerArchBinDir, paths.DirPerm755))

			containerBin := filepath.Join(containerArchBinDir, "zqk")
			containerPayload := []byte("elf-linux-" + arch + "-binary")
			require.NoError(t, fileutil.WriteFile(containerBin, containerPayload, paths.FilePerm755))

			containerBinLink := filepath.Join(containerHome, paths.ProjectDataDir, paths.RepoBinDir)
			_, linkErr := fileutil.EnsureSymlink(containerBinLink, containerArchBinDir)
			require.NoError(t, linkErr)

			// Container's ~/.zqk/bin/zqk resolves to its own linux-<arch> binary,
			// completely unaffected by the mounted repo's ./bin/zqk -> darwin-arm64 symlink.
			resolvedContainer, evalErr := filepath.EvalSymlinks(filepath.Join(containerBinLink, "zqk"))
			require.NoError(t, evalErr)
			wantContainer, evalWantErr := filepath.EvalSymlinks(containerBin)
			require.NoError(t, evalWantErr)
			assert.Equal(t, wantContainer, resolvedContainer)
			assert.True(t, strings.Contains(resolvedContainer, filepath.Join("linux-"+arch, "bin", "zqk")))

			// Host's shared repo ./bin/zqk still resolves to darwin-arm64 binary.
			resolvedHost, hostEvalErr := filepath.EvalSymlinks(repoBinLink)
			require.NoError(t, hostEvalErr)
			wantHost, hostWantErr := filepath.EvalSymlinks(hostBin)
			require.NoError(t, hostWantErr)
			assert.Equal(t, wantHost, resolvedHost)
			assert.NotEqual(t, resolvedHost, resolvedContainer)

			gotHostBytes, readHostErr := fileutil.ReadFile(resolvedHost)
			require.NoError(t, readHostErr)
			assert.Equal(t, hostPayload, gotHostBytes)

			gotContainerBytes, readContainerErr := fileutil.ReadFile(resolvedContainer)
			require.NoError(t, readContainerErr)
			assert.Equal(t, containerPayload, gotContainerBytes)
		})
	}
}
