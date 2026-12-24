package gate

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestFromMap_EdgeCasesAndNormalization(t *testing.T) {
	// nil map
	_, err := FromMap(nil)
	require.Error(t, err)

	// unmarshalable value
	_, err = FromMap(map[string]any{"bad": make(chan int)})
	require.Error(t, err)

	// status normalization: proposed -> staged, archived -> rejected, and Hash/PayloadHash backfill
	proposed, err := FromMap(map[string]any{
		objects.FieldKeyID:        "APR-norm-1",
		objects.FieldKeyTitle:     "Proposed Gate",
		objects.FieldKeyStatus:    "proposed",
		objects.FieldKeyCreatedAt: "2026-01-01T00:00:00Z",
		objects.FieldKeyUpdatedAt: "2026-01-01T00:00:01Z",
		"hash":                    "sha256:abc",
	})
	require.NoError(t, err)
	assert.Equal(t, StatusStaged, proposed.Status)
	assert.Equal(t, "sha256:abc", proposed.PayloadHash)

	archived, err := FromMap(map[string]any{
		objects.FieldKeyID:     "APR-norm-2",
		objects.FieldKeyStatus: "archived",
		"payload_hash":         "sha256:def",
	})
	require.NoError(t, err)
	assert.Equal(t, StatusRejected, archived.Status)
	assert.Equal(t, "sha256:def", archived.Hash)
}

func TestGate_NilStoreAndBoundaryGuards(t *testing.T) {
	ctx := context.Background()
	store := newMockStorage()

	_, err := StageApproval(ctx, nil, "", "op", []byte("payload"), "actor")
	require.Error(t, err)

	_, err = GetApproval(ctx, nil, "APR-1")
	require.Error(t, err)
	_, err = GetApproval(ctx, store, "")
	require.Error(t, err)
	_, err = GetApproval(ctx, store, "APR-missing")
	require.Error(t, err)

	_, err = Approve(ctx, nil, "", "APR-1", "actor")
	require.Error(t, err)
	_, err = Approve(ctx, store, "", "", "actor")
	require.Error(t, err)
	_, err = Approve(ctx, store, "", "APR-missing", "actor")
	require.Error(t, err)

	_, err = Reject(ctx, nil, "", "APR-1", "actor", "no")
	require.Error(t, err)
	_, err = Reject(ctx, store, "", "", "actor", "no")
	require.Error(t, err)
	_, err = Reject(ctx, store, "", "APR-missing", "actor", "no")
	require.Error(t, err)

	_, err = ListApprovals(ctx, nil, "")
	require.Error(t, err)

	ok, err := VerifyApproval(ctx, nil, "APR-1", []byte("x"))
	assert.False(t, ok)
	require.Error(t, err)

	ok, err = VerifyApproval(ctx, store, "", []byte("x"))
	assert.False(t, ok)
	require.Error(t, err)

	ok, err = VerifyApproval(ctx, store, "APR-1", nil)
	assert.False(t, ok)
	require.Error(t, err)

	ok, err = VerifyApproval(ctx, store, "APR-missing", []byte("x"))
	assert.False(t, ok)
	require.Error(t, err)
}

func TestGate_StateTransitionGuards_And_PayloadContentMismatch(t *testing.T) {
	ctx := context.Background()
	store := newMockStorage()

	payload := []byte(`{"action":"release","version":"v0.11.11"}`)
	staged, err := StageApproval(ctx, store, "release", "v0.11.11", payload, "tpm")
	require.NoError(t, err)

	// Empty reviewer fails closed
	_, err = Approve(ctx, store, "", staged.ID, "")
	require.Error(t, err)
	_, err = Reject(ctx, store, "", staged.ID, "", "reason")
	require.Error(t, err)

	// Approve once succeeds
	approved, err := Approve(ctx, store, "", staged.ID, "operator")
	require.NoError(t, err)
	assert.Equal(t, StatusApproved, approved.Status)

	// Mutate stored payload content while keeping matching digest to exercise payload content mismatch guard
	store.mu.Lock()
	store.objects[staged.ID]["payload"] = `{"action":"tampered"}`
	store.mu.Unlock()
	ok, err := VerifyApproval(ctx, store, staged.ID, payload)
	assert.False(t, ok)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "payload content mismatch")

	// Tamper detected during Approve
	_, err = Approve(ctx, store, "", staged.ID, "operator")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tamper detected")

	// Reject a second staged approval and verify Approve-after-Reject fails closed
	staged2, err := StageApproval(ctx, store, "deploy", "prod", []byte("deploy"), "tpm")
	require.NoError(t, err)
	rejected, err := Reject(ctx, store, "", staged2.ID, "operator", "not ready")
	require.NoError(t, err)
	assert.Equal(t, StatusRejected, rejected.Status)

	_, err = Approve(ctx, store, "", staged2.ID, "operator")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot approve rejected request")

	// ListApprovals with status filter
	approvedList, err := ListApprovals(ctx, store, StatusApproved)
	require.NoError(t, err)
	assert.Len(t, approvedList, 1)

	rejectedList, err := ListApprovals(ctx, store, StatusRejected)
	require.NoError(t, err)
	assert.Len(t, rejectedList, 1)

	// FormatApprovalsMarkdown on empty and non-empty lists
	emptyMD := FormatApprovalsMarkdown(nil)
	assert.NotEmpty(t, emptyMD)
	popMD := FormatApprovalsMarkdown(approvedList)
	assert.True(t, strings.Contains(popMD, staged.ID))
}

func TestListApprovals_IncludesDraftPlaneApprovals(t *testing.T) {
	ctx := context.Background()
	testRoot, fos, secCtx := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	require.NotNil(t, secCtx)

	staged, err := StageApproval(ctx, fos, "release", "v0.11.11", []byte("v0.11.11"), "tpm")
	require.NoError(t, err)

	all, err := ListApprovals(ctx, fos, "")
	require.NoError(t, err)
	found := false
	for _, a := range all {
		if a.ID == staged.ID {
			found = true
			break
		}
	}
	assert.True(t, found, "expected ListApprovals to surface staged draft-plane approval %s", staged.ID)

	// Approve with real projectRoot to exercise recordAuditLedger with projectRoot != ""
	_, err = Approve(ctx, fos, testRoot, staged.ID, "operator")
	require.NoError(t, err)
}
