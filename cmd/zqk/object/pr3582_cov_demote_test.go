package object

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	pr3582PersonaID  = "PER-PR3582-DEMOTE"
	pr3582SkillID    = "ASK-PR3582-DEMOTE"
	pr3582TerminalID = "REQ-PR3582-TERMINAL"
)

func pr3582SeedImplementedPersona(t *testing.T, provider storage.ObjectStorageProvider) {
	t.Helper()
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()
	fieldRegistry := objects.GetGlobalFieldRegistry()
	require.NoError(t, fieldRegistry.LoadFields())
	seed := func(kind, id, status string, extra map[string]any) {
		fields, err := fieldRegistry.GetFieldsForKind(kind)
		require.NoError(t, err)
		obj := createTestObject(kind, id, fields, 0)
		obj[objects.FieldKeyStatus] = status
		for k, v := range extra {
			obj[k] = v
		}
		storage.CreateCASVisible(t, provider, ctx, secCtx, obj, status)
	}
	seed(objects.KindAgentSkill, pr3582SkillID, objects.ObjectStatusApproved, nil)
	seed(objects.KindPersona, pr3582PersonaID, objects.ObjectStatusImplemented, map[string]any{objects.FieldKeyAgentSkillRefs: []any{pr3582SkillID}})
}

func pr3582ReadStatus(t *testing.T, provider storage.ObjectStorageProvider, id string) string {
	t.Helper()
	obj, err := provider.Read(storage.WithCLIOperation(pkgctx.NewSystemContext()), pkgctx.NewSystemSecurityContext(), id)
	require.NoError(t, err)
	return objects.GetString(obj, objects.FieldKeyStatus)
}

func TestObjectDemoteDryRun_PersonaPreviewsDefaultExplicitAndNoopPlans(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	pr3582SeedImplementedPersona(t, provider)

	out, err := executeObjectCommand(t, tempDir, provider, "demote", pr3582PersonaID, "--dry-run")
	require.NoError(t, err, out)
	assert.Contains(t, out, "[READY] "+pr3582PersonaID)
	assert.Contains(t, out, "implemented -> approved")

	out, err = executeObjectCommand(t, tempDir, provider, "demote", pr3582PersonaID, "--to", objects.ObjectStatusProposed, "--dry-run")
	require.NoError(t, err, out)
	assert.Contains(t, out, "implemented -> approved -> proposed", "an explicit target previews every downward hop")

	out, err = executeObjectCommand(t, tempDir, provider, "demote", pr3582PersonaID, "--to", objects.ObjectStatusImplemented, "--dry-run")
	require.NoError(t, err, out)
	assert.Contains(t, out, "[NOOP]  "+pr3582PersonaID)
	assert.Equal(t, objects.ObjectStatusImplemented, pr3582ReadStatus(t, provider, pr3582PersonaID), "dry-run must not mutate storage")
}

func TestObjectDemote_PersonaExplicitTargetWalksEveryHop(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	pr3582SeedImplementedPersona(t, provider)

	out, err := executeObjectCommand(t, tempDir, provider, "demote", pr3582PersonaID, "--to", objects.ObjectStatusImplemented)
	require.NoError(t, err, out)
	assert.Contains(t, out, "is already at")
	assert.Equal(t, objects.ObjectStatusImplemented, pr3582ReadStatus(t, provider, pr3582PersonaID))

	out, err = executeObjectCommand(t, tempDir, provider, "demote", pr3582PersonaID, "--to", objects.ObjectStatusProposed)
	require.NoError(t, err, out)
	assert.Contains(t, out, "Demoted "+pr3582PersonaID)
	assert.Equal(t, objects.ObjectStatusProposed, pr3582ReadStatus(t, provider, pr3582PersonaID))
}

func TestObjectDemoteDryRun_TerminalSourceWithoutReasonIsBlocked(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	seedCompleteRequirementForDemoteTest(t, provider, pr3582TerminalID)

	out, err := executeObjectCommand(t, tempDir, provider, "demote", pr3582TerminalID, "--dry-run")
	require.NoError(t, err, "a dry-run reports blockers instead of failing: %s", out)
	assert.Contains(t, out, "[BLOCKED] "+pr3582TerminalID)
	assert.Contains(t, out, "requires explicit --to")

	out, err = executeObjectCommand(t, tempDir, provider, "demote", pr3582TerminalID, "--to", objects.ObjectStatusActive, "--dry-run")
	require.NoError(t, err, out)
	assert.Contains(t, out, "[BLOCKED] "+pr3582TerminalID)
	assert.Contains(t, out, "requires --reason")
	assert.Equal(t, objects.ObjectStatusComplete, pr3582ReadStatus(t, provider, pr3582TerminalID))
}

func TestRunDemote_ReportsUnreadableFlags(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	for flagName, register := range map[string]func(*cobra.Command){
		demoteFlagTo: func(*cobra.Command) {},
		demoteFlagReason: func(c *cobra.Command) {
			c.Flags().String(demoteFlagTo, "", "")
		},
		demoteFlagReverse: func(c *cobra.Command) {
			c.Flags().String(demoteFlagTo, "", "")
			c.Flags().String(demoteFlagReason, "", "")
		},
		demoteFlagDryRun: func(c *cobra.Command) {
			c.Flags().String(demoteFlagTo, "", "")
			c.Flags().String(demoteFlagReason, "", "")
			c.Flags().Bool(demoteFlagReverse, false, "")
		},
	} {
		cmd := &cobra.Command{Use: "demote"}
		register(cmd)
		cmd.SetContext(setTestCLIContext(t, cmd, tempDir, provider))
		err := runDemote(cmd, []string{pr3582PersonaID})
		require.Error(t, err, flagName)
		assert.Contains(t, err.Error(), "read --"+flagName+" flag", flagName)
	}
}
