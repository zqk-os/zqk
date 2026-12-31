package whatsnext

import (
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/guard"
)

func TestLoadSeatDelegations_ShowsApplicableVerifiedAuthority(t *testing.T) {
	root := t.TempDir()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	signer, err := guard.NewCapabilityGrantSigner("", "operator-alice", priv)
	require.NoError(t, err)
	_, err = guard.RegisterTrustAnchor(root, "", hex.EncodeToString(pub), "op", "operator-alice")
	require.NoError(t, err)

	store, err := guard.NewDelegationGrantStore(root)
	require.NoError(t, err)

	// Seat-bound delegation for peer-worker-1.
	g1, err := store.IssueDelegationGrant(guard.IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "peer-worker-1",
		AllowedInstructionClasses: []string{"steering", "review"},
		Exclusions:                []string{"deploy"},
		ExpiresIn:                 time.Hour,
	}, signer)
	require.NoError(t, err)

	// Persona-bound delegation for PER-QA.
	g2, err := store.IssueDelegationGrant(guard.IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegatePersona:           "PER-QA",
		AllowedInstructionClasses: []string{"qa_audit"},
		ExpiresIn:                 time.Hour,
	}, signer)
	require.NoError(t, err)

	// Unrelated delegation for peer-other.
	_, err = store.IssueDelegationGrant(guard.IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "peer-other",
		AllowedInstructionClasses: []string{"steering"},
		ExpiresIn:                 time.Hour,
	}, signer)
	require.NoError(t, err)

	got := LoadSeatDelegations(root, "peer-worker-1", []string{"PER-QA"})
	require.Len(t, got, 2)
	ids := []string{got[0].ID, got[1].ID}
	assert.Contains(t, ids, g1.ID)
	assert.Contains(t, ids, g2.ID)
	assert.True(t, got[0].Verified)
	assert.True(t, got[1].Verified)
}
