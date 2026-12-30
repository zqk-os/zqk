package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestResolveGuidingEvent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		event, shell string
		want         string
		unmatched    bool
	}{
		{event: "idle", want: "idle"},
		{shell: "go test ./pkg/foo -timeout 30s", want: interactionpolicy.EventGoTest},
		{shell: "git worktree add .zqk/worktrees/ATK-1 HEAD", want: interactionpolicy.EventGitWorktreeAdd},
		{shell: "git worktree add /tmp/zqk-worktrees/repo/ATK-1 HEAD", unmatched: true},
		{shell: "zqk object get BLI-1", unmatched: true},
		{},
	}
	for _, tc := range cases {
		got, unmatched := resolveGuidingEvent(tc.event, tc.shell)
		if got != tc.want || unmatched != tc.unmatched {
			t.Errorf("resolveGuidingEvent(%q,%q)=(%q,%v) want (%q,%v)",
				tc.event, tc.shell, got, unmatched, tc.want, tc.unmatched)
		}
	}
}

func TestGuidingStep_CLI(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// 1. Missing flags (--event or --shell)
	_, err := executeAgentCommand(t, tempDir, provider, "guiding-step")
	assert.ErrorContains(t, err, "requires --event or --shell")

	// 2. Unmatched shell
	_, err = executeAgentCommand(t, tempDir, provider, "guiding-step", "--shell", "zqk object get BLI-1")
	assert.NoError(t, err)

	// 3. Matched event with persona
	_, err = executeAgentCommand(t, tempDir, provider, "guiding-step", "--event", "idle", "--persona-ref", objects.ConstPersonaDefaultOperator)
	assert.NoError(t, err)

	// 4. Non-existent persona ref
	_, err = executeAgentCommand(t, tempDir, provider, "guiding-step", "--event", "idle", "--persona-ref", "PER-NONEXISTENT")
	assert.Error(t, err)
}

func TestGuidingStep_CustomPolicyPreservesDefaultGuidance_GH3692(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	customPolicyID := "POL-CUSTOM-3692"
	customPolicy := map[string]any{
		objects.FieldKeyID:            customPolicyID,
		objects.FieldKeyKind:          objects.KindPolicy,
		objects.FieldKeyTitle:         "Custom Agent Guidance Policy",
		objects.FieldKeyDescription:   "Project-specific agent guidance policy",
		objects.FieldKeyCategory:      "agent_guidance",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyBody:          "Follow project conventions.",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), sec, customPolicy))

	personaID := "PER-CUSTOM-3692"
	persona := map[string]any{
		objects.FieldKeyID:                    personaID,
		objects.FieldKeyKind:                  objects.KindPersona,
		objects.FieldKeyTitle:                 "Custom Policy Persona",
		objects.FieldKeyDescription:           "Persona with a bound custom policy",
		objects.FieldKeyRole:                  "software_engineer",
		objects.FieldKeyStatus:                objects.ObjectStatusApproved,
		objects.FieldKeyInteractionPolicyRefs: []any{customPolicyID},
		objects.FieldKeySchemaVersion:         objects.DefaultSchemaVersion,
	}
	require.NoError(t, provider.Create(pkgctx.WithPromoteOnCreate(ctx), sec, persona))

	// Operational Dynamic Proof: idle event falls back to catalog default instead of matched: false.
	outIdle, err := executeAgentCommand(t, tempDir, provider, "guiding-step", "--event", "idle", "--persona-ref", personaID)
	require.NoError(t, err)
	assert.Contains(t, outIdle, "matched: true")
	assert.Contains(t, outIdle, "event: idle")
	assert.Contains(t, outIdle, "policy_id: "+interactionpolicy.PolicyTPMProcessAdmin)
	assert.Contains(t, outIdle, "guiding_step:")

	// Operational Dynamic Proof: shell-classified event also preserves catalog default.
	outTest, err := executeAgentCommand(t, tempDir, provider, "guiding-step", "--shell", "go test ./pkg/foo", "--persona-ref", personaID)
	require.NoError(t, err)
	assert.Contains(t, outTest, "matched: true")
	assert.Contains(t, outTest, "event: go_test")
	assert.Contains(t, outTest, "policy_id: "+interactionpolicy.PolicyAdminMembrane)

	// Negative Adversarial Boundary: unknown event remains unmatched even with custom policy bound.
	outUnknown, err := executeAgentCommand(t, tempDir, provider, "guiding-step", "--event", "unknown_event_3692", "--persona-ref", personaID)
	require.NoError(t, err)
	assert.Contains(t, outUnknown, "matched: false")
}
