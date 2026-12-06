package gate

import (
	"context"
	"testing"
)

func TestGate_WhitespaceAndCancelledCtxGuards(t *testing.T) {
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := StageApproval(cancelCtx, nil, "deploy", "prod", []byte("ok"), "op"); err == nil {
		t.Fatal("expected error for cancelled ctx in StageApproval")
	}
	if _, err := GetApproval(cancelCtx, nil, "APR-1"); err == nil {
		t.Fatal("expected error for cancelled ctx in GetApproval")
	}
	if _, err := Approve(cancelCtx, nil, "", "APR-1", "rev"); err == nil {
		t.Fatal("expected error for cancelled ctx in Approve")
	}
	if _, err := Reject(cancelCtx, nil, "", "APR-1", "rev", "no"); err == nil {
		t.Fatal("expected error for cancelled ctx in Reject")
	}
	if ok, err := VerifyApproval(cancelCtx, nil, "APR-1", []byte("ok")); ok || err == nil {
		t.Fatalf("expected (false, err) for cancelled ctx in VerifyApproval, got (%v, %v)", ok, err)
	}
	if _, err := ListApprovals(cancelCtx, nil, ""); err == nil {
		t.Fatal("expected error for cancelled ctx in ListApprovals")
	}
}
