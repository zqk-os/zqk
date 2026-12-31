package feed

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/guard"
)

func TestFeedCLI_SteerWithDelegationAndVerifyDelegation(t *testing.T) {
	tempDir, provider, cleanup := initFeedTestHarness(t)
	defer cleanup()

	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	signer, err := guard.NewCapabilityGrantSigner("", "operator-alice", priv)
	require.NoError(t, err)
	_, err = guard.RegisterTrustAnchor(tempDir, "", hex.EncodeToString(pub), "op", "operator-alice")
	require.NoError(t, err)

	store, err := guard.NewDelegationGrantStore(tempDir)
	require.NoError(t, err)
	grant, err := store.IssueDelegationGrant(guard.IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "SEAT-001",
		AllowedInstructionClasses: []string{"steering"},
		ExpiresIn:                 time.Hour,
	}, signer)
	require.NoError(t, err)

	out, err := executeFeedCommand(
		t,
		tempDir,
		provider,
		"steer",
		"--agent-id", "SEAT-001",
		"--to-agent-id", "SEAT-002",
		"--message", "Delegated instruction from SEAT-001",
		"--await-peer-ack",
		"--no-wake",
		"--delegation-id", grant.ID,
		"--instruction-class", "steering",
		"--format", "json",
	)
	require.NoError(t, err, "out: %s", out)

	var steerMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &steerMap))
	eventID, _ := steerMap["event_id"].(string)
	require.NotEmpty(t, eventID)

	verOut, err := executeFeedCommand(
		t,
		tempDir,
		provider,
		"verify-delegation",
		eventID,
		"--json",
	)
	require.NoError(t, err, "out: %s", verOut)

	var verRes guard.DelegationVerificationResult
	require.NoError(t, json.Unmarshal([]byte(verOut), &verRes))
	assert.True(t, verRes.Valid)
	assert.Equal(t, grant.ID, verRes.Grant.ID)
	assert.Equal(t, "SEAT-001", verRes.Grant.DelegateSeat)
}
