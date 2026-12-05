// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package mcp

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestVerifyServerProjectRootScope(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	otherRoot := t.TempDir()
	mcpJSONPath := filepath.Join(root, ".mcp.json")
	cursorJSONPath := filepath.Join(root, ".cursor", "mcp.json")
	projectRootEnv := zqkenv.ProjectRoot().Name()
	portableCmd, portableArgs := portableMCPServeCommand(brand.ExecutableName())

	t.Run("portable_sh_c_launcher_in_project_mcp_json_passes", func(t *testing.T) {
		res := VerifyServerProjectRootScope(
			mcpJSONPath,
			root,
			portableCmd,
			portableArgs,
			map[string]string{zqkenv.Managed().Name(): "1"},
			"",
			true,
		)
		assert.True(t, res.OK)
		assert.True(t, res.Portable)
		assert.Contains(t, res.Detail, "portable")
	})

	t.Run("portable_sh_c_launcher_rejected_in_non_portable_config_without_env", func(t *testing.T) {
		res := VerifyServerProjectRootScope(
			cursorJSONPath,
			root,
			portableCmd,
			portableArgs,
			map[string]string{zqkenv.Managed().Name(): "1"},
			"",
			false,
		)
		assert.False(t, res.OK)
		assert.False(t, res.Portable)
		assert.Contains(t, res.Detail, projectRootEnv)
	})

	t.Run("sh_c_launcher_without_project_root_export_fails", func(t *testing.T) {
		res := VerifyServerProjectRootScope(
			mcpJSONPath,
			root,
			"sh",
			[]string{"-c", "git rev-parse --git-common-dir >/dev/null; exec zqk mcp serve"},
			nil,
			"",
			true,
		)
		assert.False(t, res.OK)
		assert.False(t, res.Portable)
		assert.Contains(t, res.Detail, projectRootEnv)
	})

	t.Run("non_scoped_direct_command_fails", func(t *testing.T) {
		res := VerifyServerProjectRootScope(
			mcpJSONPath,
			root,
			brand.ExecutableName(),
			[]string{"mcp", "serve"},
			nil,
			"",
			true,
		)
		assert.False(t, res.OK)
		assert.Contains(t, res.Detail, projectRootEnv)
	})

	t.Run("explicit_matching_env_pin_passes", func(t *testing.T) {
		res := VerifyServerProjectRootScope(
			mcpJSONPath,
			root,
			brand.ExecutableName(),
			[]string{"mcp", "serve"},
			map[string]string{projectRootEnv: root},
			"",
			false,
		)
		assert.True(t, res.OK)
		assert.False(t, res.Portable)
		assert.Equal(t, root, res.Pin)
	})

	t.Run("explicit_foreign_env_pin_fails", func(t *testing.T) {
		res := VerifyServerProjectRootScope(
			mcpJSONPath,
			root,
			brand.ExecutableName(),
			[]string{"mcp", "serve"},
			map[string]string{projectRootEnv: otherRoot},
			"",
			true,
		)
		assert.False(t, res.OK)
		assert.Equal(t, otherRoot, res.Pin)
		assert.Contains(t, res.Detail, "does not match project root")
	})

	t.Run("cwd_fallback_honored_only_when_allowed", func(t *testing.T) {
		resAllowed := VerifyServerProjectRootScope(
			mcpJSONPath,
			root,
			brand.ExecutableName(),
			[]string{"mcp", "serve"},
			nil,
			root,
			true,
		)
		assert.True(t, resAllowed.OK)

		resDisallowed := VerifyServerProjectRootScope(
			mcpJSONPath,
			root,
			brand.ExecutableName(),
			[]string{"mcp", "serve"},
			nil,
			root,
			false,
		)
		assert.False(t, resDisallowed.OK)
	})
}
