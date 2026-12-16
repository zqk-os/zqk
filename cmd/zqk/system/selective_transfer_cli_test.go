package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/testutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestStateRestore_SelectiveTransferFlagsStaticFloor(t *testing.T) {
	t.Parallel()

	cmd := NewStateRestoreCmd()
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd.Flags().Lookup(cli.FlagDryRun))
	assert.NotNil(t, cmd.Flags().Lookup("on-conflict"))
}

func TestStateRestore_DryRunAndConflictPolicies_GH2992(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	tmpDir := proj.Root

	initialObjs := []map[string]any{
		{
			"id":             "POL-CODE-901",
			"kind":           "policy",
			"schema_version": "2.0.0",
			"namespace_id":   "zqk:kernel",
			"title":          "Target Only Policy",
			"status":         "active",
			"description":    "Policy already present in target kernel",
		},
		{
			"id":     "GOAL-EXISTING-1",
			"kind":   "goal",
			"title":  "Original Title",
			"status": "open",
		},
	}
	initialSnap := createTestRestoreCSnap(t, tmpDir, "initial.csnap", initialObjs)
	_, err := executeRestoreCmd(tmpDir, "--input", initialSnap)
	require.NoError(t, err)
	secCtx := pkgctx.NewSystemSecurityContext()
	_, initReadErr := proj.FileStorage.Read(context.Background(), secCtx, "POL-CODE-901")
	require.NoError(t, initReadErr, "POL-CODE-901 should be readable immediately after initial restore")

	selectiveObjs := []map[string]any{
		{
			"id":     "GOAL-EXISTING-1",
			"kind":   "goal",
			"title":  "Overwritten Title",
			"status": "open",
		},
		{
			"id":          "PER-SEED-1",
			"kind":        "persona",
			"title":       "Seeded Persona",
			"status":      "approved",
			"policy_refs": []string{"POL-CODE-901", "POL-CODE-999"},
		},
	}
	selectiveSnap := createTestRestoreCSnap(t, tmpDir, "selective.csnap", selectiveObjs)

	// 1. Dry-run with --on-conflict skip (JSON output) must report exact lists without mutating storage.
	dryOutPath := filepath.Join(tmpDir, "dryrun.json")
	_, err = executeRestoreCmd(tmpDir, "--input", selectiveSnap, "--dry-run", "--on-conflict", "skip", "--format", "json", "--output", dryOutPath)
	require.NoError(t, err)

	dryBytes, err := fileutil.ReadFile(dryOutPath)
	require.NoError(t, err)
	var plan storage.SelectiveImportPlan
	require.NoError(t, json.Unmarshal(dryBytes, &plan))
	assert.Equal(t, storage.ConflictPolicySkip, plan.Policy)
	assert.Equal(t, []string{"PER-SEED-1"}, plan.Created)
	assert.Empty(t, plan.Updated)
	assert.Equal(t, []string{"GOAL-EXISTING-1"}, plan.Skipped)
	assert.Equal(t, []string{"POL-CODE-901"}, plan.ResolvedInTargetRefs)
	assert.Equal(t, []string{"POL-CODE-999"}, plan.MissingRefs)

	_, readErr := proj.FileStorage.Read(context.Background(), secCtx, "PER-SEED-1")
	require.Error(t, readErr, "dry-run must not write objects to storage")

	// 2. --on-conflict error must abort atomically without writing PER-SEED-1 or modifying GOAL-EXISTING-1.
	_, err = executeRestoreCmd(tmpDir, "--input", selectiveSnap, "--on-conflict", "error")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "GOAL-EXISTING-1")

	_, readErr = proj.FileStorage.Read(context.Background(), secCtx, "PER-SEED-1")
	require.Error(t, readErr, "--on-conflict error must not write any objects when a conflict exists")

	// 3. --on-conflict skip must preserve GOAL-EXISTING-1 and create PER-SEED-1.
	skipOut, err := executeRestoreCmd(tmpDir, "--input", selectiveSnap, "--on-conflict", "skip")
	require.NoError(t, err)
	assert.Contains(t, skipOut, "1 objects written (1 created, 0 updated), 1 skipped")
	assert.Contains(t, skipOut, "Resolved 1 external reference(s) already present in target kernel")
	assert.Contains(t, skipOut, "POL-CODE-999")

	goalObj, err := proj.FileStorage.Read(context.Background(), secCtx, "GOAL-EXISTING-1")
	require.NoError(t, err)
	assert.Equal(t, "Original Title", goalObj["title"], "--on-conflict skip must preserve existing object")

	perObj, err := proj.FileStorage.Read(context.Background(), secCtx, "PER-SEED-1")
	require.NoError(t, err)
	assert.Equal(t, "Seeded Persona", perObj["title"])

	// 4. --on-conflict overwrite must update GOAL-EXISTING-1.
	overwriteOut, err := executeRestoreCmd(tmpDir, "--input", selectiveSnap, "--on-conflict", "overwrite")
	require.NoError(t, err)
	assert.Contains(t, overwriteOut, "2 objects written (0 created, 2 updated), 0 skipped")

	goalObjAfter, err := proj.FileStorage.Read(context.Background(), secCtx, "GOAL-EXISTING-1")
	require.NoError(t, err)
	assert.Equal(t, "Overwritten Title", goalObjAfter["title"])

	// 5. Invalid conflict policy returns an error.
	_, err = executeRestoreCmd(tmpDir, "--input", selectiveSnap, "--on-conflict", "bogus")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid conflict policy")
}

