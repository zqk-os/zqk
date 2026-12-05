package gate

import (
	"context"
	"errors"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type stubGateStore struct {
	storage.NoopObjectStorage
	listRes *storage.QueryResult
	listErr error
}

func (s stubGateStore) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.listRes, nil
}

func TestApprovalRequest_ToMapAndFromMap_EdgeCases(t *testing.T) {
	req := &ApprovalRequest{
		ID:          "APR-001",
		Type:        "deploy",
		Target:      "prod",
		Payload:     `{"k":"v"}`,
		PayloadHash: "sha256:abc",
		Hash:        "sha256:abc",
		Status:      StatusApproved,
		CreatedAt:   "2026-12-05T00:00:00Z",
		CreatedBy:   "agent-1",
		Reviewer:    "operator",
		ReviewedAt:  "2026-12-05T00:05:00Z",
		Reason:      "verified",
	}

	m := req.ToMap()
	if m[objects.FieldKeyTitle] != "Gate Approval Request: deploy -> prod" {
		t.Fatalf("unexpected default title: %v", m[objects.FieldKeyTitle])
	}
	if m["reviewer"] != "operator" || m["reviewed_at"] != "2026-12-05T00:05:00Z" || m["reason"] != "verified" {
		t.Fatalf("expected optional review fields in map: %v", m)
	}

	if _, err := FromMap(nil); err == nil {
		t.Fatal("expected error for nil map")
	}

	// Normalize proposed -> staged and mirror payload_hash -> hash
	staged, err := FromMap(map[string]any{
		objects.FieldKeyID:        "APR-002",
		objects.FieldKeyStatus:    "proposed",
		objects.FieldKeyCreatedAt: "2026-12-05T01:00:00Z",
		"payload_hash":            "sha256:only-payload",
	})
	if err != nil {
		t.Fatalf("FromMap proposed failed: %v", err)
	}
	if staged.Status != StatusStaged || staged.Hash != "sha256:only-payload" {
		t.Fatalf("unexpected staged normalization: %+v", staged)
	}

	// Normalize archived -> rejected and mirror hash -> payload_hash
	rejected, err := FromMap(map[string]any{
		objects.FieldKeyID:     "APR-003",
		objects.FieldKeyStatus: "archived",
		"hash":                 "sha256:only-hash",
	})
	if err != nil {
		t.Fatalf("FromMap archived failed: %v", err)
	}
	if rejected.Status != StatusRejected || rejected.PayloadHash != "sha256:only-hash" {
		t.Fatalf("unexpected rejected normalization: %+v", rejected)
	}
}

func TestListApprovals_FilteringSortingAndErrors(t *testing.T) {
	if _, err := ListApprovals(context.Background(), nil, ""); err == nil {
		t.Fatal("expected error when store is nil")
	}

	errStore := stubGateStore{listErr: errors.New("storage down")}
	if _, err := ListApprovals(context.Background(), errStore, ""); err == nil {
		t.Fatal("expected error when store.List fails")
	}

	store := stubGateStore{
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{
					objects.FieldKeyID:        "APR-OLD",
					objects.FieldKeyStatus:    "proposed",
					objects.FieldKeyCreatedAt: "2026-12-01T00:00:00Z",
				},
				{
					objects.FieldKeyID:        "APR-NEW",
					objects.FieldKeyStatus:    StatusApproved,
					objects.FieldKeyCreatedAt: "2026-12-05T00:00:00Z",
				},
			},
		},
	}

	all, err := ListApprovals(context.Background(), store, "")
	if err != nil {
		t.Fatalf("ListApprovals all failed: %v", err)
	}
	if len(all) != 2 || all[0].ID != "APR-NEW" || all[1].ID != "APR-OLD" {
		t.Fatalf("expected descending CreatedAt sort, got: %+v", all)
	}

	stagedOnly, err := ListApprovals(context.Background(), store, StatusStaged)
	if err != nil {
		t.Fatalf("ListApprovals staged failed: %v", err)
	}
	if len(stagedOnly) != 1 || stagedOnly[0].ID != "APR-OLD" {
		t.Fatalf("expected only APR-OLD staged, got: %+v", stagedOnly)
	}
}
