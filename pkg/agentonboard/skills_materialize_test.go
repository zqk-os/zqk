package agentonboard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

	// 2. Verify active vendor skill directories symlink all 9 skills into .zqk/skills/<slug>:
	// - .agents/skills (Antigravity primary workspace location)
	// - .agent/skills (Antigravity backward-compatible location)
	// - .claude/skills (Claude Code + Cursor shared location)
	vendorSkillRoots := []string{
		".agents/skills",
		".agent/skills",
		".claude/skills",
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

	// 3. Verify .cursor/skills is NOT projected alongside .claude/skills (Cursor natively reads
	// .claude/skills/, so projecting both would list every skill twice) and dead .ide/skills is not created.
	for _, skippedRoot := range []string{".cursor/skills", ".ide/skills"} {
		if pathExists(filepath.Join(root, filepath.FromSlash(skippedRoot))) {
			t.Errorf("expected %s not to be projected when --all-vendors projects .claude/skills", skippedRoot)
		}
	}
}

func TestRun_CursorStandaloneProjectsCursorSkillsButDeduplicatesWithClaude(t *testing.T) {
	t.Parallel()

	t.Run("standalone_cursor_projects_cursor_skills", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(root, ".cursor")); err != nil {
			t.Fatal(err)
		}

		res, err := Run(Options{
			ProjectRoot:  root,
			SessionOK:    true,
			SkipSeat:     true,
			VendorFilter: NormalizeVendorFilter("ide"),
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if res.Status != ResultSuccess {
			t.Fatalf("expected status=%s, got %s", ResultSuccess, res.Status)
		}

		for _, slug := range expectedDefaultKernelSkillSlugs {
			linkPath := filepath.Join(root, ".cursor", "skills", slug)
			fi, lerr := os.Lstat(linkPath)
			if lerr != nil {
				t.Fatalf("expected standalone Cursor symlink at .cursor/skills/%s: %v", slug, lerr)
			}
			if fi.Mode()&os.ModeSymlink == 0 {
				t.Errorf("expected .cursor/skills/%s to be a symlink", slug)
			}
		}
		if pathExists(filepath.Join(root, ".claude", "skills")) {
			t.Errorf("did not expect .claude/skills for standalone Cursor onboarding")
		}
		if pathExists(filepath.Join(root, ".ide", "skills")) {
			t.Errorf("did not expect dead .ide/skills to be projected")
		}
	})

	t.Run("cursor_with_existing_claude_skills_skips_cursor_skills", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(root, ".cursor")); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.EnsureDir(filepath.Join(root, ".claude", "skills")); err != nil {
			t.Fatal(err)
		}

		res, err := Run(Options{
			ProjectRoot:  root,
			SessionOK:    true,
			SkipSeat:     true,
			VendorFilter: NormalizeVendorFilter("ide"),
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if res.Status != ResultSuccess {
			t.Fatalf("expected status=%s, got %s", ResultSuccess, res.Status)
		}

		if pathExists(filepath.Join(root, ".cursor", "skills")) {
			t.Errorf("expected .cursor/skills to be skipped when .claude/skills already exists")
		}
		for _, slug := range expectedDefaultKernelSkillSlugs {
			linkPath := filepath.Join(root, ".claude", "skills", slug)
			if fi, lerr := os.Lstat(linkPath); lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Errorf("expected .claude/skills/%s symlink, err=%v", slug, lerr)
			}
		}
	})
}

