package object

import (
	stdctx "context"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestUpdateOverride_NonTTYWithDelegationGrantAppliesAndAudits_3809(t *testing.T) {
	useNonTTYStdinForOverride(t)
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	seat := "seat-object-override-3809"
	t.Setenv(zqkenv.AgentID().Name(), seat)

	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	signer, err := guard.NewCapabilityGrantSigner("", "operator-alice", priv)
	require.NoError(t, err)
	_, err = guard.RegisterTrustAnchor(tempDir, "", hex.EncodeToString(pub), "primary-operator", "operator-alice")
	require.NoError(t, err)
	dStore, err := guard.NewDelegationGrantStore(tempDir)
	require.NoError(t, err)
	grant, err := dStore.IssueDelegationGrant(guard.IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              seat,
		AllowedInstructionClasses: []string{"lifecycle:override"},
		Reason:                    "Authorize agent override in integration test",
		ExpiresIn:                 time.Hour,
		Now:                       time.Now().UTC(),
	}, signer)
	require.NoError(t, err)

	targetID := "PRI-OVR-3809"
	planObj := map[string]any{
		objects.FieldKeyID:            targetID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Override Test Plan",
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, planObj, objects.ObjectStatusOriginated)
	debtBefore := countTechnicalDebt(t, tempDir, provider, secCtx)

	reason := "Operator delegated override authority to advance plan during sprint"
	out, err := executeObjectCommand(t, tempDir, provider,
		"update", targetID,
		"--field", "status=in_progress",
		"--override",
		"--reason-code", reason,
	)
	require.NoError(t, err, "authorized non-interactive override must succeed; output: %s", out)

	updated, err := provider.Read(stdctx.Background(), secCtx, targetID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusInProgress, objects.GetString(updated, objects.FieldKeyStatus))

	require.Equal(t, debtBefore+1, countTechnicalDebt(t, tempDir, provider, secCtx), "exactly one technical_debt must be recorded")
	debt := technicalDebtNaming(t, tempDir, provider, secCtx, targetID)
	require.NotNil(t, debt)
	debtText := objects.GetString(debt, objects.FieldKeyTitle) + " " + objects.GetString(debt, objects.FieldKeyDescription)
	assert.Contains(t, debtText, "applied")
	assert.NotContains(t, strings.ToLower(debtText), "blocked")

	entries, err := guard.ReadJournalEntries(tempDir)
	require.NoError(t, err)
	var found bool
	for _, entry := range entries {
		if entry["event_type"] == "guard_override" && entry["seat"] == seat && entry["grant_id"] == grant.ID {
			found = true
			break
		}
	}
	assert.True(t, found, "expected guard_override audit journal entry naming seat %q and grant %q", seat, grant.ID)
}
