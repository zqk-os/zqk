package agentonboard

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestExportHostAgents_ApprovedPlaceholderSkillWarns_GH3679(t *testing.T) {
	root := t.TempDir()
	personaDir := filepath.Join(root, paths.ProjectDataDir, "process", "persona")
	skillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	for _, dir := range []string{personaDir, skillDir} {
		if err := fileutil.EnsureDir(dir); err != nil {
			t.Fatalf("EnsureDir %s: %v", dir, err)
		}
	}
	const personaID = "PER-3679-FIELD"
	const skillID = "ASK-3679-TODO"
	persona := "kind: persona\nid: " + personaID + "\ntitle: Field Researcher\nrole: field_researcher\nstatus: approved\ndescription: Researches fields.\nagent_skill_refs:\n  - " + skillID + "\n"
	skill := "kind: agent_skill\nschema_version: \"2.0.0\"\nid: " + skillID + "\ntitle: Core Skillset for Field Researcher\nstatus: approved\ninstructions: 'TODO: Add instructions here.'\n"
	if err := fileutil.WriteSecureFile(filepath.Join(personaDir, personaID+".yaml"), []byte(persona)); err != nil {
		t.Fatalf("write persona: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, skillID+".yaml"), []byte(skill)); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	res, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	if err != nil {
		t.Fatalf("ExportHostAgents: %v", err)
	}
	found := false
	for _, w := range res.Warnings {
		if strings.Contains(w, skillID) && strings.Contains(strings.ToLower(w), "todo") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("warnings = %v, want a warning naming placeholder skill %s", res.Warnings, skillID)
	}
	if fileutil.Exists(filepath.Join(root, ".claude", "agents", "zqk-field-researcher.md")) {
		t.Fatalf("approved persona bound only to a TODO placeholder skill was exported as ready")
	}
}

func TestExportHostAgents_MixedPlaceholderSkillStillExportsReadyPersona_GH3679(t *testing.T) {
	root := t.TempDir()
	personaDir := filepath.Join(root, paths.ProjectDataDir, "process", "persona")
	skillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	for _, dir := range []string{personaDir, skillDir} {
		if err := fileutil.EnsureDir(dir); err != nil {
			t.Fatalf("EnsureDir %s: %v", dir, err)
		}
	}
	const personaID = "PER-3679-MIXED"
	const realID = "ASK-3679-REAL"
	const todoID = "ASK-3679-MIXED-TODO"
	persona := "kind: persona\nid: " + personaID + "\ntitle: Mixed Researcher\nrole: mixed_researcher\nstatus: approved\ndescription: Mixes real and placeholder skills.\nagent_skill_refs:\n  - " + realID + "\n  - " + todoID + "\n"
	real := "kind: agent_skill\nschema_version: \"2.0.0\"\nid: " + realID + "\ntitle: Real Field Notes\nstatus: approved\ninstructions: |\n  # Real Field Notes\n\n  Record observations.\n"
	todo := "kind: agent_skill\nschema_version: \"2.0.0\"\nid: " + todoID + "\ntitle: Placeholder Notes\nstatus: approved\ninstructions: 'TODO: Add instructions here.'\n"
	if err := fileutil.WriteSecureFile(filepath.Join(personaDir, personaID+".yaml"), []byte(persona)); err != nil {
		t.Fatalf("write persona: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, realID+".yaml"), []byte(real)); err != nil {
		t.Fatalf("write real skill: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(skillDir, todoID+".yaml"), []byte(todo)); err != nil {
		t.Fatalf("write todo skill: %v", err)
	}

	res, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	if err != nil {
		t.Fatalf("ExportHostAgents: %v", err)
	}
	found := false
	for _, w := range res.Warnings {
		if strings.Contains(w, todoID) && strings.Contains(strings.ToLower(w), "todo") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("warnings = %v, want a warning naming placeholder skill %s", res.Warnings, todoID)
	}
	if !fileutil.Exists(filepath.Join(root, ".claude", "agents", "zqk-mixed-researcher.md")) {
		t.Fatalf("persona with a real skill plus a placeholder skill was not exported")
	}
	if !slices.Contains(res.UnexportedSkills, todoID) {
		t.Fatalf("unexported_skills = %v, want %s", res.UnexportedSkills, todoID)
	}
}
