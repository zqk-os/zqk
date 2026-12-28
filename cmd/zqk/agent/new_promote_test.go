package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestRejectNonManualPromoteHop_PersonaProposedToApproved(t *testing.T) {
	if err := rejectNonManualPromoteHop(objects.KindPersona, objects.ObjectStatusProposed, objects.ObjectStatusApproved); err != nil {
		t.Fatalf("proposed → approved must be a manual one-hop: %v", err)
	}
}

func TestRejectNonManualPromoteHop_PersonaProposedToImplemented(t *testing.T) {
	err := rejectNonManualPromoteHop(objects.KindPersona, objects.ObjectStatusProposed, objects.ObjectStatusImplemented)
	if err == nil {
		t.Fatal("proposed → implemented must not pass the promote neighbor check")
	}
}

func TestRejectNonManualPromoteHop_PersonaProposedToArchived(t *testing.T) {
	// Update would allow from: '*' → archived; promote must not.
	err := rejectNonManualPromoteHop(objects.KindPersona, objects.ObjectStatusProposed, objects.ObjectStatusArchived)
	if err == nil {
		t.Fatal("proposed → archived is a wildcard edge, not a progress promote hop")
	}
}

func TestRejectNonManualPromoteHop_SkillProposedToApproved(t *testing.T) {
	if err := rejectNonManualPromoteHop(objects.KindAgentSkill, objects.ObjectStatusProposed, objects.ObjectStatusApproved); err != nil {
		t.Fatalf("agent_skill proposed → approved must be a manual one-hop: %v", err)
	}
}

func TestRejectNonManualPromoteHop_SameStatus(t *testing.T) {
	if err := rejectNonManualPromoteHop(objects.KindPersona, "approved", "approved"); err != nil {
		t.Fatalf("same status must return nil: %v", err)
	}
}

func TestRejectNonManualPromoteHop_InvalidKind(t *testing.T) {
	if err := rejectNonManualPromoteHop("nonexistent_kind_xyz", "a", "b"); err == nil {
		t.Fatal("expected error for invalid kind")
	}
}

func TestPromoteStatusOneHop_NonExistent(t *testing.T) {
	_, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	err := promoteStatusOneHop(ctx, secCtx, provider, "PER-NONEXISTENT", "approved")
	if err == nil {
		t.Fatal("expected error for non-existent object")
	}
}

func TestPromoteStatusOneHop_RejectsNonManualHop(t *testing.T) {
	_, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	const personaID = "PER-3679-REJECT-HOP"
	if err := provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          personaID,
		objects.FieldKeyKind:        objects.KindPersona,
		objects.FieldKeyTitle:       "Reject Hop Persona",
		objects.FieldKeyRole:        "agent",
		objects.FieldKeyStatus:      objects.ObjectStatusProposed,
		objects.FieldKeyDescription: "Persona used to cover a rejected promote hop.",
	}); err != nil {
		t.Fatalf("create persona: %v", err)
	}
	err := promoteStatusOneHop(ctx, secCtx, provider, personaID, objects.ObjectStatusImplemented)
	if err == nil {
		t.Fatal("proposed → implemented must be rejected by promoteStatusOneHop")
	}
}

func TestPromoteStatusOneHop_ProposedPersonaToApproved(t *testing.T) {
	_, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	const personaID = "PER-3679-PROMOTE"
	const skillID = "ASK-3679-PROMOTE"
	if err := provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           skillID,
		objects.FieldKeyKind:         objects.KindAgentSkill,
		objects.FieldKeyTitle:        "Promote Hop Skill",
		objects.FieldKeyStatus:       objects.ObjectStatusApproved,
		objects.FieldKeyDescription:  "Skill used to cover the promote hop helper.",
		objects.FieldKeyInstructions: "Promote this persona after the skill is bound.",
	}); err != nil {
		t.Fatalf("create skill: %v", err)
	}
	if err := provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:             personaID,
		objects.FieldKeyKind:           objects.KindPersona,
		objects.FieldKeyTitle:          "Promote Hop Persona",
		objects.FieldKeyRole:           "agent",
		objects.FieldKeyStatus:         objects.ObjectStatusProposed,
		objects.FieldKeyDescription:    "Persona used to cover the promote hop helper.",
		objects.FieldKeyAgentSkillRefs: []any{skillID},
	}); err != nil {
		t.Fatalf("create persona: %v", err)
	}
	if err := promoteStatusOneHop(ctx, secCtx, provider, personaID, objects.ObjectStatusApproved); err != nil {
		t.Fatalf("promoteStatusOneHop: %v", err)
	}
	obj, err := provider.Read(ctx, secCtx, personaID)
	if err != nil {
		t.Fatalf("read persona: %v", err)
	}
	if got := objects.GetString(obj, objects.FieldKeyStatus); got != objects.ObjectStatusApproved {
		t.Fatalf("status=%q want approved", got)
	}
}

func TestRunAgentNew_Execution(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// 1. With default description (< 10 chars)
	out, err := executeAgentCommand(t, tempDir, provider, "new", "TestAgentAlpha")
	require.NoError(t, err)
	assert.Contains(t, out, "Successfully initialized agent: TestAgentAlpha")

	// 2. With explicit description
	out, err = executeAgentCommand(t, tempDir, provider, "new", "TestAgentBeta", "--description", "Custom operational persona with extended description.")
	require.NoError(t, err)
	assert.Contains(t, out, "Successfully initialized agent: TestAgentBeta")
}
