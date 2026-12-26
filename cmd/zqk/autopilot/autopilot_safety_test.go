package autopilot

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
)

type nilResultStore struct {
	storage.ObjectStorageProvider
}

func (nilResultStore) List(ctx context.Context, sec *pkgctx.SecurityContext, sctx *pkgctx.StorageContext, f storage.ListFilter) (*storage.QueryResult, error) {
	return nil, nil
}

func TestExecuteAutopilot_WhitespacePlanIDAndNilQueryResult(t *testing.T) {
	t.Parallel()

	err := ExecuteAutopilot(nilContext, nil, nilResultStore{}, AutopilotOptions{
		PlanID:       "   ",
		BudgetTokens: 1000,
	}, nil)
	if err == nil {
		t.Fatal("expected fail-closed error for whitespace-only PlanID and nil QueryResult")
	}
}