func TestRun_PreservesExistingUserModifiedAndCustomSkills(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	if err := fileutil.EnsureDir(filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}

	kernelSkillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)

	// 1. User-modified (and sealed) copy of a default skill (arch-design)
	modifiedArchPath := filepath.Join(kernelSkillsDir, "arch-design", "SKILL.md")
	modifiedContent, _ := skill.SealContent("---\nname: arch-design\ndescription: Custom team architecture rules\n---\n\n# Custom Team Arch Rules\n", "1.0.0", "test", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err := fileutil.EnsureDir(filepath.Dir(modifiedArchPath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(modifiedArchPath, []byte(modifiedContent)); err != nil {
		t.Fatal(err)
	}

	// 2. Brand-new user custom skill (my-team-skill), properly sealed
	customSkillPath := filepath.Join(kernelSkillsDir, "my-team-skill", "SKILL.md")
	customContent, _ := skill.SealContent("---\nname: my-team-skill\ndescription: Custom team workflow\n---\n\n# My Team Skill\n", "1.0.0", "test", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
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

func TestMaterializeKernelSkills_UserMintedNanosHexSlugDerivation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	skillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	if err := fileutil.EnsureDir(skillDir); err != nil {
		t.Fatal(err)
	}

	// 1. User-minted nanos-hex ID with title only -> slug derived from title.
	titleOnlyYAML := `kind: agent_skill
schema_version: "2.0.0"
id: ASK-1796430936410987000-105319d0
title: My Custom Release Auditor
status: approved
provider: zqk
instructions_summary: Audits release artifacts before cutting tags.
instructions: |
  # My Custom Release Auditor

  Always verify checksums and release notes before tagging.
`
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "ASK-1796430936410987000-105319d0.yaml"), []byte(titleOnlyYAML)); err != nil {
		t.Fatal(err)
	}

	// 2. User-minted nanos-hex ID with explicit name field -> name wins over title.
	namedYAML := `kind: agent_skill
schema_version: "2.0.0"
id: ASK-1796430936410987001-abcdef12
name: Release Gatekeeper
title: Verbose Release Gatekeeper Title
status: approved
provider: zqk
instructions_summary: Enforces release gates.
instructions: |
  # Release Gatekeeper

  Block releases when checks fail.
`
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "ASK-1796430936410987001-abcdef12.yaml"), []byte(namedYAML)); err != nil {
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

	kernelSkillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)

	// Verify title-derived slug directory & frontmatter name, and no raw nanos-hex dir.
	auditorPath := filepath.Join(kernelSkillsDir, "my-custom-release-auditor", "SKILL.md")
	rawAuditor, err := fileutil.ReadFile(auditorPath)
	if err != nil {
		t.Fatalf("expected skill at %s: %v", auditorPath, err)
	}
	if vres := skill.VerifySeal(string(rawAuditor)); !vres.Valid {
		t.Fatalf("my-custom-release-auditor failed VerifySeal: %s", vres.Error)
	}
	if got := skill.ExtractFrontmatterField(string(rawAuditor), "name"); got != "my-custom-release-auditor" {
		t.Errorf("frontmatter name = %q, want %q", got, "my-custom-release-auditor")
	}
	if got := skill.ExtractFrontmatterField(string(rawAuditor), "kernel_source"); got != "ASK-1796430936410987000-105319d0" {
		t.Errorf("frontmatter kernel_source = %q, want %q", got, "ASK-1796430936410987000-105319d0")
	}
	if pathExists(filepath.Join(kernelSkillsDir, "1796430936410987000-105319d0")) {
		t.Errorf("unexpected raw nanos-hex skill directory created")
	}

	// Verify name-derived slug directory & frontmatter name.
	gatekeeperPath := filepath.Join(kernelSkillsDir, "release-gatekeeper", "SKILL.md")
	rawGatekeeper, err := fileutil.ReadFile(gatekeeperPath)
	if err != nil {
		t.Fatalf("expected skill at %s: %v", gatekeeperPath, err)
	}
	if vres := skill.VerifySeal(string(rawGatekeeper)); !vres.Valid {
		t.Fatalf("release-gatekeeper failed VerifySeal: %s", vres.Error)
	}
	if got := skill.ExtractFrontmatterField(string(rawGatekeeper), "name"); got != "release-gatekeeper" {
		t.Errorf("frontmatter name = %q, want %q", got, "release-gatekeeper")
	}
}

