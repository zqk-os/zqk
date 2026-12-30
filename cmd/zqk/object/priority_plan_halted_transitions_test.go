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

func setupHaltedPlanTest(t *testing.T, planID, status string) (string, storage.ObjectStorageProvider, func() string) {
	t.Helper()

	tempDir, provider := setupRequirementsTestStorage(t)
	seedPriorityPlanForHaltedTest(t, provider, planID, status)

	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	readStatus := func() string {
		t.Helper()
		got, err := provider.Read(ctx, secCtx, planID)
		require.NoError(t, err)
		return objects.GetString(got, objects.FieldKeyStatus)
	}
	return tempDir, provider, readStatus
}

func TestPriorityPlanHaltedTransitions_GH3712(t *testing.T) {
	t.Run("in_progress_to_blocked_and_paused_and_back", func(t *testing.T) {
		planID := "PRI-3712-INPROG"
		tempDir, provider, readStatus := setupHaltedPlanTest(t, planID, objects.ObjectStatusInProgress)

		// Operational Dynamic Proof: demote in_progress -> blocked
		out, err := executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusBlocked)
		require.NoError(t, err, "demote to blocked failed: %s", out)
		assert.Equal(t, objects.ObjectStatusBlocked, readStatus())

		// Dry-run promote blocked -> in_progress
		out, err = executeObjectCommand(t, tempDir, provider, "promote", planID, "--dry-run", "--to", objects.ObjectStatusInProgress)
		require.NoError(t, err, "dry-run promote from blocked failed: %s", out)

		// Promote blocked -> in_progress
		out, err = executeObjectCommand(t, tempDir, provider, "promote", planID, "--to", objects.ObjectStatusInProgress)
		require.NoError(t, err, "promote from blocked to in_progress failed: %s", out)
		assert.Equal(t, objects.ObjectStatusInProgress, readStatus())

		// Demote in_progress -> paused
		out, err = executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusPaused)
		require.NoError(t, err, "demote to paused failed: %s", out)
		assert.Equal(t, objects.ObjectStatusPaused, readStatus())

		// Promote paused -> in_progress
		out, err = executeObjectCommand(t, tempDir, provider, "promote", planID)
		require.NoError(t, err, "promote from paused failed: %s", out)
		assert.Equal(t, objects.ObjectStatusInProgress, readStatus())
	})

	t.Run("negative_adversarial_boundaries_from_in_progress", func(t *testing.T) {
		planID := "PRI-3712-NEG"
		tempDir, provider, readStatus := setupHaltedPlanTest(t, planID, objects.ObjectStatusInProgress)

		// Cannot demote in_progress -> active (check valve)
		_, err := executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusActive)
		require.Error(t, err)

		// Cannot demote in_progress -> bogus status
		_, err = executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", "nonexistent")
		require.Error(t, err)

		// Bare demote without --to does not silently pick blocked or paused
		_, err = executeObjectCommand(t, tempDir, provider, "demote", planID)
		require.Error(t, err)

		assert.Equal(t, objects.ObjectStatusInProgress, readStatus())
	})

	t.Run("active_to_paused_via_demote_GH3689", func(t *testing.T) {
		planID := "PRI-3689-ACTIVE-DEMOTE"
		tempDir, provider, readStatus := setupHaltedPlanTest(t, planID, objects.ObjectStatusActive)

		out, err := executeObjectCommand(t, tempDir, provider, "requirements", planID, "--to", objects.ObjectStatusPaused)
		require.NoError(t, err, "requirements --to paused failed: %s", out)

		out, err = executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusPaused)
		require.NoError(t, err, "demote active -> paused failed: %s", out)
		assert.Equal(t, objects.ObjectStatusPaused, readStatus())

		out, err = executeObjectCommand(t, tempDir, provider, "promote", planID)
		require.NoError(t, err, "promote paused -> in_progress failed: %s", out)
		assert.Equal(t, objects.ObjectStatusInProgress, readStatus())
	})

	t.Run("active_to_paused_via_promote_GH3689", func(t *testing.T) {
		planID := "PRI-3689-ACTIVE-PROMOTE"
		tempDir, provider, readStatus := setupHaltedPlanTest(t, planID, objects.ObjectStatusActive)

		out, err := executeObjectCommand(t, tempDir, provider, "promote", planID, "--to", objects.ObjectStatusPaused)
		require.NoError(t, err, "promote active -> paused failed: %s", out)
		assert.Equal(t, objects.ObjectStatusPaused, readStatus())
	})

	t.Run("active_to_blocked_via_demote_GH3689", func(t *testing.T) {
		planID := "PRI-3689-ACTIVE-BLOCKED"
		tempDir, provider, readStatus := setupHaltedPlanTest(t, planID, objects.ObjectStatusActive)

		out, err := executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusBlocked)
		require.NoError(t, err, "demote active -> blocked failed: %s", out)
		assert.Equal(t, objects.ObjectStatusBlocked, readStatus())
	})
}
