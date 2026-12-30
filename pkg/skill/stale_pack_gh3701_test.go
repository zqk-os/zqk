package skill

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckKernelSourceStatus_AndWorkspaceVerify_FailClosedOnStalePack_GH3701(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	skillProcessDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	packDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "demo-skill")
	if err := fileutil.EnsureDir(skillProcessDir); err != nil {
		t.Fatalf("EnsureDir process: %v", err)
	}
	if err := fileutil.EnsureDir(packDir); err != nil {
		t.Fatalf("EnsureDir pack: %v", err)
	}

	const skillID = "ASK-GH3701-DEMO"
	bodyV1 := "\n\n# Demo\n\nVersion 1.\n"
	sealV1 := GenerateSealData(bodyV1, "1.0.0", "zqk", time.Unix(1700000000, 0).UTC())
	packV1 := "---\nname: demo-skill\nkernel_source: " + skillID + "\n" + sealV1 + "\n---" + bodyV1
	if err := fileutil.WriteSecureFile(filepath.Join(packDir, "SKILL.md"), []byte(packV1)); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	yamlV1 := "id: " + skillID + "\nkind: agent_skill\nstatus: approved\ninstructions: |\n  # Demo\n\n  Version 1.\n"
	yamlPath := filepath.Join(skillProcessDir, skillID+".yaml")
	if err := fileutil.WriteSecureFile(yamlPath, []byte(yamlV1)); err != nil {
		t.Fatalf("write yaml v1: %v", err)
	}

	if _, err := CheckKernelSourceStatus(root, packV1); err != nil {
		t.Fatalf("expected fresh pack to pass CheckKernelSourceStatus, got: %v", err)
	}
	summary1, err := VerifyWorkspaceSkillSeals(root)
	if err != nil {
		t.Fatalf("VerifyWorkspaceSkillSeals v1: %v", err)
	}
	if len(summary1.Failed) != 0 || summary1.Verified != 1 {
		t.Fatalf("expected 1 verified and 0 failed, got verified=%d failed=%+v", summary1.Verified, summary1.Failed)
	}

	// Update kernel skill instructions without refreshing pack
	yamlV2 := "id: " + skillID + "\nkind: agent_skill\nstatus: approved\ninstructions: |\n  # Demo\n\n  Version 2.\n"
	if err := fileutil.WriteSecureFile(yamlPath, []byte(yamlV2)); err != nil {
		t.Fatalf("write yaml v2: %v", err)
	}

	if _, err := CheckKernelSourceStatus(root, packV1); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale error from CheckKernelSourceStatus, got: %v", err)
	}
	summary2, err := VerifyWorkspaceSkillSeals(root)
	if err != nil {
		t.Fatalf("VerifyWorkspaceSkillSeals v2: %v", err)
	}
	if len(summary2.Failed) != 1 || !strings.Contains(summary2.Failed[0].Error, "stale") {
		t.Fatalf("expected 1 stale failure in VerifyWorkspaceSkillSeals, got: %+v", summary2.Failed)
	}
}
