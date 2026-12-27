package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRosterExportCmd_WritesBoundSkillPacksAndReportsUnapproved_GH3624(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := pkgctx.WithPromoteOnCreate(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()
	const approvedID = "ASK-1798389906220651000-e81aedb8"
	const originatedID = "ASK-1798389906220652000-0000beef"
	const packRel = ".zqk/skills/widget-wrangling/SKILL.md"
	for id, spec := range map[string][2]string{
		approvedID:   {"Widget Wrangling", objects.ObjectStatusApproved},
		originatedID: {"Gadget Grooming", objects.ObjectStatusOriginated},
	} {
		if err := provider.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:                  id,
			objects.FieldKeyKind:                objects.KindAgentSkill,
			objects.FieldKeyTitle:               spec[0],
			objects.FieldKeyStatus:              spec[1],
			objects.FieldKeyInstructionsSummary: spec[0] + " summary.",
			objects.FieldKeySchemaVersion:       objects.DefaultSchemaVersion,
		}); err != nil {
			t.Fatalf("create skill %s: %v", id, err)
		}
	}
	if err := provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:             "PER-COMMUNITY-SOFTWARE-ENGINEER",
		objects.FieldKeyKind:           objects.KindPersona,
		objects.FieldKeyTitle:          "Software Engineer",
		objects.FieldKeyRole:           "software_engineer",
		objects.FieldKeyStatus:         objects.ObjectStatusApproved,
		objects.FieldKeyDescription:    "Implements scoped features.",
		objects.FieldKeyAgentSkillRefs: []any{approvedID, originatedID},
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
	}); err != nil {
		t.Fatalf("create persona: %v", err)
	}

	out, err := executeAgentCommand(t, tempDir, provider, "roster", "export", "--vendor", "claude_code", "-f", "json")
	if err != nil {
		t.Fatalf("roster export: %v\n%s", err, out)
	}
	var payload struct {
		SkillPacksWritten []string `json:"skill_packs_written"`
		UnexportedSkills  []string `json:"unexported_skills"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("decode payload: %v\n%s", err, out)
	}
	if !slices.Contains(payload.SkillPacksWritten, packRel) {
		t.Fatalf("skill_packs_written = %v, want %s", payload.SkillPacksWritten, packRel)
	}
	if !fileutil.Exists(filepath.Join(tempDir, filepath.FromSlash(packRel))) {
		t.Fatalf("reported pack %s was not written", packRel)
	}
	if !slices.Equal(payload.UnexportedSkills, []string{originatedID}) {
		t.Fatalf("unexported_skills = %v, want [%s]", payload.UnexportedSkills, originatedID)
	}
}