func TestInitCmd_SeedFlagsAndDryRun_GH2992(t *testing.T) {
	testutil.IsolateHome(t)
	cmd := NewInitCmd()
	require.NotNil(t, cmd)
	assert.NotNil(t, cmd.Flags().Lookup("seed"))
	assert.NotNil(t, cmd.Flags().Lookup("on-conflict"))

	tmpDir := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tmpDir, nil)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), "")

	// Missing seed file fails cleanly before creating .zqk/process.
	missingCmd := NewInitCmd()
	missingCmd.SilenceErrors = true
	missingCmd.SilenceUsage = true
	missingCmd.SetArgs([]string{"--seed", filepath.Join(tmpDir, "does-not-exist.csnap")})
	err := missingCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
	assert.False(t, fileutil.Exists(filepath.Join(tmpDir, paths.ProcessDir)))

	// Combining --seed and --from-snapshot is rejected cleanly.
	seedPath := createTestRestoreCSnap(t, tmpDir, "dry-seed.csnap", []map[string]any{
		{"id": "POL-DRY-1", "kind": "policy", "title": "Dry Policy"},
	})
	bothCmd := NewInitCmd()
	bothCmd.SilenceErrors = true
	bothCmd.SilenceUsage = true
	bothCmd.SetArgs([]string{"--seed", seedPath, "--from-snapshot", seedPath})
	err = bothCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot combine --seed with --from-snapshot")

	// Dry-run with valid seed file previews without creating files.
	var buf bytes.Buffer
	dryCmd := NewInitCmd()
	dryCmd.SetOut(&buf)
	dryCmd.SetErr(&buf)
	dryCmd.SetArgs([]string{"--dry-run", "--seed", seedPath, "--on-conflict", "skip"})
	require.NoError(t, dryCmd.Execute())
	assert.Contains(t, buf.String(), "Seed archive:")
	assert.Contains(t, buf.String(), "policy=skip")
	assert.False(t, fileutil.Exists(filepath.Join(tmpDir, paths.ProcessDir)))
}

