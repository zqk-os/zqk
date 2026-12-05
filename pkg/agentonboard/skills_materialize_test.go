package agentonboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var expectedDefaultKernelSkillSlugs = []string{
	"arch-design",
	"code-craftsman",
	"code-reviewer",
	"context-compressor",
	"feed-correspondence",
	"object-steward",
	"qa-verification",
	"security-linter",
	"zqk-expert",
}

func TestRun_MaterializesAllKernelSkillsAndSymlinksAllVendors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Create all 4 vendor markers so every vendor skill root is active.
	for _, markerDir := range []string{".claude", ".agent", ".cursor", ".ide"} {
		if err := fileutil.EnsureDir(filepath.Join(root, markerDir)); err != nil {
			t.Fatalf("ensure %s: %v", markerDir, err)
		}
	}

	res, err := Run(Options{
		ProjectRoot: root,
		SessionOK:   true,
		SkipSeat:    true,
		AllVendors:  true,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != ResultSuccess {
		t.Fatalf("expected status=%s, got %s (stages=%+v)", ResultSuccess, res.Status, res.Stages)
	}
	if res.SkillsSync == nil {
		t.Fatal("expected non-nil SkillsSync")
	}
	if len(res.SkillsSync.Materialized) != len(expectedDefaultKernelSkillSlugs) {
		t.Fatalf("expected %d materialized kernel skills, got %d: %v",
			len(expectedDefaultKernelSkillSlugs), len(res.SkillsSync.Materialized), res.SkillsSync.Materialized)
	}

	// 1. Verify all 9 canonical skills exist under .zqk/skills/<slug>/SKILL.md and pass VerifySeal.
	kernelSkillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	for _, slug := range expectedDefaultKernelSkillSlugs {
		skillMDPath := filepath.Join(kernelSkillsDir, slug, "SKILL.md")
		raw, rerr := fileutil.ReadFile(skillMDPath)
		if rerr != nil {
			t.Fatalf("expected materialized skill %s: %v", skillMDPath, rerr)
		}
		verifyRes := skill.VerifySeal(string(raw))
		if !verifyRes.Valid {
			t.Errorf("skill %s failed VerifySeal: %s", slug, verifyRes.Error)
		}
	}

	// 2. Verify all 4 vendor skill directories symlink all 9 skills into .zqk/skills/<slug>.
	vendorSkillRoots := []string{
		".claude/skills",
		".agent/skills",
		".cursor/skills",
		".ide/skills",
	}
	for _, vendorRoot := range vendorSkillRoots {
		for _, slug := range expectedDefaultKernelSkillSlugs {
			linkPath := filepath.Join(root, filepath.FromSlash(vendorRoot), slug)
			fi, lerr := os.Lstat(linkPath)
			if lerr != nil {
				t.Fatalf("expected symlink at %s/%s: %v", vendorRoot, slug, lerr)
			}
			if fi.Mode()&os.ModeSymlink == 0 {
				t.Errorf("expected %s/%s to be a symlink", vendorRoot, slug)
			}
			target, rerr := os.Readlink(linkPath)
			if rerr != nil {
				t.Fatalf("readlink %s/%s: %v", vendorRoot, slug, rerr)
			}
			expectedTarget := "../../" + filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir, slug))
			if filepath.Clean(target) != filepath.Clean(expectedTarget) {
				t.Errorf("%s/%s target = %q, want %q", vendorRoot, slug, target, expectedTarget)
			}
		}
	}
}

