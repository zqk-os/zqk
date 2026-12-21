package storage

import (
	"context"
	"errors"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestListQueryReleaseCoverage_CountsQueriesAndChecksExistence(t *testing.T) {
	root := t.TempDir()
	setupTestRootLikeSetupTestEnvironmentWithSpecsOrSkip(t, root)
	fs, err := NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	t.Cleanup(func() {
		_ = RunProjectTestTeardown(TempProjectTeardown(root, fs))
	})
	ctx := WithCLIOperation(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()

	for _, id := range []string{"GOAL-QUERY-001", "GOAL-QUERY-002"} {
		CreateCASVisible(t, fs, ctx, secCtx, map[string]any{
			objects.FieldKeyID:            id,
			objects.FieldKeyKind:          objects.KindGoal,
			objects.FieldKeyTitle:         "Query goal " + id,
			objects.FieldKeyDescription:   "Goal used for query coverage",
			objects.FieldKeyStatus:        "originated",
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}, "active")
	}

	storageCtx := pkgctx.NewStorageContext()
	count, err := fs.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal})
	if err != nil {
		t.Fatalf("count goals: %v", err)
	}
	if count < 2 {
		t.Errorf("goal count = %d, want at least 2", count)
	}
	filtered, err := fs.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal, Filters: map[string]any{objects.FieldKeyID: "GOAL-QUERY-001"}})
	if err != nil {
		t.Fatalf("filtered count: %v", err)
	}
	if filtered != 1 {
		t.Errorf("filtered goal count = %d, want 1", filtered)
	}
	if _, err := fs.Count(ctx, secCtx, ListFilter{}); err != nil {
		t.Logf("count without kind: %v", err)
	}

	exists, err := fs.Exists(ctx, secCtx, "GOAL-QUERY-001")
	if err != nil || !exists {
		t.Errorf("existing goal exists = %v, %v", exists, err)
	}
	exists, err = fs.Exists(ctx, secCtx, "GOAL-QUERY-404")
	if err != nil || exists {
		t.Errorf("missing goal exists = %v, %v", exists, err)
	}
	if _, err := fs.Exists(ctx, secCtx, "not-an-id"); err != nil {
		t.Logf("invalid id exists: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := fs.Exists(cancelled, secCtx, "GOAL-QUERY-001"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled exists = %v", err)
	}

	result, err := fs.Query(ctx, secCtx, storageCtx, Query{
		Type:       QueryTypeFilter,
		Kind:       objects.KindGoal,
		Parameters: map[string]any{objects.FieldKeyID: "GOAL-QUERY-002"},
	})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(result.Objects) != 1 || result.Objects[0][objects.FieldKeyID] != "GOAL-QUERY-002" {
		t.Errorf("query results = %#v", result.Objects)
	}
	if _, err := fs.Query(ctx, secCtx, storageCtx, Query{Type: "unsupported", Kind: objects.KindGoal}); err == nil {
		t.Error("unsupported query type should fail")
	}
}
