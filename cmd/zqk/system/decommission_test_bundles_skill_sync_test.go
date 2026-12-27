package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/bootstrap"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func firstSeededSkillTemplate(t *testing.T, root string) map[string]any {
	t.Helper()
	for _, tmpl := range loadSeededAgentSkillTemplatesBestEffort(root) {
		id := strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeyID))
		if id != emptyValue && objects.GetString(tmpl, objects.FieldKeyInstructions) != emptyValue {
			return tmpl
		}
	}
	t.Fatal("no seeded agent_skill template with id and instructions")
	return nil
}

func TestSkillSyncDecom_IsRefreshableBuiltinZQKExpertBranches(t *testing.T) {
	body := "\n\n# Older built-in zqk-expert body\n"
	knownBody := "---\nname: zqk-expert\nseal_hash: deadbeef\nseal_issuer: system:cli\n---" + body
	bodyHash := skill.ComputeBodyHash(body)
	knownBuiltinZQKExpertBodyHashes[bodyHash] = true
	defer delete(knownBuiltinZQKExpertBodyHashes, bodyHash)

	assert.False(t, isRefreshableBuiltinZQKExpert(ZQKExpertSkillContent), "current content is never refreshed")
	assert.False(t, isRefreshableBuiltinZQKExpert("---\nname: zqk-expert\nseal_hash: deadbeef\nseal_issuer: someone\n---\nbody\n"))
	assert.True(t, isRefreshableBuiltinZQKExpert(knownBody), "known shipped body is refreshable")
}

func TestSkillSyncDecom_SyncBuiltinSkillsEmptyRootAndUnreadableSkill(t *testing.T) {
	t.Parallel()

	res, err := SyncBuiltinSkills("", false)
	require.NoError(t, err)
	assert.Empty(t, res.Updated)

	root := t.TempDir()
	skillAsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, zqkExpertSkillSlug, skillMarkdownFilename)
	require.NoError(t, fileutil.EnsureDir(skillAsDir))
	_, err = SyncBuiltinSkills(root, false)
	require.Error(t, err, "a SKILL.md directory must surface the read error")
}

func TestSkillSyncDecom_IndexSkillDirsByKernelSource(t *testing.T) {
	t.Parallel()

	assert.Empty(t, indexSkillDirsByKernelSource(filepath.Join(t.TempDir(), "missing")))

	base := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(base, "plain-file"), []byte("x"), paths.FilePerm644))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(base, ".hidden")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(base, "no-skill-md")))
	adopted := filepath.Join(base, "adopted", skillMarkdownFilename)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(adopted)))
	require.NoError(t, fileutil.WriteFile(adopted, []byte("---\nkernel_source: ASK-X\n---\nbody\n"), paths.FilePerm644))

	assert.Equal(t, map[string]string{"ASK-X": "adopted"}, indexSkillDirsByKernelSource(base))
}

func TestSkillSyncDecom_SeededExportAdoptedByKernelSource(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	tmpl := firstSeededSkillTemplate(t, root)
	id := objects.GetString(tmpl, objects.FieldKeyID)
	exportPath := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "renamed-export", skillMarkdownFilename)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(exportPath)))
	require.NoError(t, fileutil.WriteFile(exportPath, []byte("---\nkernel_source: "+id+"\n---\n\nstale export\n"), paths.FilePerm644))

	res := &SyncBuiltinSkillsResult{}
	require.NoError(t, syncSeededAgentSkillExports(root, []map[string]any{tmpl}, true, res))
	assert.Equal(t, []string{"renamed-export"}, res.Outdated)
}

func TestSkillSyncDecom_EnsureDefaultSkillsFilesEdges(t *testing.T) {
	t.Parallel()

	require.NoError(t, EnsureDefaultSkillsFiles("", nil))

	blocked := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blocked, ".agent"), []byte("not a dir"), paths.FilePerm644))
	require.Error(t, EnsureDefaultSkillsFiles(blocked, nil), ".agent as a file must fail EnsureDir")

	dangling := t.TempDir()
	agentSkills := filepath.Join(dangling, ".agent", "skills")
	require.NoError(t, fileutil.EnsureDir(agentSkills))
	require.NoError(t, fileutil.Symlink(filepath.Join(dangling, "missing-target"), filepath.Join(agentSkills, zqkExpertSkillSlug)))
	require.NoError(t, EnsureDefaultSkillsFiles(dangling, nil), "symlink fallback is best-effort")
	assert.True(t, fileutil.Exists(filepath.Join(dangling, paths.ProjectDataDir, paths.SkillsSubdir, zqkExpertSkillSlug, skillMarkdownFilename)))
}

func seededSkillVariant(tmpl map[string]any, instructions, updatedBy string) map[string]any {
	out := make(map[string]any, len(tmpl)+1)
	for k, v := range tmpl {
		out[k] = v
	}
	out[objects.FieldKeyInstructions] = instructions
	out[objects.FieldKeyUpdatedBy] = updatedBy
	return out
}

func TestSkillSyncDecom_SeededObjectDryRunFlagsOnlyStaleSystemCopies(t *testing.T) {
	root := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, root, nil)
	require.NoError(t, bootstrap.ExtractTo(root, nil, true))

	templates := loadSeededAgentSkillTemplatesBestEffort(root)
	require.GreaterOrEqual(t, len(templates), 2)
	stale, userEdited := templates[0], templates[1]
	ctx := pkgctx.NewSystemContext()
	sp, secCtx, err := initSeedingStorage(ctx, root, "seed stale skills")
	require.NoError(t, err)
	_, err = seedKindTemplates(ctx, sp, secCtx, []map[string]any{
		seededSkillVariant(stale, "stale instructions", pkgctx.SystemAccountID),
		seededSkillVariant(userEdited, "user instructions", "ACC-USER-EDITOR"),
	}, objects.KindAgentSkill, "approved", "2026-12-27T00:00:00Z", nil)
	require.NoError(t, err)
	shutdownSeedingStorage(sp, true)

	res := &SyncBuiltinSkillsResult{}
	require.NoError(t, syncSeededAgentSkillObjects(root, []map[string]any{{}, stale, userEdited}, true, res))
	assert.Equal(t, []string{objects.GetString(stale, objects.FieldKeyID)}, res.Outdated)
	assert.Empty(t, res.Updated, "dry-run must not write")
}
