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

func newSignedTransferTDE(t *testing.T, signer crypto.Signer, id string, payload any) *policy.TrustDomainEnvelope {
	t.Helper()
	env := &policy.TrustDomainEnvelope{
		ID:                id,
		Scope:             "cell_transfer",
		AllowedNamespaces: []string{"*"},
		MaxRuntimeSeconds: 30,
		MCPPermissions:    []string{"cell:transfer"},
		Neurological: &policy.NeurologicalGovernance{
			Confidence:     0.99,
			DecisionBranch: "core_mesh_transfer",
		},
		Payload: payload,
	}
	require.NoError(t, env.Sign(signer))
	return env
}

func TestP2PTransferProtocol_HandleTransferErrorBoundaries(t *testing.T) {
	t.Parallel()

	signer, err := crypto.GenerateKeypair()
	require.NoError(t, err)

	proto := NewP2PTransferProtocol(nil, nil)
	ctx := context.Background()
	validPayload := map[string]any{"root_hash": "expected-root-hash"}

	cases := []struct {
		name       string
		payload    map[string]any
		wantSubstr string
	}{
		{
			name:       "missing TDE envelope",
			payload:    map[string]any{},
			wantSubstr: "missing TDE envelope",
		},
		{
			name:       "unmarshalable TDE format",
			payload:    map[string]any{"tde_envelope": make(chan int)},
			wantSubstr: "Invalid TDE format",
		},
		{
			name:       "wrong TDE JSON structure",
			payload:    map[string]any{"tde_envelope": "not-an-object"},
			wantSubstr: "Failed to parse TDE",
		},
		{
			name: "non-map TDE payload rejected",
			payload: map[string]any{
				"tde_envelope": newSignedTransferTDE(t, signer, "TDE-1", "plain-string-not-map"),
			},
			wantSubstr: "Invalid TDE payload format",
		},
		{
			name: "missing cell data",
			payload: map[string]any{
				"tde_envelope": newSignedTransferTDE(t, signer, "TDE-2", validPayload),
			},
			wantSubstr: "missing cell data",
		},
		{
			name: "unmarshalable cell format",
			payload: map[string]any{
				"tde_envelope": newSignedTransferTDE(t, signer, "TDE-2", validPayload),
				"cell":         make(chan int),
			},
			wantSubstr: "Invalid cell format",
		},
		{
			name: "unparseable cell structure",
			payload: map[string]any{
				"tde_envelope": newSignedTransferTDE(t, signer, "TDE-2", validPayload),
				"cell":         "not-a-cell-object",
			},
			wantSubstr: "Failed to parse cell",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := proto.HandleTransfer(ctx, infrastructure.Event{Payload: tc.payload})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantSubstr)
		})
	}
}
