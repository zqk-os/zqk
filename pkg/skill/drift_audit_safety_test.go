package skill

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDriftAuditor_SafetyAndDeterminism(t *testing.T) {
	t.Run("nil Auditor fails closed", func(t *testing.T) {
		var nilAud *Auditor
		if _, err := nilAud.Audit(); err == nil {
			t.Fatal("expected error for nil Auditor")
		}
	})

	t.Run("sorts issues deterministically and skips symlinked skill directories", func(t *testing.T) {
		primary := t.TempDir()
		secondary := t.TempDir()

		for _, name := range []string{"z-skill", "a-skill"} {
			dir := filepath.Join(primary, name)
			if err := fileutil.EnsureDir(dir); err != nil {
				t.Fatalf("mkdir %s: %v", name, err)
			}
			if err := fileutil.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# skill\n"), paths.FilePerm644); err != nil {
				t.Fatalf("write SKILL.md: %v", err)
			}
		}

		outside := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("# outside\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write outside: %v", err)
		}
		if err := os.Symlink(outside, filepath.Join(primary, "symlink-skill")); err != nil {
			t.Fatalf("symlink: %v", err)
		}

		aud := &Auditor{PrimaryDir: primary, SecondaryDir: secondary}
		issues, err := aud.Audit()
		if err != nil {
			t.Fatalf("Audit failed: %v", err)
		}
		if len(issues) != 2 {
			t.Fatalf("expected 2 issues (symlink skipped), got %d: %+v", len(issues), issues)
		}
		if issues[0].SkillName != "a-skill" || issues[1].SkillName != "z-skill" {
			t.Fatalf("expected sorted issues [a-skill, z-skill], got [%s, %s]", issues[0].SkillName, issues[1].SkillName)
		}
	})
}
