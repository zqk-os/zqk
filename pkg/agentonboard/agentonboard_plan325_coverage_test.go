package agentonboard

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPlan325_ExportHostAgents_StorageDuplicateSlugAndReadFailures(t *testing.T) {
	t.Parallel()

	// ensureExportContext handles nil ctx and nil secCtx cleanly.
	var nilCtx context.Context
	gotCtx, gotSec := ensureExportContext(nilCtx, nil)
	require.NotNil(t, gotCtx)
	require.NotNil(t, gotSec)

	root := t.TempDir()
	personaDir := filepath.Join(root, paths.ProjectDataDir, "process", "persona")
	skillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	require.NoError(t, fileutil.EnsureDir(personaDir))
	require.NoError(t, fileutil.EnsureDir(skillDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(personaDir, "PER-DUP-A.yaml"), []byte(`kind: persona
id: PER-DUP-A
title: Dup Engineer A
role: dup_engineer
status: approved
`)))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(personaDir, "PER-DUP-B.yaml"), []byte(`kind: persona
id: PER-DUP-B
title: Dup Engineer B
role: dup_engineer
status: approved
`)))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(personaDir, "PER-DRAFT-SKIP.yaml"), []byte(`kind: persona
id: PER-DRAFT-SKIP
title: Draft Persona
role: draft_role
status: draft
`)))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(skillDir, "ASK-STUB-1.yaml"), []byte(`kind: agent_skill
id: ASK-STUB-1
title: Stub Skill
instructions_summary: Stub summary
status: approved
`)))

	// Pre-create a directory at the first target path so shouldAutoRefreshGeneratedAgent hits ReadFile error.
	agentsDir := filepath.Join(root, ".claude", "agents")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(agentsDir, "zqk-dup-engineer.md")))
	// Pre-create a dangling .md symlink so pruneStaleGeneratedAgents hits ReadFile error and skips cleanly.
	require.NoError(t, fileutil.Symlink(filepath.Join(root, "does-not-exist.md"), filepath.Join(agentsDir, "zqk-dangling.md")))

	res, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, res.PersonaCount)
	assert.Contains(t, res.Skipped, ".claude/agents/zqk-dup-engineer.md")
	assert.Contains(t, res.Written, ".claude/agents/zqk-dup-engineer-2.md")
	assert.NotEmpty(t, res.Warnings)
}

func TestPlan325_ScanProcessYAMLObjects_EdgeEntries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	processDir := filepath.Join(root, paths.ProjectDataDir, "process")
	personaDir := filepath.Join(processDir, "persona")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(personaDir, "nested-dir")))
	// Make "personas" a regular file so ReadDir fails and continues.
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(processDir, "personas"), []byte("not-a-dir")))
	// Non-YAML file, dangling YAML symlink, and YAML missing id.
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(personaDir, "notes.txt"), []byte("ignore")))
	require.NoError(t, fileutil.Symlink(filepath.Join(root, "missing.yaml"), filepath.Join(personaDir, "broken.yaml")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(personaDir, "no-id.yaml"), []byte("title: missing id\nstatus: approved\n")))

	personasByID := map[string]map[string]any{}
	skillsByID := map[string]map[string]any{}
	require.NoError(t, scanProcessYAMLObjects(root, personasByID, skillsByID))
	assert.Empty(t, personasByID)
	assert.Empty(t, skillsByID)
}