func TestMaterializeKernelSkills_AdoptsExistingDirWithoutDuplicate(t *testing.T) {
	t.Parallel()

	t.Run("adopt_by_kernel_source", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(root, ".claude")); err != nil {
			t.Fatal(err)
		}

		kernelSkillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
		existingPath := filepath.Join(kernelSkillsDir, "zqk-arch-design", "SKILL.md")
		existingContent, _ := skill.SealContent("---\nname: zqk-arch-design\ndescription: Hand-exported arch design\nkernel_source: ASK-COMMUNITY-ARCH-DESIGN\n---\n\n# Hand Exported Arch Design\n", "1.0.0", "test", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		if err := fileutil.EnsureDir(filepath.Dir(existingPath)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteSecureFile(existingPath, []byte(existingContent)); err != nil {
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

		// Must NOT create duplicate .zqk/skills/arch-design/ directory.
		if pathExists(filepath.Join(kernelSkillsDir, "arch-design")) {
			t.Fatalf("duplicate skill directory .zqk/skills/arch-design was created despite existing zqk-arch-design with matching kernel_source")
		}
		// Existing zqk-arch-design must remain and be symlinked into .claude/skills/.
		if !pathExists(existingPath) {
			t.Fatalf("adopted skill %s missing", existingPath)
		}
		if _, lerr := os.Lstat(filepath.Join(root, ".claude", "skills", "zqk-arch-design")); lerr != nil {
			t.Fatalf("expected .claude/skills/zqk-arch-design symlink: %v", lerr)
		}
		if _, lerr := os.Lstat(filepath.Join(root, ".claude", "skills", "arch-design")); !os.IsNotExist(lerr) {
			t.Fatalf("unexpected duplicate .claude/skills/arch-design symlink")
		}
	})

	t.Run("adopt_by_body_hash_and_seal_unsealed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(root, ".claude")); err != nil {
			t.Fatal(err)
		}

		// Load the exact embedded ASK-COMMUNITY-ARCH-DESIGN body via a temporary materialization.
		refRoot := t.TempDir()
		if _, err := MaterializeKernelSkills(t.Context(), MaterializeSkillsOptions{ProjectRoot: refRoot}); err != nil {
			t.Fatalf("reference MaterializeKernelSkills failed: %v", err)
		}
		refBytes, err := fileutil.ReadFile(filepath.Join(refRoot, paths.ProjectDataDir, paths.SkillsSubdir, "arch-design", "SKILL.md"))
		if err != nil {
			t.Fatalf("read reference arch-design: %v", err)
		}
		refBody, _ := skill.ExtractBody(string(refBytes))

		// Pre-populate .zqk/skills/zqk-arch-design/SKILL.md with same body, NO kernel_source, NO seal.
		kernelSkillsDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
		existingPath := filepath.Join(kernelSkillsDir, "zqk-arch-design", "SKILL.md")
		handExported := "---\nname: zqk-arch-design\ndescription: Hand-exported copy\n---" + refBody
		if err := fileutil.EnsureDir(filepath.Dir(existingPath)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteSecureFile(existingPath, []byte(handExported)); err != nil {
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

		// Must NOT create duplicate .zqk/skills/arch-design/ directory.
		if pathExists(filepath.Join(kernelSkillsDir, "arch-design")) {
			t.Fatalf("duplicate skill directory .zqk/skills/arch-design was created despite existing zqk-arch-design with matching body hash")
		}
		// Adopted unsealed file with identical body should now be sealed in place with name: zqk-arch-design.
		afterBytes, err := fileutil.ReadFile(existingPath)
		if err != nil {
			t.Fatalf("read adopted skill: %v", err)
		}
		if vres := skill.VerifySeal(string(afterBytes)); !vres.Valid {
			t.Fatalf("adopted skill failed VerifySeal: %s", vres.Error)
		}
		if got := skill.ExtractFrontmatterField(string(afterBytes), "name"); got != "zqk-arch-design" {
			t.Errorf("adopted frontmatter name = %q, want %q", got, "zqk-arch-design")
		}
	})
}
