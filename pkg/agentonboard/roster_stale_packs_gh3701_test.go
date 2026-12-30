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

func TestExportAndVerifyHostAgents_RefreshesStaleSkillPack_GH3701(t *testing.T) {
	t.Parallel()
	root := seedGH3624Project(t, []string{gh3624UserSkillID}, map[string]string{
		"user.yaml": gh3624SkillYAML(gh3624UserSkillID, gh3624SkillTitle, "approved"),
	})

	// 1. Initial export and verify -> OK
	res1, agentMD1 := exportGH3624(t, root, false)
	if !strings.Contains(agentMD1, gh3624PackRelPath) {
		t.Fatalf("initial agent markdown missing %s", gh3624PackRelPath)
	}
	if !slices.Equal(res1.SkillPacksWritten, []string{gh3624PackRelPath}) {
		t.Fatalf("initial SkillPacksWritten = %v, want [%s]", res1.SkillPacksWritten, gh3624PackRelPath)
	}
	vres1, err := VerifyHostAgents(context.Background(), VerifyAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	if err != nil {
		t.Fatalf("VerifyHostAgents initial: %v", err)
	}
	if !vres1.OK {
		t.Fatalf("expected initial VerifyHostAgents OK, got errors: %v", vres1.Errors)
	}

	// 2. Update kernel agent_skill instructions -> pack is now stale
	updatedYAML := "kind: agent_skill\nschema_version: \"2.0.0\"\nid: " + gh3624UserSkillID +
		"\ntitle: " + gh3624SkillTitle +
		"\nstatus: approved\ninstructions_summary: Updated summary.\ninstructions: |\n  # " + gh3624SkillTitle + "\n\n  Updated instructions v2.\n"
	skillYAMLPath := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill", "user.yaml")
	if err := fileutil.WriteSecureFile(skillYAMLPath, []byte(updatedYAML)); err != nil {
		t.Fatalf("update skill yaml: %v", err)
	}

	// 3. VerifyHostAgents must fail closed on stale skill pack
	vres2, err := VerifyHostAgents(context.Background(), VerifyAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	if err != nil {
		t.Fatalf("VerifyHostAgents stale: %v", err)
	}
	if vres2.OK {
		t.Fatal("expected VerifyHostAgents to fail on stale skill pack, got OK=true")
	}
	if !slices.Contains(vres2.StaleSkills, gh3624PackRelPath) {
		t.Fatalf("StaleSkills = %v, want %s", vres2.StaleSkills, gh3624PackRelPath)
	}

	// 4. Re-run export (without --force) -> refreshes stale pack
	res2, agentMD2 := exportGH3624(t, root, false)
	if !strings.Contains(agentMD2, gh3624PackRelPath) {
		t.Fatalf("refreshed agent markdown missing %s", gh3624PackRelPath)
	}
	if !slices.Equal(res2.SkillPacksWritten, []string{gh3624PackRelPath}) {
		t.Fatalf("refresh SkillPacksWritten = %v, want [%s]", res2.SkillPacksWritten, gh3624PackRelPath)
	}
	packRaw, err := fileutil.ReadFile(filepath.Join(root, filepath.FromSlash(gh3624PackRelPath)))
	if err != nil {
		t.Fatalf("read refreshed pack: %v", err)
	}
	if !strings.Contains(string(packRaw), "Updated instructions v2.") {
		t.Fatalf("refreshed pack missing updated instructions:\n%s", packRaw)
	}
	if !skill.VerifySeal(string(packRaw)).Valid {
		t.Fatalf("refreshed pack failed VerifySeal:\n%s", packRaw)
	}

	// 5. VerifyHostAgents passes again after refresh
	vres3, err := VerifyHostAgents(context.Background(), VerifyAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	if err != nil {
		t.Fatalf("VerifyHostAgents after refresh: %v", err)
	}
	if !vres3.OK {
		t.Fatalf("expected VerifyHostAgents OK after refresh, got errors: %v", vres3.Errors)
	}
}

func TestExportHostAgents_PreservesLocallyEditedSkillPackOnKernelUpdate_GH3701(t *testing.T) {
	t.Parallel()
	root := seedGH3624Project(t, []string{gh3624UserSkillID}, map[string]string{
		"user.yaml": gh3624SkillYAML(gh3624UserSkillID, gh3624SkillTitle, "approved"),
	})

	exportGH3624(t, root, false)

	// Hand-edit exported SKILL.md (breaks seal)
	packAbs := filepath.Join(root, filepath.FromSlash(gh3624PackRelPath))
	raw, err := fileutil.ReadFile(packAbs)
	if err != nil {
		t.Fatalf("read pack: %v", err)
	}
	edited := string(raw) + "\nLocal operator note.\n"
	if err := fileutil.WriteSecureFile(packAbs, []byte(edited)); err != nil {
		t.Fatalf("write hand-edited pack: %v", err)
	}

	// Export without --force must preserve local edits and warn
	res, agentMD := exportGH3624(t, root, false)
	if agentMD == "" {
		t.Fatal("expected non-empty exported agent markdown")
	}
	if len(res.SkillPacksWritten) != 0 {
		t.Fatalf("expected hand-edited pack not to be overwritten without --force, wrote %v", res.SkillPacksWritten)
	}
	if warn := strings.Join(res.Warnings, "\n"); !strings.Contains(warn, "has local edits") {
		t.Fatalf("expected local edits warning, got %v", res.Warnings)
	}
}
