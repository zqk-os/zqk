package agentonboard

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestForceOverwriteCreatesBackupAndPreservesPrunedSkill_GH2806(t *testing.T) {
	root := t.TempDir()

	// 1. Hand-edited CLAUDE.md
	claudePath := filepath.Join(root, "CLAUDE.md")
	userContent := "# My Custom Team Rules\nDo not lose this paragraph.\n"
	if err := fileutil.WriteSecureFile(claudePath, []byte(userContent)); err != nil {
		t.Fatal(err)
	}

	wr, err := WriteVendorConfigs(root, FilterVendors(KnownVendors(), map[VendorID]struct{}{VendorClaudeCode: {}}), false, true)
	if err != nil {
		t.Fatalf("WriteVendorConfigs(--force): %v", err)
	}
	if len(wr.Overwritten) != 1 || wr.Overwritten[0] != "CLAUDE.md" {
		t.Fatalf("expected CLAUDE.md in Overwritten, got %v", wr.Overwritten)
	}
	bakBytes, err := fileutil.ReadFile(claudePath + ".bak")
	if err != nil {
		t.Fatalf("expected CLAUDE.md.bak backup file, got err: %v", err)
	}
	if string(bakBytes) != userContent {
		t.Fatalf("backup content mismatch: got %q", string(bakBytes))
	}

	// 2. User-authored skill directory pruned under --force must be backed up under .zqk/backups/agent-onboard/
	kernelSkillDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "zqk-expert")
	if err := fileutil.EnsureDir(kernelSkillDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(kernelSkillDir, "SKILL.md"), mustSealTestSkill(t, "zqk-expert", "# ZQK Expert")); err != nil {
		t.Fatal(err)
	}

	userSkillDir := filepath.Join(root, ".claude", "skills", "my-skill")
	if err := fileutil.EnsureDir(userSkillDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(userSkillDir, "SKILL.md"), []byte("# My User Skill\nUnique line\n")); err != nil {
		t.Fatal(err)
	}

	sres, err := SyncSkills(root, []DetectedVendor{{ID: VendorClaudeCode, DisplayName: "Claude Code"}}, false, false, false, true)
	if err != nil {
		t.Fatalf("SyncSkills(--force): %v", err)
	}
	if len(sres.Pruned) != 1 || sres.Pruned[0] != ".claude/skills/my-skill" {
		t.Fatalf("expected .claude/skills/my-skill in Pruned, got %v", sres.Pruned)
	}
	backupSkillFile := filepath.Join(root, paths.ProjectDataDir, "backups", "agent-onboard", ".claude", "skills", "my-skill", "SKILL.md")
	gotSkill, err := fileutil.ReadFile(backupSkillFile)
	if err != nil {
		t.Fatalf("expected pruned user skill to be backed up at %s: %v", backupSkillFile, err)
	}
	if !strings.Contains(string(gotSkill), "Unique line") {
		t.Fatalf("backed up skill missing user content: %q", string(gotSkill))
	}
}
