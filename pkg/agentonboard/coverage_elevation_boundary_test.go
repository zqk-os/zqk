package agentonboard

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCoverageElevation_HostWriteHintAndOllamaEnv(t *testing.T) {
	// Not parallel: uses t.Setenv for OLLAMA_HOST / LLM_PROVIDER.
	assert.True(t, LooksLikeHostWriteRestriction("open .mcp.json: operation not permitted"))
	assert.True(t, LooksLikeHostWriteRestriction("EPERM: sandbox denied"))
	assert.True(t, LooksLikeHostWriteRestriction("write failed: read-only file system"))
	assert.True(t, LooksLikeHostWriteRestriction("EROFS on mount"))
	assert.True(t, LooksLikeHostWriteRestriction("permission denied"))
	assert.False(t, LooksLikeHostWriteRestriction("no space left on device"))

	assert.Contains(t, hostIntegrationRecoveryStep("permission denied"), "Fix workspace write errors")
	assert.Contains(t, hostIntegrationRecoveryStep("EROFS"), "sandbox/EPERM")

	t.Setenv("OLLAMA_HOST", "")
	t.Setenv("LLM_PROVIDER", "")
	assert.False(t, isOllamaRunningOrConfigured())

	t.Setenv("OLLAMA_HOST", "http://127.0.0.1:11434")
	assert.True(t, isOllamaRunningOrConfigured())

	t.Setenv("OLLAMA_HOST", "")
	t.Setenv("LLM_PROVIDER", "OLLAMA")
	assert.True(t, isOllamaRunningOrConfigured())
}

func TestCoverageElevation_ExportHostAgentsAndMarkdownBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Empty project root and unsupported vendor errors.
	_, err := ExportHostAgents(ctx, ExportAgentsOptions{ProjectRoot: "  ", Vendor: VendorClaudeCode})
	require.Error(t, err)
	_, err = ExportHostAgents(ctx, ExportAgentsOptions{ProjectRoot: t.TempDir(), Vendor: VendorCursor})
	require.Error(t, err)

	// resolveExportedSkillPackPath branches: nil, .md file_path, directory file_path, slug fallback, empty.
	assert.Equal(t, "", resolveExportedSkillPackPath(nil))
	assert.Equal(t, ".zqk/skills/demo/SKILL.md", resolveExportedSkillPackPath(map[string]any{
		objects.FieldKeyFilePath: ".zqk/skills/demo/SKILL.md",
	}))
	assert.Equal(t, ".zqk/skills/dir/SKILL.md", resolveExportedSkillPackPath(map[string]any{
		objects.FieldKeyFilePath: ".zqk/skills/dir",
	}))
	assert.Equal(t, ".zqk/skills/custom-slug/SKILL.md", resolveExportedSkillPackPath(map[string]any{
		skillFieldSlug: "custom-slug",
	}))
	assert.Equal(t, "", resolveExportedSkillPackPath(map[string]any{}))

	// RenderClaudeCodeAgentMarkdown: title fallback to ID and all skill-link rendering arms.
	persona := map[string]any{
		objects.FieldKeyID:          "PER-CUSTOM-RENDER",
		objects.FieldKeyRole:        "reviewer",
		objects.FieldKeyDescription: "Reviews changes.",
		objects.FieldKeyNeeds:       []any{"Check invariants", "   "},
		objects.FieldKeyAgentSkillRefs: []any{
			"ASK-TITLE-ONLY",
			"ASK-SUMMARY-ONLY",
			"ASK-DESC-ONLY",
			"ASK-BARE",
			"ASK-MISSING",
		},
	}
	skillsByID := map[string]map[string]any{
		"ASK-TITLE-ONLY": {
			objects.FieldKeyID:    "ASK-TITLE-ONLY",
			objects.FieldKeyTitle: "Title Only",
		},
		"ASK-SUMMARY-ONLY": {
			objects.FieldKeyID:                  "ASK-SUMMARY-ONLY",
			objects.FieldKeyInstructionsSummary: "Summary only text",
		},
		"ASK-DESC-ONLY": {
			objects.FieldKeyID:          "ASK-DESC-ONLY",
			objects.FieldKeyDescription: "Fallback description text",
		},
		"ASK-BARE": {
			objects.FieldKeyID: "ASK-BARE",
		},
	}
	md := RenderClaudeCodeAgentMarkdown(persona, "zqk-reviewer", skillsByID)
	assert.Contains(t, md, "# PER-CUSTOM-RENDER (`PER-CUSTOM-RENDER`)")
	assert.Contains(t, md, "- **`ASK-TITLE-ONLY`:** Title Only")
	assert.Contains(t, md, "- **`ASK-SUMMARY-ONLY`:** Summary only text")
	assert.Contains(t, md, "- **`ASK-DESC-ONLY`:** Fallback description text")
	assert.Contains(t, md, "- `ASK-BARE`")
	assert.Contains(t, md, "- `ASK-MISSING`")
}