func TestInitSeedArchive_AppliesObjectsAndProjectsHostSkillsAndPersonas_GH2992(t *testing.T) {
	testutil.IsolateHome(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	tmpDir := proj.Root
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, ".claude"), paths.DirPerm755))

	seedDir := t.TempDir()
	seedObjs := []map[string]any{
		{
			"id":             "POL-HOUSE-STANDARDS-001",
			"kind":           "policy",
			"schema_version": "2.0.0",
			"namespace_id":   "zqk:kernel",
			"title":          "House Standards Policy",
			"status":         "active",
			"description":    "Portable house standards policy carried via zqk init --seed",
		},
		{
			"id":             "ASK-HOUSE-SEED-SKILL",
			"kind":           "agent_skill",
			"schema_version": "2.0.0",
			"namespace_id":   "zqk:kernel",
			"title":          "House Seed Skill",
			"slug":           "house-seed-skill",
			"status":         "active",
			"description":    "Portable skill materialized by agent-onboard during init --seed",
			"skill_content":  "---\nname: house-seed-skill\ndescription: House seed skill\n---\n\n# House Seed Skill\n\nFollow house standards.\n",
		},
		{
			"id":             "PER-HOUSE-ARCHITECT",
			"kind":           "persona",
			"schema_version": "2.0.0",
			"namespace_id":   "zqk:kernel",
			"title":          "House Architect",
			"slug":           "house-architect",
			"status":         "approved",
			"description":    "Portable persona exported to host agent directory during init --seed",
			"skill_refs":     []string{"ASK-HOUSE-SEED-SKILL"},
			"policy_refs":    []string{"POL-HOUSE-STANDARDS-001"},
		},
	}
	seedPath := createTestRestoreCSnap(t, seedDir, "house-standards.csnap", seedObjs)

	logger := logging.GetLoggerFromProfile("debug")
	var out bytes.Buffer
	plan, err := applyInitSeedArchive(context.Background(), tmpDir, seedPath, storage.ConflictPolicyOverwrite, logger, &out)
	require.NoError(t, err)
	require.NotNil(t, plan)
	assert.Len(t, plan.Created, 3)
	assert.Empty(t, plan.MissingRefs)
	assert.Contains(t, out.String(), "Seeded 3 object(s)")

	// 1. Verify seeded objects exist in initialized CAS storage.
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, id := range []string{"POL-HOUSE-STANDARDS-001", "ASK-HOUSE-SEED-SKILL", "PER-HOUSE-ARCHITECT"} {
		obj, rErr := proj.FileStorage.Read(context.Background(), secCtx, id)
		require.NoError(t, rErr, "expected seeded object %s in CAS", id)
		require.NotNil(t, obj)
	}

	// 2. Run agent-onboard follow-up (identical to runInit) and verify host projection.
	onboardRes, onboardErr := agentonboard.Run(agentonboard.Options{
		ProjectRoot:  tmpDir,
		Logger:       logger,
		SkipSeat:     true,
		SessionOK:    true,
		VendorFilter: map[agentonboard.VendorID]struct{}{agentonboard.VendorClaudeCode: {}},
	})
	require.NoError(t, onboardErr)
	require.NotNil(t, onboardRes)

	skillMD := filepath.Join(tmpDir, paths.ProjectDataDir, "skills", "house-seed-skill", "SKILL.md")
	assert.True(t, fileutil.Exists(skillMD), "expected seeded skill to be materialized at %s", skillMD)

	agentFiles, err := fileutil.ReadDir(filepath.Join(tmpDir, ".claude", "agents"))
	require.NoError(t, err)
	var foundPersona bool
	for _, entry := range agentFiles {
		if entry.Name() == "zqk-house-architect.md" || entry.Name() == "house-architect.md" {
			foundPersona = true
			break
		}
	}
	assert.True(t, foundPersona, "expected seeded persona to be exported into .claude/agents/ (entries: %v)", agentFiles)

	// 3. Re-applying with ConflictPolicyError must fail atomically on the existing IDs.
	_, err = applyInitSeedArchive(context.Background(), tmpDir, seedPath, storage.ConflictPolicyError, logger, &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "POL-HOUSE-STANDARDS-001")
}

func TestSelectiveTransfer_ASTAudit(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	targets := []string{
		"selective_transfer_cli_test.go",
		filepath.Join("..", "..", "..", "pkg", "storage", "selective_transfer.go"),
		filepath.Join("..", "..", "..", "pkg", "storage", "selective_transfer_test.go"),
	}
	for _, file := range targets {
		violations, err := auditor.AuditFile(file)
		require.NoError(t, err, "ASTAuditor failed on %s", file)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("AST violation [%s] in %s at %s: %s", v.Severity, file, v.Pos, v.Message)
			}
		}
	}
}
