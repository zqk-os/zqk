package agentonboard

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/skill"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMaterializeKernelSkills_GatesOnApprovedStatusAndPrunesInactive(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Create one approved skill and one proposed skill in .zqk/process/agent_skill.
	skillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	if err := fileutil.EnsureDir(skillDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	approvedYAML := `kind: agent_skill
id: ASK-ACTIVE-ONE
title: Active Skill One
status: approved
schema_version: "2.0.0"
instructions_summary: Active skill instructions.
instructions: |
  # Active Skill One

  Use this skill.
`
	proposedYAML := `kind: agent_skill
id: ASK-DRAFT-PROPOSED
title: Proposed Skill Draft
status: proposed
schema_version: "2.0.0"
instructions_summary: Proposed skill that should not be exported.
instructions: |
  # Proposed Skill Draft

  Not yet approved.
`
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "active.yaml"), []byte(approvedYAML)); err != nil {
		t.Fatalf("write active.yaml: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, "proposed.yaml"), []byte(proposedYAML)); err != nil {
		t.Fatalf("write proposed.yaml: %v", err)
	}

	// Pre-populate three existing packs in .zqk/skills/:
	// 1. A sealed pack for ASK-DRAFT-PROPOSED (should be pruned because status is proposed)
	// 2. A hand-edited pack for ASK-REMOVED (broken seal; should be preserved with warning)
	// 3. A hand-authored pack with no kernel_source (should be preserved untouched)
	skillsRoot := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir)
	staleContent := RenderKernelSkillMarkdown("draft-proposed", map[string]any{
		"id":                   "ASK-DRAFT-PROPOSED",
		"title":                "Proposed Skill Draft",
		"instructions_summary": "Proposed skill",
		"instructions":         "# Proposed Skill Draft\n\nBody.\n",
	})
	if err := fileutil.EnsureDir(filepath.Join(skillsRoot, "draft-proposed")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillsRoot, "draft-proposed", "SKILL.md"), []byte(staleContent)); err != nil {
		t.Fatal(err)
	}

	editedContent := "---\nname: hand-edited-stale\ndescription: \"Edited\"\nkernel_source: ASK-GONE-999\nseal_hash: sha256:0000000000000000\n---\n\n# Local Edit\n"
	if err := fileutil.EnsureDir(filepath.Join(skillsRoot, "hand-edited-stale")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillsRoot, "hand-edited-stale", "SKILL.md"), []byte(editedContent)); err != nil {
		t.Fatal(err)
	}

	manualContent := "---\nname: local-custom\ndescription: \"Custom\"\n---\n\n# Local Custom Skill\n"
	if err := fileutil.EnsureDir(filepath.Join(skillsRoot, "local-custom")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillsRoot, "local-custom", "SKILL.md"), []byte(manualContent)); err != nil {
		t.Fatal(err)
	}

	res, err := MaterializeKernelSkills(context.Background(), MaterializeSkillsOptions{
		ProjectRoot: root,
	})
	if err != nil {
		t.Fatalf("MaterializeKernelSkills: %v", err)
	}

	// Active skill was written.
	if !pathExists(filepath.Join(skillsRoot, "active-one", "SKILL.md")) {
		t.Errorf("expected approved skill active-one to be materialized")
	}

	// Proposed skill was NOT written and its prior sealed pack WAS pruned.
	if pathExists(filepath.Join(skillsRoot, "draft-proposed", "SKILL.md")) {
		t.Errorf("expected proposed skill pack draft-proposed to be pruned")
	}
	prunedJoined := strings.Join(res.Pruned, ",")
	if !strings.Contains(prunedJoined, "draft-proposed") {
		t.Errorf("expected draft-proposed in res.Pruned, got %v", res.Pruned)
	}

	// Hand-edited stale pack was left alone and warned.
	if !pathExists(filepath.Join(skillsRoot, "hand-edited-stale", "SKILL.md")) {
		t.Errorf("expected hand-edited stale pack to be preserved without --force")
	}
	warnJoined := strings.Join(res.Warnings, " | ")
	if !strings.Contains(warnJoined, "hand-edited-stale") {
		t.Errorf("expected warning for hand-edited-stale, got %v", res.Warnings)
	}

	// Manual pack with no kernel_source was left alone.
	if !pathExists(filepath.Join(skillsRoot, "local-custom", "SKILL.md")) {
		t.Errorf("expected manual pack local-custom to be preserved")
	}
}

