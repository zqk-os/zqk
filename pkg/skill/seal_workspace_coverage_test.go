package skill

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestExtractBody_FrontmatterAndPlain(t *testing.T) {
	withFM := "---\nname: demo\n---\n# Heading\nBody text\n"
	body, hasFM := ExtractBody(withFM)
	if !hasFM {
		t.Fatal("expected hasFM=true for frontmatter content")
	}
	if body != "\n# Heading\nBody text\n" {
		t.Fatalf("unexpected extracted body: %q", body)
	}

	plain := "# No Frontmatter\nJust body\n"
	body, hasFM = ExtractBody(plain)
	if hasFM {
		t.Fatal("expected hasFM=false for plain content")
	}
	if body != plain {
		t.Fatalf("expected plain content unchanged, got %q", body)
	}
}

func TestSealContent_WithoutFrontmatterAndReseal(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	// Content with no frontmatter gets sealed cleanly
	sealed, hash := SealContent("# Skill Title\nInstructions here.\n", "1.0.0", "test-issuer", now)
	if hash == "" || !strings.Contains(sealed, "seal_hash: "+hash) {
		t.Fatalf("expected seal_hash %q in sealed output: %q", hash, sealed)
	}
	res := VerifySeal(sealed)
	if !res.Valid {
		t.Fatalf("expected VerifySeal valid, got error: %s", res.Error)
	}

	// Re-sealing replaces existing seal_* headers without duplicating them
	resealed, hash2 := SealContent(sealed, "2.0.0", "test-issuer-2", now.Add(time.Hour))
	if hash2 != hash {
		t.Fatalf("expected identical body hash on re-seal: %q vs %q", hash2, hash)
	}
	if strings.Count(resealed, "seal_hash:") != 1 {
		t.Fatalf("expected exactly one seal_hash header after re-seal, got:\n%s", resealed)
	}
	if res2 := VerifySeal(resealed); !res2.Valid {
		t.Fatalf("expected re-sealed content valid, got: %s", res2.Error)
	}
}

