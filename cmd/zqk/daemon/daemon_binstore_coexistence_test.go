// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package daemon

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestDaemonStatusStrict_MultiOSBinaryStoreCoexistence verifies `daemon status --strict`
// behavior across simulated macOS host (darwin-arm64) and Linux container
// (linux-amd64 / linux-arm64) ~/.zqk/<os>-<arch>/bin/zqk binary stores sharing
// the same project directory.
func TestDaemonStatusStrict_MultiOSBinaryStoreCoexistence(t *testing.T) {
	current := overseer.CurrentBinaryFingerprint()

	for _, layout := range []string{"darwin-arm64", "linux-amd64", "linux-arm64"} {
		layout := layout
		t.Run("matching_"+layout+"_binary_passes_strict", func(t *testing.T) {
			projectRoot := setupTestProject(t)
			homeDir := t.TempDir()
			archBinDir := filepath.Join(homeDir, paths.ProjectDataDir, layout, paths.RepoBinDir)
			require.NoError(t, fileutil.MkdirAll(archBinDir, paths.DirPerm755))

			archBin := filepath.Join(archBinDir, "zqk")
			require.NoError(t, fileutil.WriteFile(archBin, []byte("binary-"+layout), paths.FilePerm755))

			homeBinLink := filepath.Join(homeDir, paths.ProjectDataDir, paths.RepoBinDir)
			_, err := fileutil.EnsureSymlink(homeBinLink, archBinDir)
			require.NoError(t, err)

			resolvedBin, err := filepath.EvalSymlinks(filepath.Join(homeBinLink, "zqk"))
			require.NoError(t, err)

			setupMockIPCServerWithHandler(t, projectRoot, func(_ overseer.IPCRequest) overseer.IPCResponse {
				return overseer.IPCResponse{
					Success: true,
					Daemons: []overseer.DaemonStatus{
						{
							Name:          "scheduler",
							DesiredState:  overseer.DesiredStateEnabled,
							ActualState:   overseer.ActualStateRunning,
							Supervised:    true,
							PID:           4242,
							BinaryPath:    resolvedBin,
							BinaryVersion: current.Version,
							BinaryMtime:   current.Mtime,
							BinarySHA256:  current.SHA256,
						},
					},
				}
			})

			out, err := executeDaemonCmd(t, projectRoot, "status", "--strict", "--format", "json")
			require.NoError(t, err)
			assert.Contains(t, out, `"overseer_running": true`)
			assert.Contains(t, out, resolvedBin)
		})
	}

	t.Run("mismatched_host_vs_container_binary_fails_strict", func(t *testing.T) {
		projectRoot := setupTestProject(t)
		containerHome := t.TempDir()
		containerBin := filepath.Join(containerHome, paths.ProjectDataDir, "linux-amd64", paths.RepoBinDir, "zqk")
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(containerBin), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(containerBin, []byte("elf-linux-amd64"), paths.FilePerm755))

		setupMockIPCServerWithHandler(t, projectRoot, func(_ overseer.IPCRequest) overseer.IPCResponse {
			return overseer.IPCResponse{
				Success: true,
				Daemons: []overseer.DaemonStatus{
					{
						Name:          "scheduler",
						DesiredState:  overseer.DesiredStateEnabled,
						ActualState:   overseer.ActualStateRunning,
						Supervised:    true,
						PID:           5151,
						BinaryPath:    containerBin,
						BinaryVersion: "v0.0.0-foreign-os",
						BinarySHA256:  "1111111111111111111111111111111111111111111111111111111111111111",
					},
				},
			}
		})

		out, err := executeDaemonCmd(t, projectRoot, "status", "--strict", "--format", "json")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `daemon "scheduler" is running on a stale binary`)
		assert.Contains(t, out, `"stale_binary": true`)
	})
}
