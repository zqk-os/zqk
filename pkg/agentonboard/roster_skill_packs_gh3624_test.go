package agentonboard

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	gh3624PersonaID    = "PER-GH3624-ENGINEER"
	gh3624UserSkillID  = "ASK-1798389906220651000-e81aedb8"
	gh3624AgentRelPath = ".claude/agents/zqk-gh3624-engineer.md"
	gh3624PackRelPath  = ".zqk/skills/widget-wrangling/SKILL.md"
	gh3624SkillTitle   = "Widget Wrangling"
)

func gh3624SkillYAML(id, title, status string) string {
	return "kind: agent_skill\nschema_version: \"2.0.0\"\nid: " + id + "\ntitle: " + title +
		"\nstatus: " + status + "\ninstructions_summary: " + title + " summary.\ninstructions: |\n  # " + title + "\n\n  Follow " + title + ".\n"
}

// seedGH3624Project writes one approved persona bound to skillIDs plus the given
// agent_skill YAML bodies (file name -> body) into a t.TempDir() project.
func seedGH3624Project(t *testing.T, skillIDs []string, skillYAML map[string]string) string {
	t.Helper()
	root := t.TempDir()
	personaDir := filepath.Join(root, paths.ProjectDataDir, "process", "persona")
	skillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	for _, dir := range []string{personaDir, skillDir} {
		if err := fileutil.EnsureDir(dir); err != nil {
			t.Fatalf("EnsureDir %s: %v", dir, err)
		}
	}
	persona := "kind: persona\nid: " + gh3624PersonaID + "\ntitle: GH3624 Engineer\nrole: gh3624_engineer\nstatus: approved\ndescription: Builds widgets.\nagent_skill_refs:\n"
	for _, id := range skillIDs {
		persona += "  - " + id + "\n"
	}
	if err := fileutil.WriteSecureFile(filepath.Join(personaDir, gh3624PersonaID+".yaml"), []byte(persona)); err != nil {
		t.Fatalf("write persona: %v", err)
	}
	for name, body := range skillYAML {
		if err := fileutil.WriteSecureFile(filepath.Join(skillDir, name), []byte(body)); err != nil {
			t.Fatalf("write skill %s: %v", name, err)
		}
	}
	return root
}

func exportGH3624(t *testing.T, root string, dryRun bool) (*ExportAgentsResult, string) {
	t.Helper()
	res, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
		DryRun:      dryRun,
	})
	if err != nil {
		t.Fatalf("ExportHostAgents: %v", err)
	}
	if dryRun {
		return res, ""
	}
	raw, err := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(gh3624AgentRelPath)))
	if err != nil {
		t.Fatalf("read exported agent: %v", err)
	}
	return res, string(raw)
}

func TestExportHostAgents_WritesReferencedUserSkillPack_GH3624(t *testing.T) {
	t.Parallel()
	root := seedGH3624Project(t, []string{gh3624UserSkillID}, map[string]string{
		"user.yaml": gh3624SkillYAML(gh3624UserSkillID, gh3624SkillTitle, "approved"),
	})

	res, agentMD := exportGH3624(t, root, false)
	if !strings.Contains(agentMD, "Pack: `"+gh3624PackRelPath+"`") {
		t.Fatalf("agent definition missing Pack line for %s:\n%s", gh3624PackRelPath, agentMD)
	}
	packRaw, err := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(gh3624PackRelPath)))
	if err != nil {
		t.Fatalf("Pack line points at a missing file: %v", err)
	}
	if !skill.VerifySeal(string(packRaw)).Valid {
		t.Fatalf("exported pack is not sealed like agent-onboard packs:\n%s", packRaw)
	}
	if got := skill.ExtractFrontmatterField(string(packRaw), skillFieldKernelSource); got != gh3624UserSkillID {
		t.Fatalf("kernel_source = %q, want %q", got, gh3624UserSkillID)
	}
	if !slices.Equal(res.SkillPacksWritten, []string{gh3624PackRelPath}) {
		t.Fatalf("SkillPacksWritten = %v, want [%s]", res.SkillPacksWritten, gh3624PackRelPath)
	}
	if len(res.UnexportedSkills) != 0 || len(res.Warnings) != 0 {
		t.Fatalf("unexpected unexported=%v warnings=%v", res.UnexportedSkills, res.Warnings)
	}

	again, _ := exportGH3624(t, root, false)
	if len(again.SkillPacksWritten) != 0 {
		t.Fatalf("re-export must keep the existing pack, rewrote %v", again.SkillPacksWritten)
	}
}