func TestRun_PreservesExistingUserModifiedAndCustomSkills(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	if err := fileutil.EnsureDir(filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}

	kernelSkillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)

	// 1. User-modified copy of a default skill (arch-design)
	modifiedArchPath := filepath.Join(kernelSkillsDir, "arch-design", "SKILL.md")
	modifiedContent := "---\nname: arch-design\ndescription: Custom team architecture rules\n---\n\n# Custom Team Arch Rules\n"
	if err := fileutil.EnsureDir(filepath.Dir(modifiedArchPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(modifiedArchPath, []byte(modifiedContent)); err != nil {
		t.Fatal(err)
	}

	// 2. Brand-new user custom skill (my-team-skill)
	customSkillPath := filepath.Join(kernelSkillsDir, "my-team-skill", "SKILL.md")
	customContent := "---\nname: my-team-skill\ndescription: Custom team workflow\n---\n\n# My Team Skill\n"
	if err := fileutil.EnsureDir(filepath.Dir(customSkillPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(customSkillPath, []byte(customContent)); err != nil {
		t.Fatal(err)
	}

	res, err := Run(Options{
		ProjectRoot:  root,
		SessionOK:    true,
		SkipSeat:     true,
		VendorFilter: NormalizeVendorFilter("claude_code"),
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != ResultSuccess {
		t.Fatalf("expected status=%s, got %s", ResultSuccess, res.Status)
	}

	// Verify user-modified arch-design was NOT overwritten
	gotModified, err := fileutil.ReadFile(modifiedArchPath)
	if err != nil {
		t.Fatalf("read modified arch-design: %v", err)
	}
	if string(gotModified) != modifiedContent {
		t.Fatalf("user-modified arch-design SKILL.md was overwritten:\ngot:\n%s\nwant:\n%s", string(gotModified), modifiedContent)
	}

	// Verify custom skill was preserved AND symlinked into .claude/skills/
	gotCustom, err := fileutil.ReadFile(customSkillPath)
	if err != nil {
		t.Fatalf("read custom skill: %v", err)
	}
	if string(gotCustom) != customContent {
		t.Fatalf("custom skill SKILL.md was overwritten")
	}
	customLink := filepath.Join(root, ".claude", "skills", "my-team-skill")
	if fi, lerr := os.Lstat(customLink); lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected custom skill symlink at .claude/skills/my-team-skill, err=%v", lerr)
	}

	// Verify the other 8 default skills were materialized with valid seals
	if len(res.SkillsSync.Materialized) != len(expectedDefaultKernelSkillSlugs)-1 {
		t.Errorf("expected %d newly materialized skills, got %d: %v",
			len(expectedDefaultKernelSkillSlugs)-1, len(res.SkillsSync.Materialized), res.SkillsSync.Materialized)
	}
}

func TestRun_MaterializesCustomProcessAgentSkillYAML(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	skillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	if err := fileutil.EnsureDir(skillDir); err != nil {
		t.Fatal(err)
	}
	customYAML := `kind: agent_skill
schema_version: "2.0.0"
id: ASK-CUSTOM-DB-MIGRATIONS
title: Database Migration Safety
status: approved
provider: zqk
instructions_summary: Safe zero-downtime schema migration checklist.
instructions: |
  # Database Migration Safety

  Always run expand-contract migrations.
`
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "ASK-CUSTOM-DB-MIGRATIONS.yaml"), []byte(customYAML)); err != nil {
		t.Fatal(err)
	}

	res, err := Run(Options{
		ProjectRoot:  root,
		SessionOK:    true,
		SkipSeat:     true,
		VendorFilter: NormalizeVendorFilter("claude_code"),
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != ResultSuccess {
		t.Fatalf("expected status=%s, got %s", ResultSuccess, res.Status)
	}

	skillMDPath := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "custom-db-migrations", "SKILL.md")
	raw, err := fileutil.ReadFile(skillMDPath)
	if err != nil {
		t.Fatalf("expected custom kernel skill to be materialized: %v", err)
	}
	verifyRes := skill.VerifySeal(string(raw))
	if !verifyRes.Valid {
		t.Fatalf("custom kernel skill failed VerifySeal: %s", verifyRes.Error)
	}
	if !strings.Contains(string(raw), "expand-contract migrations") {
		t.Errorf("custom kernel skill missing instructions body")
	}
}

func TestRun_ClaudeMDIncludesMCPPermissionAdviceAndRegenCommand(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	res, err := Run(Options{
		ProjectRoot:  root,
		SessionOK:    true,
		SkipSeat:     true,
		VendorFilter: NormalizeVendorFilter("claude_code"),
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != ResultSuccess {
		t.Fatalf("expected status=%s, got %s", ResultSuccess, res.Status)
	}

	raw, err := fileutil.ReadFile(filepath.Join(root, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	content := string(raw)
	exe := brand.ExecutableName()
	regenCmd := paths.CLIUsage("system", "agent-onboard", "--vendors", "claude_code")

	requiredSubstrings := []string{
		"## Vendor: Claude Code",
		regenCmd,
		".claude/settings.json",
		"permissions.ask",
		"permissions.deny",
		exe + "_execute_bash",
		exe + "_write_file",
		exe + "_write_code",
		exe + "_server_shutdown",
	}
	for _, req := range requiredSubstrings {
		if !strings.Contains(content, req) {
			t.Errorf("CLAUDE.md missing required Claude Code advice %q\ncontent:\n%s", req, content)
		}
	}
}