func TestPlan325_PrimeHelpers_MarkersJSONMergeAndIOErrors(t *testing.T) {
	t.Parallel()

	// Empty marker hash and top-placed marker.
	_, ok := extractMarkerHash("<!-- zqk-generated: sha256=   -->")
	assert.False(t, ok)

	topContent := "<!-- zqk-generated: sha256=deadbeef12345678 -->\n# Top Marker Body\n"
	recHash, body, hasMarker := parseGeneratedDirective(topContent)
	assert.True(t, hasMarker)
	assert.Equal(t, "deadbeef12345678", recHash)
	assert.Equal(t, "# Top Marker Body", body)

	// jsonDeepEqual returns false on unmarshalable input.
	assert.False(t, jsonDeepEqual(func() {}, map[string]any{}))

	// mergeJSONObjectWith returns error when mergeFn inserts unmarshalable value.
	_, _, err := mergeJSONObjectWith([]byte(`{}`), `{}`, func(root map[string]any) (bool, error) {
		root["bad"] = func() {}
		return true, nil
	})
	require.Error(t, err)

	// mergeClaudeCodeSettingsJSON and mergeCursorHooksJSON handle non-map hooks & missing version.
	root := t.TempDir()
	claudeMerged, claudeChanged, err := mergeClaudeCodeSettingsJSON([]byte(`{"hooks":"invalid"}`), root)
	require.NoError(t, err)
	assert.True(t, claudeChanged)
	assert.Contains(t, string(claudeMerged), "SessionStart")

	assert.False(t, isManagedCursorHookEntry("not-a-map", "pre-edit"))
	cursorMerged, cursorChanged, err := mergeCursorHooksJSON([]byte(`{"hooks":"invalid"}`), root)
	require.NoError(t, err)
	assert.True(t, cursorChanged)
	assert.Contains(t, string(cursorMerged), `"version": 1`)

	// shouldAutoRefreshVendorConfig when target is a directory (ReadFile fails).
	dirAsConfig := filepath.Join(root, "CLAUDE.md")
	require.NoError(t, fileutil.EnsureDir(dirAsConfig))
	wr := &WriteResult{}
	assert.False(t, shouldAutoRefreshVendorConfig(dirAsConfig, "CLAUDE.md", "hash", wr))
	assert.Equal(t, []string{"CLAUDE.md"}, wr.Skipped)

	// WriteVendorConfigs fails when .agents/hooks.json is a directory (ReadFile fails).
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, ".agents", "hooks.json")))
	_, err = WriteVendorConfigs(root, []Vendor{
		{ID: VendorAgent, DisplayName: "Agent", ConfigRelPaths: []string{"ANTIGRAVITY.md"}},
	}, false, false)
	require.Error(t, err)

	// ReadSyncReport returns read error when sync report path is a directory.
	reportRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(reportRoot, filepath.FromSlash(SyncReportRelPath))))
	_, err = ReadSyncReport(reportRoot)
	require.Error(t, err)
}

func TestPlan325_RunStages_SpecsSyncDryRunAndSkillFailure(t *testing.T) {
	t.Parallel()

	// specsSyncStage dry-run branch.
	dryStage := specsSyncStage(&bootstrap.SyncSpecsResult{WouldUpdateCount: 3}, true)
	assert.Equal(t, StageOK, dryStage.Status)
	assert.Contains(t, dryStage.Detail["note"], "apply would update 3")

	// Run with SkipSpecsSync=true records StageSpecsSync as skipped; DryRun+Force on existing file records would_overwrite.
	root := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, ".agents")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(root, ".agents", "AGENTS.md"), []byte("existing")))
	resSkip, err := Run(Options{
		ProjectRoot:   root,
		SessionOK:     true,
		SkipSeat:      true,
		SkipSpecsSync: true,
		DryRun:        true,
		Force:         true,
	})
	require.NoError(t, err)
	assert.Equal(t, ResultSuccess, resSkip.Status)
	assert.Equal(t, StageSkipped, resSkip.Stages[StageSpecsSync].Status)

	// Run with ClaudeCode and a locally edited agent file surfaces agent warnings.
	warnRoot := t.TempDir()
	seedTestProcessPersonasAndSkills(t, warnRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(warnRoot, ".claude", "agents")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(warnRoot, ".claude", "agents", "zqk-engineer.md"), []byte("# manual agent\n")))
	resWarn, err := Run(Options{
		ProjectRoot:  warnRoot,
		SessionOK:    true,
		SkipSeat:     true,
		VendorFilter: map[VendorID]struct{}{VendorClaudeCode: {}},
		Seat:         func(string, logging.Logger) (int, error) { return 0, nil },
	})
	require.NoError(t, err)
	assert.Equal(t, ResultSuccess, resWarn.Status)
	assert.NotEmpty(t, resWarn.Warnings)

	// syncWorkspaceSkillsForOnboard fails when SyncSkills rejects an unsealed skill in .zqk/skills.
	badSkillRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(badSkillRoot, ".claude")))
	badSkillDir := filepath.Join(badSkillRoot, paths.ProjectDataDir, paths.SkillsSubdir, "tampered-skill")
	require.NoError(t, fileutil.EnsureDir(badSkillDir))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(badSkillDir, skillFilename), []byte("---\nname: tampered-skill\n---\nUnsealed body\n")))
	resBadSkill, err := Run(Options{
		ProjectRoot:  badSkillRoot,
		SessionOK:    true,
		SkipSeat:     true,
		VendorFilter: map[VendorID]struct{}{VendorClaudeCode: {}},
	})
	require.NoError(t, err)
	assert.Equal(t, ResultBlocked, resBadSkill.Status)
	assert.Equal(t, StageFailed, resBadSkill.Stages[StagePrimeWorkspace].Status)

	// runKernelSyncAndSmokeStages when smoke fails sets StageSmoke=failed and ResultFailed.
	smokeFailRes := &Result{Schema: ResultSchema, Vector: "B", Stages: map[string]StageResult{}}
	ok := runKernelSyncAndSmokeStages(t.TempDir(), Options{}, smokeFailRes, nil, nil, 0, nil, nil, nil)
	assert.True(t, ok)
	assert.Equal(t, StageFailed, smokeFailRes.Stages[StageSmoke].Status)
	assert.Equal(t, ResultFailed, smokeFailRes.Status)
}