func TestExportHostAgents_DryRunReportsPackWithoutWriting_GH3624(t *testing.T) {
	t.Parallel()
	root := seedGH3624Project(t, []string{gh3624UserSkillID}, map[string]string{
		"user.yaml": gh3624SkillYAML(gh3624UserSkillID, gh3624SkillTitle, "approved"),
	})

	res, _ := exportGH3624(t, root, true)
	if !slices.Equal(res.SkillPacksWritten, []string{gh3624PackRelPath}) {
		t.Fatalf("dry-run SkillPacksWritten = %v, want [%s]", res.SkillPacksWritten, gh3624PackRelPath)
	}
	if pathExists(filepath.Join(root, filepath.FromSlash(gh3624PackRelPath))) {
		t.Fatalf("dry-run wrote %s", gh3624PackRelPath)
	}
}

func TestExportHostAgents_UnapprovedBoundSkillReportedWithoutPack_GH3624(t *testing.T) {
	t.Parallel()
	root := seedGH3624Project(t, []string{gh3624UserSkillID}, map[string]string{
		"user.yaml": gh3624SkillYAML(gh3624UserSkillID, gh3624SkillTitle, "originated"),
	})

	res, agentMD := exportGH3624(t, root, false)
	if strings.Contains(agentMD, "Pack: `") {
		t.Fatalf("unapproved skill must not get a Pack line:\n%s", agentMD)
	}
	if !strings.Contains(agentMD, "object get "+gh3624UserSkillID+" --format yaml") {
		t.Fatalf("unapproved skill must keep its Fetch line:\n%s", agentMD)
	}
	if !slices.Equal(res.UnexportedSkills, []string{gh3624UserSkillID}) {
		t.Fatalf("UnexportedSkills = %v, want [%s]", res.UnexportedSkills, gh3624UserSkillID)
	}
	warn := strings.Join(res.Warnings, "\n")
	for _, want := range []string{
		gh3624UserSkillID, gh3624PersonaID, `"originated"`, "not approved",
		"promote it with: " + paths.CLIUsage("object", "promote", gh3624UserSkillID, "--to", "approved"),
		"then re-run: " + paths.CLIUsage("agent", "roster", "export"),
	} {
		if !strings.Contains(warn, want) {
			t.Fatalf("warning missing %q: %v", want, res.Warnings)
		}
	}
	if strings.Contains(warn, "'") {
		t.Fatalf("warning must not single-quote interpolated commands: %v", res.Warnings)
	}
	if pathExists(filepath.Join(root, filepath.FromSlash(gh3624PackRelPath))) {
		t.Fatalf("unapproved skill pack must not be written")
	}
}

func TestExportHostAgents_PackWriteFailureOmitsLineAndPointsAtOnboard_GH3624(t *testing.T) {
	t.Parallel()
	root := seedGH3624Project(t, []string{gh3624UserSkillID}, map[string]string{
		"user.yaml": gh3624SkillYAML(gh3624UserSkillID, gh3624SkillTitle, "approved"),
	})
	blocked := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	if err := fileutil.WriteSecureFile(blocked, []byte("not a directory")); err != nil {
		t.Fatalf("block skills dir: %v", err)
	}

	res, agentMD := exportGH3624(t, root, false)
	if strings.Contains(agentMD, "Pack: `") {
		t.Fatalf("Pack line must be omitted when the pack cannot be written:\n%s", agentMD)
	}
	warn := strings.Join(res.Warnings, "\n")
	if !strings.Contains(warn, gh3624UserSkillID) || !strings.Contains(warn, "run: "+paths.CLIUsage("system", "agent-onboard", "--apply")) {
		t.Fatalf("warning must name the skill and the onboarding step: %v", res.Warnings)
	}
	if len(res.SkillPacksWritten) != 0 {
		t.Fatalf("SkillPacksWritten = %v, want none", res.SkillPacksWritten)
	}
}