func setupExportAgentRoot(t *testing.T) (context.Context, string) {
	t.Helper()
	t.Parallel()
	root := t.TempDir()
	personaDir := filepath.Join(root, paths.ProjectDataDir, "process", "persona")
	require.NoError(t, fileutil.EnsureDir(personaDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(personaDir, "corrupt.yml"), []byte(":::[invalid")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(personaDir, "PER-CUSTOM-ENG.yml"), []byte(`kind: persona
id: PER-CUSTOM-ENG
title: Custom Engineer
role: custom_engineer
status: approved
description: Builds tests cleanly.
`)))
	return context.Background(), root
}

func TestCoverageElevation_ExportHostAgentsLifecycle(t *testing.T) {
	ctx, root := setupExportAgentRoot(t)

	// DryRun first records Written without writing disk files.
	dryRes, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
		DryRun:      true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".claude/agents/zqk-custom-engineer.md"}, dryRes.Written)
	assert.False(t, fileutil.Exists(filepath.Join(root, ".claude", "agents", "zqk-custom-engineer.md")))

	// Real export writes the file, and initializes storage when .zqk exists.
	res1, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".claude/agents/zqk-custom-engineer.md"}, res1.Written)

	// Re-running without changes skips the identical generated file.
	resUnchanged, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".claude/agents/zqk-custom-engineer.md"}, resUnchanged.Skipped)

	// Outdated generated marker (valid hash for older body) auto-refreshes without --force.
	agentAbs := filepath.Join(root, ".claude", "agents", "zqk-custom-engineer.md")
	require.NoError(t, fileutil.WriteSecureFile(agentAbs, []byte(StampGeneratedDirective("older generated body"))))
	resRefresh, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".claude/agents/zqk-custom-engineer.md"}, resRefresh.Written)

	// Locally edited generated file is skipped with warning, then backed up & overwritten with Force.
	require.NoError(t, fileutil.WriteSecureFile(agentAbs, []byte("# local edit\n"+StampGeneratedDirective("canonical"))))
	resWarn, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, resWarn.Warnings)
	assert.Equal(t, []string{".claude/agents/zqk-custom-engineer.md"}, resWarn.Skipped)

	resForce, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
		Force:       true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{".claude/agents/zqk-custom-engineer.md"}, resForce.Overwritten)
	assert.Equal(t, []string{".claude/agents/zqk-custom-engineer.md.bak"}, resForce.Backups)

	// Manual file (no generated marker) is skipped with warning.
	require.NoError(t, fileutil.WriteSecureFile(agentAbs, []byte("# Manual agent\n")))
	resManual, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, resManual.Warnings)
}

func TestCoverageElevation_ExportHostAgentsPrune(t *testing.T) {
	ctx, root := setupExportAgentRoot(t)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, ".claude", "agents")))

	// Stale pruning: unedited generated, locally edited generated, and hand-authored stale files.
	staleClean := filepath.Join(root, ".claude", "agents", "zqk-stale-clean.md")
	staleEdited := filepath.Join(root, ".claude", "agents", "zqk-stale-edited.md")
	staleManual := filepath.Join(root, ".claude", "agents", "zqk-stale-manual.md")
	require.NoError(t, fileutil.WriteSecureFile(staleClean, []byte(StampGeneratedDirective("old stale"))))
	require.NoError(t, fileutil.WriteSecureFile(staleEdited, []byte("# user tweak\n"+StampGeneratedDirective("old"))))
	require.NoError(t, fileutil.WriteSecureFile(staleManual, []byte("# User custom agent\n")))

	// DryRun prune lists staleClean without deleting it.
	resPruneDry, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
		DryRun:      true,
	})
	require.NoError(t, err)
	assert.Contains(t, resPruneDry.Pruned, ".claude/agents/zqk-stale-clean.md")
	assert.True(t, fileutil.Exists(staleClean))

	// Normal run deletes staleClean, warns on staleEdited, and leaves staleManual.
	resPrune, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.Contains(t, resPrune.Pruned, ".claude/agents/zqk-stale-clean.md")
	assert.False(t, fileutil.Exists(staleClean))
	assert.True(t, fileutil.Exists(staleEdited))
	assert.True(t, fileutil.Exists(staleManual))
	assert.NotEmpty(t, resPrune.Warnings)

	// Force run prunes staleEdited too while keeping staleManual.
	resPruneForce, err := ExportHostAgents(ctx, ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
		Force:       true,
	})
	require.NoError(t, err)
	assert.Contains(t, resPruneForce.Pruned, ".claude/agents/zqk-stale-edited.md")
	assert.False(t, fileutil.Exists(staleEdited))
	assert.True(t, fileutil.Exists(staleManual))
}

