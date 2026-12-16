package system

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

func TestSeedCommunityCapAndTpmProcessContract(t *testing.T) {
	tempDir := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tempDir, nil)

	require.NoError(t, bootstrap.ExtractTo(tempDir, nil, true))

	createdPols, err := SeedDefaultPolicyPack(tempDir, nil)
	require.NoError(t, err)
	assert.Greater(t, createdPols, 0)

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
		agentprompt.BootTPMOrchestratorTemplateID,
		agentprompt.FanoutSubagentWorkerTemplateID,
	}

	createdPrompts, err := SeedDefaultPromptTemplatesPack(tempDir, nil)
	require.NoError(t, err)
	assert.Equal(t, len(requiredPrompts), createdPrompts)

	ctx := pkgctx.NewSystemContext()
	sp, secCtx, err := initSeedingStorage(ctx, tempDir, "verify cap/tpm contract")
	require.NoError(t, err)
	defer func() { _ = sp.Shutdown(ctx) }()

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

// Regression (#2711): every default policy YAML template, embedded fallback
// template, and seeded policy object must have a non-empty description.
func TestSeedDefaultPolicyPack_AllPoliciesHaveDescriptions(t *testing.T) {
	// 1. Embedded fallback templates
	for _, tmpl := range embeddedDefaultPolicyTemplates() {
		title := objects.GetString(tmpl, objects.FieldKeyTitle)
		desc := strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeyDescription))
		assert.NotEmpty(t, desc, "embedded default policy %q must have a non-empty description", title)
	}

	// 2. Seeded policies from scripts/default_policies via bootstrap
	tempDir := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tempDir, nil)
	require.NoError(t, bootstrap.ExtractTo(tempDir, nil, true))

	templates, err := loadDefaultPolicyTemplates(tempDir)
	require.NoError(t, err)
	require.NotEmpty(t, templates)
	for _, tmpl := range templates {
		title := objects.GetString(tmpl, objects.FieldKeyTitle)
		desc := strings.TrimSpace(objects.GetString(tmpl, objects.FieldKeyDescription))
		assert.NotEmpty(t, desc, "default policy template %q must have a non-empty description", title)
	}

	createdPols, err := SeedDefaultPolicyPack(tempDir, nil)
	require.NoError(t, err)
	require.Greater(t, createdPols, 0)

	ctx := pkgctx.NewSystemContext()
	sp, secCtx, err := initSeedingStorage(ctx, tempDir, "verify policy descriptions")
	require.NoError(t, err)
	defer func() { _ = sp.Shutdown(ctx) }()

	listRes, err := sp.List(ctx, secCtx, pkgctx.NewStorageContext(), storage.ListFilter{Kind: objects.KindPolicy})
	require.NoError(t, err)
	require.NotNil(t, listRes)
	require.NotEmpty(t, listRes.Objects)
	for _, obj := range listRes.Objects {
		id := objects.GetString(obj, objects.FieldKeyID)
		title := objects.GetString(obj, objects.FieldKeyTitle)
		desc := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyDescription))
		assert.NotEmpty(t, desc, "seeded default policy %s (%q) must have a non-empty description", id, title)
	}
}

// Regression (#2738): every policy ID cited by `zqk matrix dimensions` must resolve
// to a valid active policy object in a freshly initialized project.
func TestSeedDefaultPolicyPack_MatrixDimensionPoliciesResolve_GH2738(t *testing.T) {
	tempDir := t.TempDir()
	testkit.RegisterTempProjectTeardown(t, tempDir, nil)

	require.NoError(t, bootstrap.ExtractTo(tempDir, nil, true))

	createdPols, err := SeedDefaultPolicyPack(tempDir, nil)
	require.NoError(t, err)
	require.Greater(t, createdPols, 0)

	ctx := pkgctx.NewSystemContext()
	sp, secCtx, err := initSeedingStorage(ctx, tempDir, "verify matrix dimension policies")
	require.NoError(t, err)
	defer func() { _ = sp.Shutdown(ctx) }()

	dims := matrix.DefaultDimensions()
	require.NotEmpty(t, dims)

	val := validation.NewGoValidator()
	for _, dim := range dims {
		require.NotEmpty(t, dim.PolicyID, "dimension %s must declare a policy ID", dim.Code)
		obj, rerr := sp.Read(ctx, secCtx, dim.PolicyID)
		require.NoError(t, rerr, "expected matrix dimension %s policy %s to resolve via object get", dim.Code, dim.PolicyID)
		require.NotNil(t, obj, "expected matrix dimension %s policy %s to be non-nil", dim.Code, dim.PolicyID)
		assert.Equal(t, objects.KindPolicy, objects.GetString(obj, objects.FieldKeyKind))
		assert.Equal(t, objects.ObjectStatusActive, objects.GetString(obj, objects.FieldKeyStatus))
		assert.NotEmpty(t, strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle)))
		assert.NotEmpty(t, strings.TrimSpace(objects.GetString(obj, objects.FieldKeyDescription)))
		assert.NotEmpty(t, strings.TrimSpace(objects.GetString(obj, objects.FieldKeyBody)))

		vres, verr := val.Validate(ctx, obj, objects.KindPolicy, &validation.ValidationOptions{
			ProjectRoot:           tempDir,
			ValidateSemanticTypes: true,
		})
		require.NoError(t, verr, "validator error for policy %s", dim.PolicyID)
		assert.True(t, vres.IsValid, "expected 0 validation violations for policy %s, got errors: %+v", dim.PolicyID, vres.Errors)
		assert.Empty(t, vres.Errors, "expected 0 validation errors for policy %s", dim.PolicyID)
	}
}