func TestExportHostAgents_SlugCollisionLoserGetsNoPack_GH3624(t *testing.T) {
	t.Parallel()
	const loserID = "ASK-1798389906220652000-0000beef"
	root := seedGH3624Project(t, []string{gh3624UserSkillID, loserID}, map[string]string{
		"winner.yaml": gh3624SkillYAML(gh3624UserSkillID, gh3624SkillTitle, "approved"),
		"loser.yaml":  gh3624SkillYAML(loserID, gh3624SkillTitle, "approved"),
	})

	res, agentMD := exportGH3624(t, root, false)
	if strings.Count(agentMD, "Pack: `") != 1 || !strings.Contains(agentMD, "Pack: `"+gh3624PackRelPath+"`") {
		t.Fatalf("expected exactly the winner's Pack line:\n%s", agentMD)
	}
	packRaw, err := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(gh3624PackRelPath)))
	if err != nil {
		t.Fatalf("read winner pack: %v", err)
	}
	if got := skill.ExtractFrontmatterField(string(packRaw), skillFieldKernelSource); got != gh3624UserSkillID {
		t.Fatalf("collision clobbered the winner pack: kernel_source = %q", got)
	}
	if warn := strings.Join(res.Warnings, "\n"); !strings.Contains(warn, loserID) || !strings.Contains(warn, gh3624UserSkillID) {
		t.Fatalf("collision warning must name both skills: %v", res.Warnings)
	}
}

func TestExportHostAgents_SkillWithoutDerivableSlugGetsNoPack_GH3624(t *testing.T) {
	t.Parallel()
	const slugless = "ASK-***"
	root := seedGH3624Project(t, []string{slugless}, map[string]string{
		"slugless.yaml": "kind: agent_skill\nid: \"" + slugless + "\"\nstatus: approved\n",
	})

	res, agentMD := exportGH3624(t, root, false)
	if strings.Contains(agentMD, "Pack: `") {
		t.Fatalf("slugless skill must not get a Pack line:\n%s", agentMD)
	}
	if warn := strings.Join(res.Warnings, "\n"); !strings.Contains(warn, slugless) || !strings.Contains(warn, "distinct title or slug") {
		t.Fatalf("expected an unavailable-slug warning: %v", res.Warnings)
	}
}

func TestExportHostAgents_DeclaredFilePathPackIsReused_GH3624(t *testing.T) {
	t.Parallel()
	const declared = ".zqk/skills/hand-made/SKILL.md"
	root := seedGH3624Project(t, []string{gh3624UserSkillID}, map[string]string{
		"user.yaml": gh3624SkillYAML(gh3624UserSkillID, gh3624SkillTitle, "approved") + "file_path: " + declared + "\n",
	})
	declaredAbs := filepath.Join(root, filepath.FromSlash(declared))
	if err := fileutil.EnsureDir(filepath.Dir(declaredAbs)); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if err := fileutil.WriteSecureFile(declaredAbs, []byte("# Hand made\n")); err != nil {
		t.Fatalf("write declared pack: %v", err)
	}

	res, agentMD := exportGH3624(t, root, false)
	if !strings.Contains(agentMD, "Pack: `"+declared+"`") {
		t.Fatalf("declared pack path not used:\n%s", agentMD)
	}
	if len(res.SkillPacksWritten) != 0 {
		t.Fatalf("declared pack must not trigger a materialized copy: %v", res.SkillPacksWritten)
	}
}

func TestRenderClaudeCodeAgentMarkdown_OmitsPackForUnapprovedSkill_GH3624(t *testing.T) {
	t.Parallel()
	persona := map[string]any{"id": gh3624PersonaID, "agent_skill_refs": []any{"ASK-GH3624-OK", "ASK-GH3624-DRAFT"}}
	skills := map[string]map[string]any{
		"ASK-GH3624-OK":    {"id": "ASK-GH3624-OK", "title": "Ok Skill", "status": "approved"},
		"ASK-GH3624-DRAFT": {"id": "ASK-GH3624-DRAFT", "title": "Draft Skill", "status": "proposed"},
	}
	md := RenderClaudeCodeAgentMarkdown(persona, "zqk-gh3624", skills)
	if !strings.Contains(md, "Pack: `.zqk/skills/gh3624-ok/SKILL.md`") {
		t.Fatalf("approved skill lost its Pack line:\n%s", md)
	}
	if strings.Count(md, "Pack: `") != 1 {
		t.Fatalf("unapproved skill must not get a Pack line:\n%s", md)
	}
}