func TestCoverageElevation_SkillsAndPrimeErrorBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// RenderKernelSkillMarkdown fallback and companion error branches.
	md := RenderKernelSkillMarkdown("companion-err", map[string]any{
		objects.FieldKeyID:    "ASK-COMP-ERR",
		objects.FieldKeyTitle: "Companion Err",
		"companion_files":     map[string]any{"../escape.txt": "bad"},
	})
	assert.Contains(t, md, "name: companion-err")

	require.Error(t, materializeSkillCompanionFiles(t.TempDir(), map[string]string{"../escape.txt": "bad"}))

	// MaterializeKernelSkills fails when .zqk/skills is a regular file.
	blockedRoot := t.TempDir()
	zqkDir := filepath.Join(blockedRoot, paths.ProjectDataDir)
	require.NoError(t, fileutil.EnsureDir(zqkDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(zqkDir, paths.SkillsSubdir), []byte("file-blocker")))
	_, err := MaterializeKernelSkills(ctx, MaterializeSkillsOptions{ProjectRoot: blockedRoot})
	require.Error(t, err)

	// pruneOrphanedSkillLinks with Force backs up non-symlink user directory, and projectKernelSkillLinks handles collisions.
	skillRoot := t.TempDir()
	kernelSkillsDir := filepath.Join(skillRoot, paths.ProjectDataDir, paths.SkillsSubdir)
	validSkillDir := filepath.Join(kernelSkillsDir, "valid-skill")
	require.NoError(t, fileutil.EnsureDir(validSkillDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(validSkillDir, skillFilename), []byte("---\nname: valid-skill\n---\n")))

	destRel := ".claude/skills"
	destAbs := filepath.Join(skillRoot, ".claude", "skills")
	orphanDir := filepath.Join(destAbs, "user-orphan-skill")
	require.NoError(t, fileutil.EnsureDir(orphanDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(orphanDir, "README.md"), []byte("user content")))

	syncRes := &SkillSyncResult{}
	require.NoError(t, pruneOrphanedSkillLinks(skillRoot, destRel, destAbs, map[string]bool{"valid-skill": true}, false, false, syncRes))
	assert.Empty(t, syncRes.Pruned)

	require.NoError(t, pruneOrphanedSkillLinks(skillRoot, destRel, destAbs, map[string]bool{"valid-skill": true}, false, true, syncRes))
	assert.Equal(t, []string{".claude/skills/user-orphan-skill"}, syncRes.Pruned)
	assert.True(t, fileutil.Exists(filepath.Join(skillRoot, paths.ProjectDataDir, "backups", "agent-onboard", ".claude", "skills", "user-orphan-skill", "README.md")))

	// Non-symlink collision in projectKernelSkillLinks refuses without Force, succeeds with Force.
	collidingDest := filepath.Join(destAbs, "valid-skill")
	require.NoError(t, fileutil.EnsureDir(collidingDest))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(collidingDest, "keep.txt"), []byte("keep")))

	linkRes := &SkillSyncResult{}
	err = projectKernelSkillLinks(skillRoot, kernelSkillsDir, destRel, destAbs, []string{"valid-skill"}, false, false, linkRes)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "existing non-symlink")

	require.NoError(t, projectKernelSkillLinks(skillRoot, kernelSkillsDir, destRel, destAbs, []string{"valid-skill"}, false, true, linkRes))
	assert.Equal(t, []string{".claude/skills/valid-skill"}, linkRes.Linked)

	// Prime helpers: WriteVendorConfigs error on corrupt .claude/settings.json, ReadSyncReport & WriteSyncReport boundaries.
	primeRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(primeRoot, ".claude")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(primeRoot, ".claude", "settings.json"), []byte("{bad-json")))
	_, err = WriteVendorConfigs(primeRoot, []Vendor{
		{ID: VendorClaudeCode, DisplayName: "Claude Code", ConfigRelPaths: []string{"CLAUDE.md"}},
	}, false, false)
	require.Error(t, err)

	dryReportRel, err := WriteSyncReport(primeRoot, SyncReport{Vector: "A"}, true)
	require.NoError(t, err)
	assert.Equal(t, SyncReportRelPath, dryReportRel)

	corruptReportAbs := filepath.Join(primeRoot, filepath.FromSlash(SyncReportRelPath))
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(corruptReportAbs)))
	require.NoError(t, fileutil.WriteSecureFile(corruptReportAbs, []byte("{corrupt")))
	_, err = ReadSyncReport(primeRoot)
	require.Error(t, err)

	// marshalIndentedJSONLineOrEmpty returns "{}\n" on unmarshalable value (e.g. func).
	assert.Equal(t, "{}\n", marshalIndentedJSONLineOrEmpty(map[string]any{"bad": func() {}}))

	// shouldAutoRefreshVendorConfig handles legacy generated directive and local edits.
	legacyAbs := filepath.Join(primeRoot, "LEGACY.md")
	require.NoError(t, fileutil.WriteSecureFile(legacyAbs, []byte("# Agent Boot Protocol\nold body")))
	wr := &WriteResult{}
	assert.False(t, shouldAutoRefreshVendorConfig(legacyAbs, "LEGACY.md", "hash", wr))
	assert.NotEmpty(t, wr.Warnings)

	editedAbs := filepath.Join(primeRoot, "EDITED.md")
	require.NoError(t, fileutil.WriteSecureFile(editedAbs, []byte("extra edit\n"+StampGeneratedDirective("orig"))))
	wr2 := &WriteResult{}
	assert.False(t, shouldAutoRefreshVendorConfig(editedAbs, "EDITED.md", "hash", wr2))
	assert.NotEmpty(t, wr2.Warnings)
}