func TestPlan325_Skills_ScanIndexPruneDryRunAndLinkErrors(t *testing.T) {
	t.Parallel()

	// Empty project root error.
	_, err := MaterializeKernelSkills(context.Background(), MaterializeSkillsOptions{ProjectRoot: "   "})
	require.Error(t, err)

	// scanExistingKernelSkillDirs skips hidden dirs & dirs without SKILL.md, and handles no-frontmatter SKILL.md.
	root := t.TempDir()
	skillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	require.NoError(t, fileutil.EnsureDir(filepath.Join(skillsDir, ".hidden")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(skillsDir, "no-skill-md")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(skillsDir, "plain-skill")))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(skillsDir, "plain-skill", skillFilename), []byte("plain body text\n")))

	idx := scanExistingKernelSkillDirs(skillsDir)
	_, hasPlain := idx.bySlug["plain-skill"]
	assert.True(t, hasPlain)
	// matchExistingSlug hits trimmed body hash fallback when whitespace differs.
	matchedSlug, matched := idx.matchExistingSlug("", "\n\n  plain body text  \n\n")
	assert.True(t, matched)
	assert.Equal(t, "plain-skill", matchedSlug)
	assert.False(t, shouldRefreshAdoptedKernelSkill(idx, "nonexistent", "body", true))

	// pruneInactiveKernelSkills with DryRun=true records pruned without removing directory.
	inactiveDir := filepath.Join(skillsDir, "inactive-sealed")
	require.NoError(t, fileutil.EnsureDir(inactiveDir))
	sealedMD := RenderKernelSkillMarkdown("inactive-sealed", map[string]any{
		objects.FieldKeyID:           "ASK-INACTIVE-DRY",
		objects.FieldKeyTitle:        "Inactive Dry",
		objects.FieldKeyInstructions: "Dry-run prune test.",
	})
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(inactiveDir, skillFilename), []byte(sealedMD)))
	idx2 := scanExistingKernelSkillDirs(skillsDir)
	matRes := &MaterializeSkillsResult{}
	require.NoError(t, pruneInactiveKernelSkills(MaterializeSkillsOptions{
		ProjectRoot: root,
		DryRun:      true,
	}, idx2, map[string]bool{}, matRes))
	assert.Contains(t, matRes.Pruned, ".zqk/skills/inactive-sealed")
	assert.True(t, fileutil.Exists(inactiveDir))

	// materializeSkillCompanionFiles errors when parent is a file or target is a dir.
	compDir := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(compDir, "fileparent"), []byte("x")))
	require.Error(t, materializeSkillCompanionFiles(compDir, map[string]string{"fileparent/sub.txt": "body"}))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(compDir, "dir-target.txt")))
	require.Error(t, materializeSkillCompanionFiles(compDir, map[string]string{"dir-target.txt": "body"}))

	// pruneOrphanedSkillLinks handles non-directory destAbs, backupOrphanedSkillEntry handles file at backups path,
	// projectKernelSkillLinks handles empty skill slice and non-directory destAbs.
	errRoot := t.TempDir()
	fileDest := filepath.Join(errRoot, ".claude", "skills")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(fileDest)))
	require.NoError(t, fileutil.WriteSecureFile(fileDest, []byte("not-a-dir")))
	syncRes := &SkillSyncResult{}
	require.NoError(t, pruneOrphanedSkillLinks(errRoot, ".claude/skills", fileDest, map[string]bool{}, false, false, syncRes))
	require.NoError(t, projectKernelSkillLinks(errRoot, skillsDir, ".claude/skills", fileDest, nil, false, false, syncRes))
	require.Error(t, projectKernelSkillLinks(errRoot, skillsDir, ".claude/skills", fileDest, []string{"demo"}, false, false, syncRes))

	require.NoError(t, fileutil.EnsureDir(filepath.Join(errRoot, paths.ProjectDataDir)))
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(errRoot, paths.ProjectDataDir, "backups"), []byte("blocker")))
	assert.False(t, backupOrphanedSkillEntry(errRoot, ".claude/skills/orphan", fileDest))
}
