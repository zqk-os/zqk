package agentfeed

import (
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFeedDelegation_AppendAndVerifyDelegateIdentity(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, ".zqk", "lite"), 0o755))
	require.NoError(t, datacell.WriteAgentChatChannelConfig(root, datacell.AgentChatChannelConfig{
		Enabled:      true,
		DeliveryMode: datacell.DeliveryModeNotify,
		FeedID:       "feed-test-delegation",
	}))

	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	signer, err := guard.NewCapabilityGrantSigner("", "operator-alice", priv)
	require.NoError(t, err)
	_, err = guard.RegisterTrustAnchor(root, "", hex.EncodeToString(pub), "op", "operator-alice")
	require.NoError(t, err)

	store, err := guard.NewDelegationGrantStore(root)
	require.NoError(t, err)
	grant, err := store.IssueDelegationGrant(guard.IssueDelegationGrantRequest{
		Delegator:                 "operator-alice",
		DelegateSeat:              "peer-coord-1",
		AllowedInstructionClasses: []string{"steering", "handoff"},
		Exclusions:                []string{"deploy"},
		ExpiresIn:                 time.Hour,
	}, signer)
	require.NoError(t, err)

	// Authorized delegate seat can append with delegation_id.
	res, err := AppendEvent(AppendEventInput{
		ProjectRoot:      root,
		Message:          "Proceed with Plan 394 verification",
		AgentID:          "peer-coord-1",
		ToAgentID:        "peer-worker-1",
		Sender:           FeedSenderHumanSteer,
		EventType:        FeedEventTypeSteering,
		DelegationID:     grant.ID,
		InstructionClass: "steering",
	})
	require.NoError(t, err)
	assert.Equal(t, grant.ID, res.Event[JSONFieldDelegationID])

	// Receiving seat verifies the feed event by event_id.
	ver, err := VerifyFeedEventIDDelegation(root, res.EventID)
	require.NoError(t, err)
	assert.True(t, ver.Valid)
	assert.Equal(t, grant.ID, ver.Grant.ID)

	// Spoofed sender seat attempting to use the delegation_id fails fail-closed.
	_, err = AppendEvent(AppendEventInput{
		ProjectRoot:      root,
		Message:          "Spoofed instruction",
		AgentID:          "rogue-seat",
		ToAgentID:        "peer-worker-1",
		Sender:           FeedSenderHumanSteer,
		EventType:        FeedEventTypeSteering,
		DelegationID:     grant.ID,
		InstructionClass: "steering",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not match delegate")

	// Excluded instruction class fails fail-closed.
	_, err = AppendEvent(AppendEventInput{
		ProjectRoot:      root,
		Message:          "Deploy now",
		AgentID:          "peer-coord-1",
		ToAgentID:        "peer-worker-1",
		Sender:           FeedSenderHumanSteer,
		EventType:        FeedEventTypeSteering,
		DelegationID:     grant.ID,
		InstructionClass: "deploy",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "explicitly excluded")

	// Tampered/forged feed event on disk fails VerifyFeedEventDelegation.
	forged := map[string]any{
		JSONFieldEventID:      "AFE-forged",
		JSONFieldAgentID:      "rogue-seat",
		JSONFieldDelegationID: grant.ID,
		JSONFieldMessage:      "Forged",
	}
	_, err = VerifyFeedEventDelegation(root, forged)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not match delegate")
}
