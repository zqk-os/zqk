package gate

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApprovalRequest_ToMapAndFromMapBranches(t *testing.T) {
	t.Parallel()
	req := &ApprovalRequest{
		ID:          "APR-map-1",
		Type:        "release",
		Target:      "v1.0.0",
		Payload:     "data",
		PayloadHash: ComputePayloadDigest([]byte("data")),
		Hash:        ComputePayloadDigest([]byte("data")),
		Status:      StatusApproved,
		Reviewer:    "alice",
		ReviewedAt:  "2026-01-01T00:00:00Z",
		Reason:      "verified",
		CreatedAt:   "2026-01-01T00:00:00Z",
		CreatedBy:   "tpm",
	}
	m := req.ToMap()
	assert.Equal(t, "Gate Approval Request: release -> v1.0.0", m["title"])
	assert.Equal(t, "alice", m["reviewer"])
	assert.Equal(t, "2026-01-01T00:00:00Z", m["reviewed_at"])
	assert.Equal(t, "verified", m["reason"])

	// Unmarshal type mismatch error
	_, err := FromMap(map[string]any{"id": 12345})
	require.Error(t, err)
}

func newParallelGateTestEnv(t *testing.T) (context.Context, *mockStorageProvider) {
	t.Helper()
	t.Parallel()
	return context.Background(), newMockStorage()
}

func TestStageApproval_ValidationAndDefaultActor(t *testing.T) {
	ctx, store := newParallelGateTestEnv(t)

	_, err := StageApproval(ctx, store, "", "target", []byte("x"), "actor")
	require.Error(t, err)
	_, err = StageApproval(ctx, store, "release", "", []byte("x"), "actor")
	require.Error(t, err)
	_, err = StageApproval(ctx, store, "release", "target", nil, "actor")
	require.Error(t, err)

	staged, err := StageApproval(ctx, store, "release", "target", []byte("payload-ok"), "")
	require.NoError(t, err)
	assert.Equal(t, "system", staged.CreatedBy)

	// Reject requires non-empty reason
	_, err = Reject(ctx, store, "", staged.ID, "reviewer", "")
	require.Error(t, err)
}

func TestVerifyApproval_HashFallbackAndConstantTimeMismatch(t *testing.T) {
	ctx, store := newParallelGateTestEnv(t)

	payload := []byte("exact-payload")
	staged, err := StageApproval(ctx, store, "deploy", "prod", payload, "tpm")
	require.NoError(t, err)
	_, err = Approve(ctx, store, "", staged.ID, "operator")
	require.NoError(t, err)

	// Clear payload_hash so VerifyApproval falls back to Hash
	store.mu.Lock()
	store.objects[staged.ID]["payload_hash"] = ""
	store.mu.Unlock()

	ok, err := VerifyApproval(ctx, store, staged.ID, payload)
	require.NoError(t, err)
	assert.True(t, ok)

	// Mismatched payload fails closed via constant-time digest check
	ok, err = VerifyApproval(ctx, store, staged.ID, []byte("different-payload"))
	assert.False(t, ok)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cryptographic digest mismatch")
}
