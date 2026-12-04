package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestSeedCommunityCapAndTpmProcessContract(t *testing.T) {
	tempDir := t.TempDir()

	require.NoError(t, bootstrap.ExtractTo(tempDir, nil, true))

	createdPols, err := SeedDefaultPolicyPack(tempDir, nil)
	require.NoError(t, err)
	assert.Greater(t, createdPols, 0)

	createdPrompts, err := SeedDefaultPromptTemplatesPack(tempDir, nil)
	require.NoError(t, err)
	assert.Equal(t, 9, createdPrompts)

	ctx := pkgctx.NewSystemContext()
	sp, secCtx, err := initSeedingStorage(ctx, tempDir, "verify cap/tpm contract")
	require.NoError(t, err)

	requiredPolicies := []string{
		"POL-AGENT-THREE-PLAN-RUNWAY-001",
		interactionpolicy.PolicyTPMGroomAhead,
		interactionpolicy.PolicyTPMProcessAdmin,
		interactionpolicy.PolicyCAPProductAlignment,
		interactionpolicy.PolicyTPMTracePipeline,
		"POL-AGENT-ORCH-HOURGLASS-001",
		"POL-CODE-BRANCH-001",
		"POL-WORKFLOW-002",
		"POL-WORKFLOW-003",
	}
	// Also verify every policy ID emitted by community whats-next ambience events resolves cleanly.
	whatsNextEvents := []string{
		interactionpolicy.EventStaleBaseBlocked,
		interactionpolicy.EventInboxUnacked,
		interactionpolicy.EventPushAhead,
		interactionpolicy.EventIdle,
		interactionpolicy.EventShovelReadyEmpty,
		interactionpolicy.EventStratplanAhead,
	}
	seenPolicy := make(map[string]bool, len(requiredPolicies))
	for _, polID := range requiredPolicies {
		seenPolicy[polID] = true
	}
	for _, ev := range whatsNextEvents {
		evalRes := interactionpolicy.Evaluate(nil, ev)
		if evalRes.Matched && evalRes.Step != nil && evalRes.Step.PolicyID != "" && !seenPolicy[evalRes.Step.PolicyID] {
			requiredPolicies = append(requiredPolicies, evalRes.Step.PolicyID)
			seenPolicy[evalRes.Step.PolicyID] = true
		}
	}

	val := validation.NewGoValidator()
	for _, polID := range requiredPolicies {
		obj, rerr := sp.Read(ctx, secCtx, polID)
		require.NoError(t, rerr, "expected seeded community policy %s to resolve via object get", polID)
		require.NotNil(t, obj, "expected seeded community policy %s to be non-nil", polID)

		vres, verr := val.Validate(ctx, obj, objects.KindPolicy, &validation.ValidationOptions{
			ProjectRoot:           tempDir,
			ValidateSemanticTypes: true,
		})
		require.NoError(t, verr, "validator error for policy %s", polID)
		assert.True(t, vres.IsValid, "expected 0 validation violations for policy %s, got errors: %+v", polID, vres.Errors)
		assert.Empty(t, vres.Errors, "expected 0 validation errors for policy %s", polID)
	}

	requiredPrompts := []string{
		agentprompt.CapStagePreambleTemplateID,
		agentprompt.CapStagePlanningTemplateID,
		agentprompt.CapStageDesignTemplateID,
		agentprompt.CapStageGroomingTemplateID,
		agentprompt.CapStageOrchestratingTemplateID,
		agentprompt.CapStageReviewTemplateID,
		agentprompt.CapStageMetricsTemplateID,
		agentprompt.CapStageSelfImprovementTemplateID,
		agentprompt.CapStageSentinelStageTemplateID,
	}
	for _, tmplID := range requiredPrompts {
		obj, rerr := sp.Read(ctx, secCtx, tmplID)
		require.NoError(t, rerr, "prompt_template %s", tmplID)
		require.NotNil(t, obj, "expected seeded prompt_template %s", tmplID)
	}

	// Idempotency: re-seeding creates 0 duplicates.
	againPols, err := SeedDefaultPolicyPack(tempDir, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, againPols)

	againPrompts, err := SeedDefaultPromptTemplatesPack(tempDir, nil)
	require.NoError(t, err)
	assert.Equal(t, 0, againPrompts)
}
