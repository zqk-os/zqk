// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package mcp

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	portableProjectMCPJSONFilename  = ".mcp.json"
	portableShellName               = "sh"
	portableShellAbsPath            = "/bin/sh"
	portableShellFlag               = "-c"
	portableLauncherMCPServeMarker  = "mcp serve"
	portableLauncherGitCommonMarker = "rev-parse --git-common-dir"
	legacyProjectRootEnvKey         = "ZQK_PROJECT_ROOT"
	portableRootScopeDetail         = "portable (dynamic CWD / CLAUDE_PROJECT_DIR)"
)

// ProjectRootScopeResult summarizes canonical project-root scoping validation for an
// MCP server entry. Shared by `mcp doctor`, `system doctor`, and `system self-test`
// so all three verification surfaces agree on portable `.mcp.json` launchers and
// explicit env/cwd project-root pins.
type ProjectRootScopeResult struct {
	OK       bool
	Portable bool
	Pin      string
	Detail   string
}

// IsPortableProjectMCPJSON reports whether configPath is the git-tracked project
// `.mcp.json` file (used by Claude Code and compatible clients) that must remain
// portable across git worktrees and clones without baking origin absolute paths (#1509).
func IsPortableProjectMCPJSON(configPath string) bool {
	return filepath.Base(strings.TrimSpace(configPath)) == portableProjectMCPJSONFilename
}

// IsPortableMCPServeCommand reports whether command and args form a canonical
// worktree- and clone-portable `sh -c` launcher that dynamically exports
// `<BRAND>_PROJECT_ROOT` (or `ZQK_PROJECT_ROOT`) before exec'ing `mcp serve`.
func IsPortableMCPServeCommand(command string, args []string) bool {
	cmd := strings.TrimSpace(command)
	if cmd != portableShellName && cmd != portableShellAbsPath {
		return false
	}
	if len(args) != 2 || args[0] != portableShellFlag {
		return false
	}
	script := args[1]
	projectRootKey := zqkenv.ProjectRoot().Name()
	scopesRoot := strings.Contains(script, projectRootKey+"=") ||
		strings.Contains(script, legacyProjectRootEnvKey+"=")
	return scopesRoot &&
		strings.Contains(script, portableLauncherMCPServeMarker) &&
		strings.Contains(script, portableLauncherGitCommonMarker)
}

// VerifyServerProjectRootScope validates that an MCP server entry is properly scoped
// to projectRoot via either:
//   - an explicit env.<BRAND>_PROJECT_ROOT (or env.ZQK_PROJECT_ROOT) matching projectRoot,
//   - an explicit cwd matching projectRoot (when allowCwdFallback is true), or
//   - a canonical portable `sh -c` launcher inside a project `.mcp.json` file (#1509).
func VerifyServerProjectRootScope(configPath, projectRoot, command string, args []string, env map[string]string, cwd string, allowCwdFallback bool) ProjectRootScopeResult {
	projectRootKey := zqkenv.ProjectRoot().Name()
	envPin := ""
	for k, v := range env {
		if strings.EqualFold(k, projectRootKey) || strings.EqualFold(k, legacyProjectRootEnvKey) {
			envPin = strings.TrimSpace(v)
			break
		}
	}
	if envPin == "" && allowCwdFallback {
		envPin = strings.TrimSpace(cwd)
	}

	portable := IsPortableProjectMCPJSON(configPath) && IsPortableMCPServeCommand(command, args)
	if envPin == "" {
		if portable {
			return ProjectRootScopeResult{
				OK:       true,
				Portable: true,
				Detail:   portableRootScopeDetail,
			}
		}
		return ProjectRootScopeResult{
			OK:     false,
			Detail: fmt.Sprintf("missing env.%s", projectRootKey),
		}
	}

	if !sameProjectRootPath(envPin, projectRoot) {
		return ProjectRootScopeResult{
			OK:     false,
			Pin:    envPin,
			Detail: fmt.Sprintf("env.%s=%s does not match project root %s", projectRootKey, envPin, projectRoot),
		}
	}

	return ProjectRootScopeResult{
		OK:     true,
		Pin:    envPin,
		Detail: envPin,
	}
}
