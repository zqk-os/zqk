package gate

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestGate_WhitespaceValidationAndNilGuards(t *testing.T) {
	store := newMockStorage()
	payload := []byte("policy-payload")

	// Whitespace-only fields must be rejected fail-closed.
	_, err := StageApproval(nil, store, "   ", "target", payload, "alice") //nolint:staticcheck // intentional nil-context safety test
	require.Error(t, err)
	_, err = StageApproval(context.Background(), store, "mutation", "  \t ", payload, "alice")
	require.Error(t, err)

	// Whitespace-only createdBy normalizes to "system".
	req, err := StageApproval(nil, store, "mutation", "target", payload, "   ") //nolint:staticcheck // intentional nil-context safety test
	require.NoError(t, err)
	assert.Equal(t, "system", req.CreatedBy)

	// Whitespace approvalID/reviewer/reason rejected.
	_, err = GetApproval(nil, store, "  ") //nolint:staticcheck // intentional nil-context safety test
	require.Error(t, err)
	_, err = Approve(nil, store, "", "  ", "bob") //nolint:staticcheck // intentional nil-context safety test
	require.Error(t, err)
	_, err = Approve(nil, store, "", req.ID, "   ") //nolint:staticcheck // intentional nil-context safety test
	require.Error(t, err)
	_, err = Reject(nil, store, "", "  ", "bob", "reason") //nolint:staticcheck // intentional nil-context safety test
	require.Error(t, err)
	_, err = Reject(nil, store, "", req.ID, "  ", "reason") //nolint:staticcheck // intentional nil-context safety test
	require.Error(t, err)
	_, err = Reject(nil, store, "", req.ID, "bob", "   ") //nolint:staticcheck // intentional nil-context safety test
	require.Error(t, err)
	ok, err := VerifyApproval(nil, store, "  ", payload) //nolint:staticcheck // intentional nil-context safety test
	assert.False(t, ok)
	require.Error(t, err)

	// Approve and VerifyApproval succeed with nil ctx and constant-time checks.
	approved, err := Approve(nil, store, "", req.ID, "bob") //nolint:staticcheck // intentional nil-context safety test
	require.NoError(t, err)
	assert.Equal(t, StatusApproved, approved.Status)

	ok, err = VerifyApproval(nil, store, req.ID, payload) //nolint:staticcheck // intentional nil-context safety test
	require.NoError(t, err)
	assert.True(t, ok)

	// Nil ApprovalRequest.ToMap must not panic.
	var nilReq *ApprovalRequest
	assert.Empty(t, nilReq.ToMap())
}

func TestListApprovals_DeterministicTieBreaker(t *testing.T) {
	store := newMockStorage()
	secCtx := pkgctx.NewSystemSecurityContext()
	sameTS := "2026-01-01T00:00:00Z"

	for _, id := range []string{"APR-003", "APR-001", "APR-002"} {
		require.NoError(t, store.Create(context.Background(), secCtx, map[string]any{
			objects.FieldKeyID:        id,
			objects.FieldKeyKind:      KindApprovalRequest,
			objects.FieldKeyTitle:     "Req " + id,
			objects.FieldKeyStatus:    StatusStaged,
			objects.FieldKeyCreatedAt: sameTS,
		}))
	}

	list, err := ListApprovals(nil, store, "") //nolint:staticcheck // intentional nil-context safety test
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, []string{"APR-001", "APR-002", "APR-003"}, []string{list[0].ID, list[1].ID, list[2].ID})
}