func TestResolveAndVerifyWorkspaceSkillSeals_EdgeCases(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	t.Run("no skills directory returns DirFound false", func(t *testing.T) {
		root := t.TempDir()
		if dir, found := ResolveWorkspaceSkillsDir(root); found || dir != "" {
			t.Fatalf("expected (\"\", false), got (%q, %v)", dir, found)
		}
		summary, err := VerifyWorkspaceSkillSeals(root)
		if err != nil {
			t.Fatalf("VerifyWorkspaceSkillSeals: %v", err)
		}
		if summary.DirFound || summary.Verified != 0 || len(summary.Failed) != 0 {
			t.Fatalf("unexpected summary for missing dir: %+v", summary)
		}
	})

	t.Run("empty .zqk/skills falls back to populated .agent/skills", func(t *testing.T) {
		root := t.TempDir()
		if err := fileutil.EnsureDir(filepath.Join(root, ".zqk", "skills")); err != nil {
			t.Fatalf("EnsureDir .zqk/skills: %v", err)
		}
		legacySkillDir := filepath.Join(root, ".agent", "skills", "demo-skill")
		if err := fileutil.EnsureDir(legacySkillDir); err != nil {
			t.Fatalf("EnsureDir .agent/skills/demo-skill: %v", err)
		}
		sealed, _ := SealContent("---\nname: demo-skill\n---\n# Demo\n", "1.0.0", "zqk", now)
		if err := fileutil.WriteFile(filepath.Join(legacySkillDir, "SKILL.md"), []byte(sealed), 0o600); err != nil {
			t.Fatalf("WriteFile SKILL.md: %v", err)
		}
		gotDir, found := ResolveWorkspaceSkillsDir(root)
		if !found || filepath.Base(filepath.Dir(gotDir)) != ".agent" {
			t.Fatalf("expected fallback to .agent/skills, got (%q, %v)", gotDir, found)
		}
		summary, err := VerifyWorkspaceSkillSeals(root)
		if err != nil {
			t.Fatalf("VerifyWorkspaceSkillSeals: %v", err)
		}
		if !summary.DirFound || summary.Verified != 1 || len(summary.Failed) != 0 {
			t.Fatalf("unexpected summary: %+v", summary)
		}
	})

	t.Run("empty .zqk/skills with no legacy dir returns first existing dir", func(t *testing.T) {
		root := t.TempDir()
		zqkSkills := filepath.Join(root, ".zqk", "skills")
		if err := fileutil.EnsureDir(zqkSkills); err != nil {
			t.Fatalf("EnsureDir: %v", err)
		}
		gotDir, found := ResolveWorkspaceSkillsDir(root)
		if !found || gotDir != zqkSkills {
			t.Fatalf("expected (%q, true), got (%q, %v)", zqkSkills, gotDir, found)
		}
	})

	t.Run("tampered seal, missing SKILL.md, hidden dir, and symlinked skill dir", func(t *testing.T) {
		root := t.TempDir()
		skillsBase := filepath.Join(root, ".zqk", "skills")
		// Hidden dot-dir should be ignored
		if err := fileutil.EnsureDir(filepath.Join(skillsBase, ".hidden")); err != nil {
			t.Fatalf("EnsureDir .hidden: %v", err)
		}
		// Valid skill
		validDir := filepath.Join(skillsBase, "valid-skill")
		if err := fileutil.EnsureDir(validDir); err != nil {
			t.Fatalf("EnsureDir valid-skill: %v", err)
		}
		sealed, _ := SealContent("---\nname: valid-skill\n---\n# Valid\n", "1.0.0", "zqk", now)
		if err := fileutil.WriteFile(filepath.Join(validDir, "SKILL.md"), []byte(sealed), 0o600); err != nil {
			t.Fatalf("WriteFile valid SKILL.md: %v", err)
		}
		// Tampered skill
		tamperedDir := filepath.Join(skillsBase, "tampered-skill")
		if err := fileutil.EnsureDir(tamperedDir); err != nil {
			t.Fatalf("EnsureDir tampered-skill: %v", err)
		}
		if err := fileutil.WriteFile(filepath.Join(tamperedDir, "SKILL.md"), []byte(sealed+"\ntampered line\n"), 0o600); err != nil {
			t.Fatalf("WriteFile tampered SKILL.md: %v", err)
		}
		// Missing SKILL.md directory
		emptySkillDir := filepath.Join(skillsBase, "empty-skill")
		if err := fileutil.EnsureDir(emptySkillDir); err != nil {
			t.Fatalf("EnsureDir empty-skill: %v", err)
		}
		// Symlinked valid skill directory on Unix
		expectedVerified := 1
		if runtime.GOOS != "windows" {
			externalSkill := filepath.Join(root, "external-skill")
			if err := fileutil.EnsureDir(externalSkill); err != nil {
				t.Fatalf("EnsureDir external-skill: %v", err)
			}
			if err := fileutil.WriteFile(filepath.Join(externalSkill, "SKILL.md"), []byte(sealed), 0o600); err != nil {
				t.Fatalf("WriteFile external SKILL.md: %v", err)
			}
			if err := fileutil.Symlink(externalSkill, filepath.Join(skillsBase, "linked-skill")); err != nil {
				t.Fatalf("Symlink linked-skill: %v", err)
			}
			expectedVerified = 2
		}

		summary, err := VerifyWorkspaceSkillSeals(root)
		if err != nil {
			t.Fatalf("VerifyWorkspaceSkillSeals: %v", err)
		}
		if summary.Verified != expectedVerified {
			t.Fatalf("Verified = %d, want %d (summary=%+v)", summary.Verified, expectedVerified, summary)
		}
		if len(summary.Failed) != 1 || summary.Failed[0].Skill != "tampered-skill" {
			t.Fatalf("expected 1 failure (tampered-skill), got %d: %+v", len(summary.Failed), summary.Failed)
		}
	})
}
