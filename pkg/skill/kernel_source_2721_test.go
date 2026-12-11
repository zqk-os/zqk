package skill

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckKernelSourceStatus_AndEvalFlagInactiveOrMissing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	skillProcDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	if err := fileutil.EnsureDir(skillProcDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillProcDir, "approved.yaml"), []byte("id: ASK-OK-1\nkind: agent_skill\nstatus: approved\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillProcDir, "archived.yaml"), []byte("id: ASK-ARCH-1\nkind: agent_skill\nstatus: archived\n")); err != nil {
		t.Fatal(err)
	}

	makePack := func(name, kernelSource string) string {
		raw := "---\nname: " + name + "\ndescription: \"Test skill\"\nkernel_source: " + kernelSource + "\n---\n\n# " + name + "\n\nUse `zqk object get`.\n"
		sealed, _ := SealContent(raw, "1.0.0", "test", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
		return sealed
	}

	skillsBase := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	packs := map[string]string{
		"ok-skill":      makePack("ok-skill", "ASK-OK-1"),
		"arch-skill":    makePack("arch-skill", "ASK-ARCH-1"),
		"missing-skill": makePack("missing-skill", "ASK-DOES-NOT-EXIST"),
	}
	for slug, content := range packs {
		dir := filepath.Join(skillsBase, slug)
		if err := fileutil.EnsureDir(dir); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteSecureFile(filepath.Join(dir, "SKILL.md"), []byte(content)); err != nil {
			t.Fatal(err)
		}
	}

	// Direct CheckKernelSourceStatus checks
	if st, err := CheckKernelSourceStatus(root, packs["ok-skill"]); err != nil || st != "approved" {
		t.Errorf("ok-skill: got status=%q err=%v, want approved/nil", st, err)
	}
	if _, err := CheckKernelSourceStatus(root, packs["arch-skill"]); err == nil || !strings.Contains(err.Error(), "archived") {
		t.Errorf("arch-skill: expected archived error, got %v", err)
	}
	if _, err := CheckKernelSourceStatus(root, packs["missing-skill"]); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("missing-skill: expected not found error, got %v", err)
	}

	// RunEval flags archived and missing packs while passing active pack.
	report, err := RunEval(EvalOptions{ProjectRoot: root, All: true})
	if err != nil {
		t.Fatalf("RunEval: %v", err)
	}
	if report.OK {
		t.Fatalf("expected RunEval report.OK=false when archived/missing packs exist")
	}
	byName := map[string]EvalSkillResult{}
	for _, s := range report.Skills {
		byName[s.Skill] = s
	}
	if !byName["ok-skill"].Passed {
		t.Errorf("expected ok-skill to pass, issues=%+v", byName["ok-skill"].Issues)
	}
	if byName["arch-skill"].Passed {
		t.Errorf("expected arch-skill to fail")
	}
	if byName["missing-skill"].Passed {
		t.Errorf("expected missing-skill to fail")
	}
}
