package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestSealSkillReleaseCoverage_SealsAndVerifiesSkillPacks(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.seal.skill",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)

	skillDir := filepath.Join(project.Root, paths.ProjectDataDir, paths.SkillsSubdir, "coverage-skill")
	if err := fileutil.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := fileutil.WriteStandardFile(skillPath, []byte("---\nname: coverage-skill\ndescription: Skill used for seal coverage\n---\n\n# Coverage skill\n\nInstructions.\n")); err != nil {
		t.Fatal(err)
	}

	if _, err := executeSystemCoverageCommand(t, project.Root, NewSealSkillCmd()); err == nil || !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Errorf("missing skill name error = %v", err)
	}
	if _, err := executeSystemCoverageCommand(t, project.Root, NewSealSkillCmd(), "missing-skill"); err == nil || !strings.Contains(err.Error(), "read skill file") {
		t.Errorf("missing skill error = %v", err)
	}
	if _, err := executeSystemCoverageCommand(t, project.Root, NewSealSkillCmd(), "../escape"); err == nil {
		t.Error("skill path escaping the skills directory should fail")
	}

	out, err := executeSystemCoverageCommand(t, project.Root, NewSealSkillCmd(), "coverage-skill", "--verify")
	if err == nil {
		t.Logf("unsealed skill verified:\n%s", out)
	} else if !strings.Contains(err.Error(), "seal verification failed") {
		t.Errorf("verify unsealed skill error = %v", err)
	}

	out, err = executeSystemCoverageCommand(t, project.Root, NewSealSkillCmd(), "coverage-skill", "--version", "2.1.0", "--issuer", "coverage")
	if err != nil {
		t.Fatalf("seal skill: %v\n%s", err, out)
	}
	if !strings.Contains(out, "sealed") || !strings.Contains(out, "2.1.0") {
		t.Errorf("seal output:\n%s", out)
	}
	content, err := fileutil.ReadFile(skillPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "2.1.0") {
		t.Errorf("sealed skill content missing version:\n%s", content)
	}

	out, err = executeSystemCoverageCommand(t, project.Root, NewSealSkillCmd(), "coverage-skill", "--verify")
	if err != nil {
		t.Errorf("verify sealed skill: %v\n%s", err, out)
	} else if !strings.Contains(out, "coverage-skill") {
		t.Errorf("verify output:\n%s", out)
	}

	if out, err := executeSystemCoverageCommand(t, project.Root, NewSealSkillCmd(), "coverage-skill"); err != nil {
		t.Errorf("reseal with defaults: %v\n%s", err, out)
	} else if !strings.Contains(out, "1.0.0") || !strings.Contains(out, "system:cli") {
		t.Errorf("default seal output:\n%s", out)
	}
}
