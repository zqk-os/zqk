package bridge

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/policy"
)

func TestP2PTransferProtocol_HandleTransferErrorBoundaries(t *testing.T) {
	t.Parallel()

	signer, err := crypto.GenerateKeypair()
	require.NoError(t, err)

	proto := NewP2PTransferProtocol(nil, nil)
	ctx := context.Background()

	t.Run("missing TDE envelope", func(t *testing.T) {
		err := proto.HandleTransfer(ctx, infrastructure.Event{Payload: map[string]any{}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing TDE envelope")
	})

	t.Run("unmarshalable TDE format", func(t *testing.T) {
		err := proto.HandleTransfer(ctx, infrastructure.Event{
			Payload: map[string]any{"tde_envelope": make(chan int)},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Invalid TDE format")
	})

	t.Run("wrong TDE JSON structure", func(t *testing.T) {
		err := proto.HandleTransfer(ctx, infrastructure.Event{
			Payload: map[string]any{"tde_envelope": "not-an-object"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Failed to parse TDE")
	})

	t.Run("non-map TDE payload rejected", func(t *testing.T) {
		env := &policy.TrustDomainEnvelope{
			ID:                "TDE-1",
			Scope:             "cell_transfer",
			AllowedNamespaces: []string{"*"},
			MaxRuntimeSeconds: 30,
			MCPPermissions:    []string{"cell:transfer"},
			Neurological: &policy.NeurologicalGovernance{
				Confidence:     0.99,
				DecisionBranch: "core_mesh_transfer",
			},
			Payload: "plain-string-not-map",
		}
		require.NoError(t, env.Sign(signer))
		err := proto.HandleTransfer(ctx, infrastructure.Event{
			Payload: map[string]any{"tde_envelope": env},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Invalid TDE payload format")
	})

	validTDE := func(t *testing.T) *policy.TrustDomainEnvelope {
		t.Helper()
		env := &policy.TrustDomainEnvelope{
			ID:                "TDE-2",
			Scope:             "cell_transfer",
			AllowedNamespaces: []string{"*"},
			MaxRuntimeSeconds: 30,
			MCPPermissions:    []string{"cell:transfer"},
			Neurological: &policy.NeurologicalGovernance{
				Confidence:     0.99,
				DecisionBranch: "core_mesh_transfer",
			},
			Payload: map[string]any{
				"root_hash": "expected-root-hash",
			},
		}
		require.NoError(t, env.Sign(signer))
		return env
	}

	t.Run("missing cell data", func(t *testing.T) {
		err := proto.HandleTransfer(ctx, infrastructure.Event{
			Payload: map[string]any{"tde_envelope": validTDE(t)},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing cell data")
	})

	t.Run("unmarshalable cell format", func(t *testing.T) {
		err := proto.HandleTransfer(ctx, infrastructure.Event{
			Payload: map[string]any{
				"tde_envelope": validTDE(t),
				"cell":         make(chan int),
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Invalid cell format")
	})

	t.Run("unparseable cell structure", func(t *testing.T) {
		err := proto.HandleTransfer(ctx, infrastructure.Event{
			Payload: map[string]any{
				"tde_envelope": validTDE(t),
				"cell":         "not-a-cell-object",
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Failed to parse cell")
	})
}
