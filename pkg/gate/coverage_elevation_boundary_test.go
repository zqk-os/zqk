package gate

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	boundaryTypeRelease  = "release"
	boundaryTargetProd   = "v1.2.3"
	boundaryActorTPM     = "tpm-actor"
	boundaryReviewerOps  = "ops-reviewer"
	boundaryRejectReason = "failed policy boundary"
)

type faultInjectingStorage struct {
	*mockStorageProvider
	createErr error
	updateErr error
	listErr   error
}

func (f *faultInjectingStorage) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	if f.createErr != nil {
		return f.createErr
	}
	return f.mockStorageProvider.Create(ctx, secCtx, obj)
}

func (f *faultInjectingStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if f.updateErr != nil {
		return f.updateErr
	}
	return f.mockStorageProvider.Update(ctx, secCtx, id, updates)
}

func (f *faultInjectingStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, sc *listScope, filter storage.ListFilter) (*storage.QueryResult, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.mockStorageProvider.List(ctx, secCtx, sc, filter)
}

func stageBoundaryApproval(t *testing.T, ctx context.Context, payload []byte) (*mockStorageProvider, *ApprovalRequest) {
	t.Helper()
	store := newMockStorage()
	staged, err := StageApproval(ctx, store, boundaryTypeRelease, boundaryTargetProd, payload, boundaryActorTPM)
	require.NoError(t, err)
	require.NotNil(t, staged)
	return store, staged
}

func clearStoredDigests(store *mockStorageProvider, id string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.objects[id]["payload_hash"] = ""
	store.objects[id]["hash"] = ""
}

func TestGate_StorageErrorBoundariesFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name      string
		run       func(t *testing.T) error
		wantError string
	}{
		{
			name: "stage_create_error",
			run: func(t *testing.T) error {
				store := &faultInjectingStorage{
					mockStorageProvider: newMockStorage(),
					createErr:           errors.New("injected create failure"),
				}
				req, err := StageApproval(ctx, store, boundaryTypeRelease, boundaryTargetProd, []byte("stage-payload"), boundaryActorTPM)
				assert.Nil(t, req)
				return err
			},
			wantError: "failed to stage approval in storage",
		},
		{
			name: "approve_update_error",
			run: func(t *testing.T) error {
				base, staged := stageBoundaryApproval(t, ctx, []byte("approve-payload"))
				store := &faultInjectingStorage{mockStorageProvider: base, updateErr: errors.New("injected approve update failure")}
				req, err := Approve(ctx, store, "", staged.ID, boundaryReviewerOps)
				assert.Nil(t, req)
				return err
			},
			wantError: "failed to update approval status",
		},
		{
			name: "reject_update_error",
			run: func(t *testing.T) error {
				base, staged := stageBoundaryApproval(t, ctx, []byte("reject-payload"))
				store := &faultInjectingStorage{mockStorageProvider: base, updateErr: errors.New("injected reject update failure")}
				req, err := Reject(ctx, store, "", staged.ID, boundaryReviewerOps, boundaryRejectReason)
				assert.Nil(t, req)
				return err
			},
			wantError: "failed to update rejection status",
		},
		{
			name: "list_storage_error",
			run: func(t *testing.T) error {
				store := &faultInjectingStorage{
					mockStorageProvider: newMockStorage(),
					listErr:             errors.New("injected list failure"),
				}
				items, err := ListApprovals(ctx, store, "")
				assert.Nil(t, items)
				return err
			},
			wantError: "failed to list approvals",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.run(t)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
		})
	}
}

func TestGate_EmptyStoredDigestsFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	payload := []byte("deterministic-release-manifest")

	cases := []struct {
		name          string
		approveFirst  bool
		run           func(store *mockStorageProvider, id string) error
		wantErrSubstr string
	}{
		{
			name:         "approve_empty_digest_fallback_fails_closed",
			approveFirst: false,
			run: func(store *mockStorageProvider, id string) error {
				req, err := Approve(ctx, store, "", id, boundaryReviewerOps)
				assert.Nil(t, req)
				return err
			},
			wantErrSubstr: "tamper detected",
		},
		{
			name:         "verify_empty_digest_fallback_fails_closed",
			approveFirst: true,
			run: func(store *mockStorageProvider, id string) error {
				ok, err := VerifyApproval(ctx, store, id, payload)
				assert.False(t, ok)
				return err
			},
			wantErrSubstr: "cryptographic digest mismatch",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, staged := stageBoundaryApproval(t, ctx, payload)
			if tc.approveFirst {
				_, err := Approve(ctx, store, "", staged.ID, boundaryReviewerOps)
				require.NoError(t, err)
			}
			clearStoredDigests(store, staged.ID)
			err := tc.run(store, staged.ID)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErrSubstr)
		})
	}
}

func TestFromMap_EmptyStringFieldFallbackPaths(t *testing.T) {
	t.Parallel()

	parsed, err := FromMap(map[string]any{
		objects.FieldKeyID:        "",
		objects.FieldKeyTitle:     "",
		objects.FieldKeyStatus:    "",
		objects.FieldKeyCreatedAt: "",
		objects.FieldKeyUpdatedAt: "",
	})
	require.NoError(t, err)
	require.NotNil(t, parsed)
	assert.Empty(t, parsed.ID)
	assert.Empty(t, parsed.Title)
	assert.Empty(t, parsed.Status)
	assert.Empty(t, parsed.CreatedAt)
	assert.Empty(t, parsed.UpdatedAt)
}