func TestCoverageElevation_RunStagesAndBlockedPaths(t *testing.T) {
	t.Parallel()

	// 1. Run with VendorFilter=[VendorClaudeCode] exports agents, adds AGENTS.md via ensureAgentsMD,
	// and reports SyncBuiltins warning + result.
	root := t.TempDir()
	seedTestProcessPersonasAndSkills(t, root)
	res, err := Run(Options{
		ProjectRoot:  root,
		SessionOK:    true,
		VendorFilter: map[VendorID]struct{}{VendorClaudeCode: {}},
		Seat:         func(string, logging.Logger) (int, error) { return 1, nil },
		SyncBuiltins: func(string, bool) (*BuiltinSyncResult, error) { return nil, errors.New("builtins sync skipped") },
	})
	require.NoError(t, err)
	assert.Equal(t, ResultSuccess, res.Status)
	assert.NotEmpty(t, res.AgentsExported)
	assert.NotEmpty(t, res.Warnings)
	assert.True(t, fileutil.Exists(filepath.Join(root, ".agents", "AGENTS.md")))

	// 2. syncWorkspaceSkillsForOnboard blocked when .zqk/skills is a regular file.
	skillBlockRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(skillBlockRoot, paths.ProjectDataDir)))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(skillBlockRoot, paths.ProjectDataDir, paths.SkillsSubdir), []byte("blocker")))
	resSkillBlock, err := Run(Options{
		ProjectRoot: skillBlockRoot,
		SessionOK:   true,
		SkipSeat:    true,
	})
	require.NoError(t, err)
	assert.Equal(t, ResultBlocked, resSkillBlock.Status)
	assert.Equal(t, StageFailed, resSkillBlock.Stages[StagePrimeWorkspace].Status)

	// 3. exportClaudeAgentsForOnboard blocked when .claude/agents is a regular file.
	agentBlockRoot := t.TempDir()
	seedTestProcessPersonasAndSkills(t, agentBlockRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(agentBlockRoot, ".claude")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(agentBlockRoot, ".claude", "agents"), []byte("blocker")))
	resAgentBlock, err := Run(Options{
		ProjectRoot:  agentBlockRoot,
		SessionOK:    true,
		SkipSeat:     true,
		VendorFilter: map[VendorID]struct{}{VendorClaudeCode: {}},
		SyncBuiltins: func(string, bool) (*BuiltinSyncResult, error) {
			return &BuiltinSyncResult{PoliciesBackfilled: []string{"POL-1"}}, nil
		},
	})
	require.NoError(t, err)
	assert.Equal(t, ResultBlocked, resAgentBlock.Status)
	assert.Equal(t, StageFailed, resAgentBlock.Stages[StagePrimeWorkspace].Status)
	assert.NotNil(t, resAgentBlock.BuiltinsSync)
	assert.NotEmpty(t, resAgentBlock.NextSteps)
}
