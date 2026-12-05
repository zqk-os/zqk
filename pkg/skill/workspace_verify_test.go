// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package skill

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeSealedWorkspaceSkill(t *testing.T, skillsRoot, slug string) string {
	t.Helper()
	dir := filepath.Join(skillsRoot, slug)
	require.NoError(t, fileutil.EnsureDir(dir))
	raw := "---\nname: " + slug + "\ndescription: Test skill\n---\n# " + slug + "\n\nVerified body.\n"
	sealed, _ := SealContent(raw, "1.0.0", "test:workspace", time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC))
	skillPath := filepath.Join(dir, "SKILL.md")
	require.NoError(t, fileutil.WriteStandardFile(skillPath, []byte(sealed)))
	return skillPath
}

func TestVerifyWorkspaceSkillSeals_PrefersProjectDataSkillsWithSymlinkedAgentDir(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	canonicalDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	writeSealedWorkspaceSkill(t, canonicalDir, "alpha-skill")
	writeSealedWorkspaceSkill(t, canonicalDir, "beta-skill")

	// Also create .agent/skills with symlinks (or empty), mimicking agent-onboard projection.
	agentSkillsDir := filepath.Join(root, legacyWorkspaceAgentDirName, paths.SkillsSubdir)
	require.NoError(t, fileutil.EnsureDir(agentSkillsDir))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink(
			filepath.Join("..", "..", paths.ProjectDataDir, paths.SkillsSubdir, "alpha-skill"),
			filepath.Join(agentSkillsDir, "alpha-skill"),
		))
	}

	summary, err := VerifyWorkspaceSkillSeals(root)
	require.NoError(t, err)
	assert.True(t, summary.DirFound)
	assert.Equal(t, canonicalDir, summary.SkillsDir)
	assert.Equal(t, []string{"alpha-skill", "beta-skill"}, summary.SkillNames)
	assert.Equal(t, 2, summary.Verified)
	assert.Empty(t, summary.Failed)
}

func TestVerifyWorkspaceSkillSeals_ResolvesSymlinkedFallbackAgentSkills(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlink test runs on unix")
	}

	root := t.TempDir()
	// Skills live in a shared directory and are symlinked into .agent/skills
	// while .zqk/skills does not exist.
	targetBase := t.TempDir()
	writeSealedWorkspaceSkill(t, targetBase, "linked-skill")

	agentSkillsDir := filepath.Join(root, legacyWorkspaceAgentDirName, paths.SkillsSubdir)
	require.NoError(t, fileutil.EnsureDir(agentSkillsDir))
	require.NoError(t, os.Symlink(
		filepath.Join(targetBase, "linked-skill"),
		filepath.Join(agentSkillsDir, "linked-skill"),
	))

	summary, err := VerifyWorkspaceSkillSeals(root)
	require.NoError(t, err)
	assert.True(t, summary.DirFound)
	assert.Equal(t, agentSkillsDir, summary.SkillsDir)
	assert.Equal(t, []string{"linked-skill"}, summary.SkillNames)
	assert.Equal(t, 1, summary.Verified)
	assert.Empty(t, summary.Failed)
}

func TestVerifyWorkspaceSkillSeals_TamperedAndUnsealedFail(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	canonicalDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	writeSealedWorkspaceSkill(t, canonicalDir, "good-skill")
	tamperedPath := writeSealedWorkspaceSkill(t, canonicalDir, "tampered-skill")
	require.NoError(t, fileutil.WriteStandardFile(tamperedPath, []byte("---\nname: tampered-skill\nseal_hash: deadbeef\nseal_version: 1.0.0\nseal_issuer: test\nseal_date: 2026-12-05T12:00:00Z\n---\n# Tampered\n")))

	unsealedDir := filepath.Join(canonicalDir, "unsealed-skill")
	require.NoError(t, fileutil.EnsureDir(unsealedDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(unsealedDir, "SKILL.md"), []byte("---\nname: unsealed-skill\n---\n# Unsealed\n")))

	summary, err := VerifyWorkspaceSkillSeals(root)
	require.NoError(t, err)
	assert.True(t, summary.DirFound)
	assert.Equal(t, 1, summary.Verified)
	assert.Equal(t, []string{"tampered-skill", "unsealed-skill"}, summary.FailedNames)
	assert.Len(t, summary.Failed, 2)
}
