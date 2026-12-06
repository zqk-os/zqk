package semantic

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestSemanticReconciler_NilReceiverAndNilStoreGuards(t *testing.T) {
	t.Parallel()
	secCtx := pkgctx.NewSystemSecurityContext()

	var nilRec *SemanticReconciler
	if _, err := nilRec.CheckDrift(context.Background(), secCtx); err == nil {
		t.Fatalf("expected error for nil receiver in CheckDrift")
	}
	if _, err := nilRec.CheckConvergenceDrift(context.Background(), secCtx); err == nil {
		t.Fatalf("expected error for nil receiver in CheckConvergenceDrift")
	}

	nilStoreRec := NewSemanticReconciler(nil)
	if _, err := nilStoreRec.CheckDrift(context.Background(), secCtx); err == nil {
		t.Fatalf("expected error for nil store in CheckDrift")
	}
	if _, err := nilStoreRec.CheckConvergenceDrift(context.Background(), secCtx); err == nil {
		t.Fatalf("expected error for nil store in CheckConvergenceDrift")
	}
}