func TestExportHostAgents_PrunesDemotedGeneratedFilesPreservesHandEdited(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Seed one approved persona and one demoted (proposed) persona.
	personaDir := filepath.Join(root, paths.ProjectDataDir, "process", "persona")
	if err := fileutil.EnsureDir(personaDir); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	approvedPersona := `kind: persona
id: PER-APPROVED-ENG
title: Approved Engineer
role: approved-engineer
status: approved
description: Active approved engineer persona.
`
	demotedPersona := `kind: persona
id: PER-DEMOTED-QA
title: Demoted QA
role: demoted-qa
status: approved
description: QA persona that will be demoted.
`
	if err := fileutil.WriteSecureFile(filepath.Join(personaDir, "approved.yaml"), []byte(approvedPersona)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(personaDir, "demoted.yaml"), []byte(demotedPersona)); err != nil {
		t.Fatal(err)
	}

	// Initial export writes both personas.
	res1, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	if err != nil {
		t.Fatalf("initial ExportHostAgents: %v", err)
	}
	if res1.PersonaCount != 2 {
		t.Fatalf("expected 2 personas exported, got %d", res1.PersonaCount)
	}

	agentsDir := filepath.Join(root, ".claude", "agents")
	demotedAgentPath := filepath.Join(agentsDir, "zqk-demoted-qa.md")
	if !pathExists(demotedAgentPath) {
		t.Fatalf("expected %s to exist after initial export", demotedAgentPath)
	}

	// Add a hand-edited generated file (body modified above the bottom marker) and a purely manual agent file.
	handEditedPath := filepath.Join(agentsDir, "zqk-edited-retired.md")
	editedStamped := "# User Hand Edit\n" + StampGeneratedDirective("# Original\n")
	if err := fileutil.WriteSecureFile(handEditedPath, []byte(editedStamped)); err != nil {
		t.Fatal(err)
	}
	manualPath := filepath.Join(agentsDir, "my-custom-agent.md")
	if err := fileutil.WriteSecureFile(manualPath, []byte("# My Manual Agent\n")); err != nil {
		t.Fatal(err)
	}

	// Demote PER-DEMOTED-QA to proposed and re-export.
	demotedUpdated := strings.ReplaceAll(demotedPersona, "status: approved", "status: proposed")
	if err := fileutil.WriteSecureFile(filepath.Join(personaDir, "demoted.yaml"), []byte(demotedUpdated)); err != nil {
		t.Fatal(err)
	}

	res2, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	if err != nil {
		t.Fatalf("second ExportHostAgents: %v", err)
	}

	if pathExists(demotedAgentPath) {
		t.Errorf("expected demoted unmodified generated agent %s to be pruned", demotedAgentPath)
	}
	if !strings.Contains(strings.Join(res2.Pruned, ","), "zqk-demoted-qa.md") {
		t.Errorf("expected zqk-demoted-qa.md in res2.Pruned, got %v", res2.Pruned)
	}
	if !pathExists(handEditedPath) {
		t.Errorf("expected hand-edited generated file %s to be preserved without --force", handEditedPath)
	}
	if !strings.Contains(strings.Join(res2.Warnings, " | "), "zqk-edited-retired.md") {
		t.Errorf("expected warning for hand-edited retired agent, got %v", res2.Warnings)
	}
	if !pathExists(manualPath) {
		t.Errorf("expected manually authored %s to be preserved", manualPath)
	}

	// Now demote ALL personas (0 approved) and ensure remaining unmodified generated agent is still pruned!
	approvedDemoted := strings.ReplaceAll(approvedPersona, "status: approved", "status: proposed")
	if err := fileutil.WriteSecureFile(filepath.Join(personaDir, "approved.yaml"), []byte(approvedDemoted)); err != nil {
		t.Fatal(err)
	}
	res3, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	if err != nil {
		t.Fatalf("third ExportHostAgents: %v", err)
	}
	if res3.PersonaCount != 0 {
		t.Errorf("expected 0 approved personas, got %d", res3.PersonaCount)
	}
	if pathExists(filepath.Join(agentsDir, "zqk-approved-engineer.md")) {
		t.Errorf("expected zqk-approved-engineer.md to be pruned when 0 personas remain approved")
	}

	// Sanity check helper import.
	_ = skill.VerifySeal
}
