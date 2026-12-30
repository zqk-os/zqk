package object

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func seedPriorityPlanForHaltedTest(t *testing.T, provider storage.ObjectStorageProvider, planID, status string) {
	t.Helper()

	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	skillID := "ASK-3712-" + planID
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            skillID,
		objects.FieldKeyKind:          objects.KindAgentSkill,
		objects.FieldKeyTitle:         "Test Agent Skill",
		objects.FieldKeyDescription:   "Skill seeded for GH-3712 priority_plan test.",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusApproved)

	personaID := "PER-3712-" + planID
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:             personaID,
		objects.FieldKeyKind:           objects.KindPersona,
		objects.FieldKeyTitle:          "Test Persona",
		objects.FieldKeyDescription:    "Persona seeded for GH-3712 priority_plan test.",
		objects.FieldKeyStatus:         objects.ObjectStatusApproved,
		objects.FieldKeyRole:           "engineer",
		objects.FieldKeyAgentSkillRefs: []any{skillID},
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
	}, objects.ObjectStatusApproved)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            planID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Priority Plan Halted Transitions Test",
		objects.FieldKeyDescription:   "Plan seeded for GH-3712 blocked/paused transition tests.",
		objects.FieldKeyStatus:        status,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyPersonaRefs:   []any{personaID},
	}, status)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-3712-CHILD-" + planID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Linked In-Progress BLI",
		objects.FieldKeyDescription:     "In-progress child BLI for GH-3712 priority_plan test.",
		objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyPriorityPlanRef: planID,
	}, objects.ObjectStatusInProgress)
}

func TestPriorityPlanHaltedTransitions_GH3712(t *testing.T) {
	t.Run("in_progress_to_blocked_and_paused_and_back", func(t *testing.T) {
		tempDir, provider := setupRequirementsTestStorage(t)
		planID := "PRI-3712-INPROG"
		seedPriorityPlanForHaltedTest(t, provider, planID, objects.ObjectStatusInProgress)

		ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
		secCtx := pkgctx.NewSystemSecurityContext()

		// Operational Dynamic Proof: demote in_progress -> blocked
		out, err := executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusBlocked)
		require.NoError(t, err, "demote to blocked failed: %s", out)
		got, err := provider.Read(ctx, secCtx, planID)
		require.NoError(t, err)
		assert.Equal(t, objects.ObjectStatusBlocked, objects.GetString(got, objects.FieldKeyStatus))

		// Dry-run promote blocked -> in_progress
		out, err = executeObjectCommand(t, tempDir, provider, "promote", planID, "--dry-run", "--to", objects.ObjectStatusInProgress)
		require.NoError(t, err, "dry-run promote from blocked failed: %s", out)

		// Promote blocked -> in_progress
		out, err = executeObjectCommand(t, tempDir, provider, "promote", planID, "--to", objects.ObjectStatusInProgress)
		require.NoError(t, err, "promote from blocked to in_progress failed: %s", out)
		got, err = provider.Read(ctx, secCtx, planID)
		require.NoError(t, err)
		assert.Equal(t, objects.ObjectStatusInProgress, objects.GetString(got, objects.FieldKeyStatus))

		// Demote in_progress -> paused
		out, err = executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusPaused)
		require.NoError(t, err, "demote to paused failed: %s", out)
		got, err = provider.Read(ctx, secCtx, planID)
		require.NoError(t, err)
		assert.Equal(t, objects.ObjectStatusPaused, objects.GetString(got, objects.FieldKeyStatus))

		// Promote paused -> in_progress
		out, err = executeObjectCommand(t, tempDir, provider, "promote", planID)
		require.NoError(t, err, "promote from paused failed: %s", out)
		got, err = provider.Read(ctx, secCtx, planID)
		require.NoError(t, err)
		assert.Equal(t, objects.ObjectStatusInProgress, objects.GetString(got, objects.FieldKeyStatus))
	})

	t.Run("negative_adversarial_boundaries_from_in_progress", func(t *testing.T) {
		tempDir, provider := setupRequirementsTestStorage(t)
		planID := "PRI-3712-NEG"
		seedPriorityPlanForHaltedTest(t, provider, planID, objects.ObjectStatusInProgress)

		ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
		secCtx := pkgctx.NewSystemSecurityContext()

		// Cannot demote in_progress -> active (check valve)
		_, err := executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusActive)
		require.Error(t, err)

		// Cannot demote in_progress -> bogus status
		_, err = executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", "nonexistent")
		require.Error(t, err)

		// Bare demote without --to does not silently pick blocked or paused
		_, err = executeObjectCommand(t, tempDir, provider, "demote", planID)
		require.Error(t, err)

		got, readErr := provider.Read(ctx, secCtx, planID)
		require.NoError(t, readErr)
		assert.Equal(t, objects.ObjectStatusInProgress, objects.GetString(got, objects.FieldKeyStatus))
	})
}
