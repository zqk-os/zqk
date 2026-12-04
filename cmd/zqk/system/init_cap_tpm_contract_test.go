package system

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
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
		"POL-AGENT-TPM-GROOM-AHEAD-001",
		"POL-AGENT-TPM-PROCESS-ADMIN-001",
		"POL-AGENT-ORCH-HOURGLASS-001",
		"POL-CODE-BRANCH-001",
		"POL-WORKFLOW-002",
	}
	for _, polID := range requiredPolicies {
		exists, eerr := sp.Exists(ctx, secCtx, polID)
		require.NoError(t, eerr, "policy %s", polID)
		assert.True(t, exists, "expected seeded community policy %s to exist", polID)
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
