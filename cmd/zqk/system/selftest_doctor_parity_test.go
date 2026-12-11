// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/paths"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestSelfTestSystemDoctorMCPDoctor_ParityOnFreshClaudeCodeOnboard_Issue1617 verifies
// that on a freshly onboarded project (`agent-onboard --vendors claude_code` +
// portable `.mcp.json` + `.zqk/skills/`), `zqk system self-test`, `zqk system doctor`,
// and `zqk mcp doctor` all agree and PASS on both `mcp_config` / `mcp` /
// `config_project_root_env` and `skill_seals` / `skills`.
func TestSelfTestSystemDoctorMCPDoctor_ParityOnFreshClaudeCodeOnboard_Issue1617(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh portable .mcp.json parity test runs on unix")
	}

	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv("ZQK_PROJECT_ROOT", "")

	root := setupInitializedDoctorProject(t)

	// Place an executable stub binary in <root>/bin/<exe> so `mcp doctor` resolves
	// the portable launcher binary cleanly without relying on host PATH.
	exePath := filepath.Join(root, paths.RepoBinDir, brand.ExecutableName())
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(exePath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(exePath, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755))

	// Materialize canonical workspace skills into .zqk/skills/ and project vendor symlinks.
	matRes, err := agentonboard.MaterializeKernelSkills(context.Background(), agentonboard.MaterializeSkillsOptions{
		ProjectRoot: root,
	})
	require.NoError(t, err)
	require.NotEmpty(t, matRes.Written, "expected canonical skills to be materialized under .zqk/skills")

	_, err = agentonboard.SyncSkills(root, []agentonboard.DetectedVendor{{ID: agentonboard.VendorClaudeCode}}, false, false, false, false)
	require.NoError(t, err)

	// Prime Claude Code hooks (.claude/settings.json) and exported agent roster (.claude/agents/)
	// matching a full `agent-onboard --vendors claude_code` pass (#2701).
	claudeVendors := agentonboard.FilterVendors(agentonboard.KnownVendors(), agentonboard.NormalizeVendorFilter("claude_code"))
	_, err = agentonboard.WriteVendorConfigs(root, claudeVendors, false, false)
	require.NoError(t, err)
	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.MkdirAll(agentsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(agentsDir, "zqk-tpm.md"), []byte("---\nname: zqk-tpm\n---\n")))

	// Generate the exact portable `.mcp.json` produced by `agent-onboard --vendors claude_code`.
	logger := logging.GetLoggerFromProfile("")
	require.NoError(t, mcp.AutoInstallProjectOnlyForVendors(root, []string{"claude_code"}, logger))

	ctx := context.Background()

	// 1. `zqk system self-test` -> PASS (4/4 passed, 0 failed, 0 skipped).
	selfTestReport := pkgsystem.RunSelfTest(ctx, pkgsystem.SelfTestOptions{
		ProjectRoot: root,
		Timeout:     pkgsystem.DefaultSelfTestTimeout,
	})
	require.True(t, selfTestReport.Passed, "self-test must pass:\n%s", pkgsystem.FormatSelfTestText(selfTestReport))
	assert.Equal(t, 4, selfTestReport.PassedCount)
	assert.Equal(t, 0, selfTestReport.FailedCount)
	assert.Equal(t, 0, selfTestReport.SkippedCount)

	var selfTestMCP, selfTestSkills pkgsystem.SelfTestCheck
	for _, chk := range selfTestReport.Checks {
		switch chk.Name {
		case pkgsystem.SelfTestCheckMCPConfig:
			selfTestMCP = chk
		case pkgsystem.SelfTestCheckSkillSeals:
			selfTestSkills = chk
		}
	}
	assert.Equal(t, pkgsystem.SelfTestStatusPass, selfTestMCP.Status)
	assert.Contains(t, selfTestMCP.Detail, "portable")
	assert.Equal(t, pkgsystem.SelfTestStatusPass, selfTestSkills.Status)

	// 2. `zqk system doctor` -> mcp PASS & skills PASS.
	doctorMCP := checkDoctorMCP(ctx, root)
	assert.Equal(t, DoctorStatusPass, doctorMCP.Status, "system doctor mcp detail: %s", doctorMCP.Detail)

	doctorSkills := checkDoctorSkills(ctx, root)
	assert.Equal(t, DoctorStatusPass, doctorSkills.Status, "system doctor skills detail: %s", doctorSkills.Detail)
	assert.Contains(t, doctorSkills.Detail, "workspace skill(s) verified")

	// 3. `zqk mcp doctor` (config-only, Probes=0) -> config_project_root_env PASS portable.
	mcpReport, err := mcp.RunDoctor(ctx, mcp.DoctorOptions{
		ProjectRoot: root,
		HomeDir:     fakeHome,
		Host:        nodesovereignty.HostClaudeCode,
		Probes:      0,
		ProbesSet:   true,
	})
	require.NoError(t, err)
	require.True(t, mcpReport.OK, "mcp doctor checks: %+v", mcpReport.Checks)

	var foundRootEnvCheck bool
	for _, chk := range mcpReport.Checks {
		if chk.Name == "config_project_root_env" {
			foundRootEnvCheck = true
			assert.Equal(t, "pass", chk.Status)
			assert.Contains(t, chk.Detail, "portable")
		}
	}
	assert.True(t, foundRootEnvCheck, "expected config_project_root_env check in mcp doctor report")
}
