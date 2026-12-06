package policy

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
)

type failingSigner struct{}

func (failingSigner) Sign([]byte) (string, error) { return "", errors.New("signer unavailable") }
func (failingSigner) PublicKey() string           { return "unused-pub" }

func TestTrustDomainEnvelope_HashSignVerify_EdgeCases(t *testing.T) {
	t.Run("Hash returns error on unmarshalable payload", func(t *testing.T) {
		tde := &TrustDomainEnvelope{Payload: make(chan int)}
		_, err := tde.Hash()
		require.Error(t, err)
	})

	t.Run("Sign propagates Hash error and Signer error", func(t *testing.T) {
		badPayload := &TrustDomainEnvelope{Payload: make(chan int)}
		require.Error(t, badPayload.Sign(failingSigner{}))

		validPayload := &TrustDomainEnvelope{ID: "tde-1", Scope: "exec"}
		err := validPayload.Sign(failingSigner{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "signer unavailable")
	})

	t.Run("Verify catches missing signature, unmarshalable payload, and verifier errors", func(t *testing.T) {
		unsigned := &TrustDomainEnvelope{ID: "tde-unsigned"}
		err := unsigned.Verify()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "lacks signature")

		unhashable := &TrustDomainEnvelope{
			Payload:   make(chan int),
			Signature: "sig",
			PublicKey: "pub",
		}
		require.Error(t, unhashable.Verify())

		badKey := &TrustDomainEnvelope{
			ID:        "tde-bad-key",
			Scope:     "exec",
			Signature: "not-valid-hex-or-sig",
			PublicKey: "not-valid-pub-key",
		}
		err = badKey.Verify()
		require.Error(t, err)
	})

	t.Run("Verify validates required schema fields after valid signature", func(t *testing.T) {
		signer, err := crypto.GenerateKeypair()
		require.NoError(t, err)

		makeSigned := func(tde *TrustDomainEnvelope) *TrustDomainEnvelope {
			require.NoError(t, tde.Sign(signer))
			return tde
		}

		noScope := makeSigned(&TrustDomainEnvelope{
			AllowedNamespaces: []string{"zqk:kernel"},
			MCPPermissions:    []string{"read"},
			Neurological:      &NeurologicalGovernance{Confidence: 0.9, DecisionBranch: "main"},
		})
		assert.Contains(t, noScope.Verify().Error(), "lacks scope")

		noNS := makeSigned(&TrustDomainEnvelope{
			Scope:          "exec",
			MCPPermissions: []string{"read"},
			Neurological:   &NeurologicalGovernance{Confidence: 0.9, DecisionBranch: "main"},
		})
		assert.Contains(t, noNS.Verify().Error(), "allowed namespace")

		noMCP := makeSigned(&TrustDomainEnvelope{
			Scope:             "exec",
			AllowedNamespaces: []string{"zqk:kernel"},
			Neurological:      &NeurologicalGovernance{Confidence: 0.9, DecisionBranch: "main"},
		})
		assert.Contains(t, noMCP.Verify().Error(), "MCP permissions")

		noNeuro := makeSigned(&TrustDomainEnvelope{
			Scope:             "exec",
			AllowedNamespaces: []string{"zqk:kernel"},
			MCPPermissions:    []string{"read"},
		})
		assert.Contains(t, noNeuro.Verify().Error(), "Neurological governance payload missing")

		lowConf := makeSigned(&TrustDomainEnvelope{
			Scope:             "exec",
			AllowedNamespaces: []string{"zqk:kernel"},
			MCPPermissions:    []string{"read"},
			Neurological:      &NeurologicalGovernance{Confidence: 0.5, DecisionBranch: "main"},
		})
		assert.Contains(t, lowConf.Verify().Error(), "confidence too low")

		noBranch := makeSigned(&TrustDomainEnvelope{
			Scope:             "exec",
			AllowedNamespaces: []string{"zqk:kernel"},
			MCPPermissions:    []string{"read"},
			Neurological:      &NeurologicalGovernance{Confidence: 0.9},
		})
		assert.Contains(t, noBranch.Verify().Error(), "DecisionBranch required")
	})
}
