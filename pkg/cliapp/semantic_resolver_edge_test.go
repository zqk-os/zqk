package cli

import (
	"context"
	"errors"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type mockSemanticListStorage struct {
	storage.ObjectStorageProvider
	listFn func(filter storage.ListFilter) (*storage.QueryResult, error)
}

func (m *mockSemanticListStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	return m.listFn(filter)
}

func TestResolveSemanticArgument_MockMatrix(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("exact_and_substring_match", func(t *testing.T) {
		proc := &Processor{
			storage: &mockSemanticListStorage{
				listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
					return &storage.QueryResult{
						Objects: []map[string]any{
							{objects.FieldKeyID: "GOAL-001", objects.FieldKeyTitle: "Build Architecture Layer"},
							{objects.FieldKeyID: "GOAL-002", objects.FieldKeyTitle: "Architecture"},
						},
					}, nil
				},
			},
		}

		// Exact match must win over earlier substring match.
		gotExact, err := proc.ResolveSemanticArgument(ctx, objects.KindGoal, "  architecture  ")
		if err != nil || gotExact != "GOAL-002" {
			t.Fatalf("expected GOAL-002 exact match, got %q (err=%v)", gotExact, err)
		}

		// Substring match when no exact match exists.
		gotSub, err := proc.ResolveSemanticArgument(ctx, objects.KindGoal, "Architecture Layer")
		if err != nil || gotSub != "GOAL-001" {
			t.Fatalf("expected GOAL-001 substring match, got %q (err=%v)", gotSub, err)
		}

		// Unmatched title returns error.
		if _, err := proc.ResolveSemanticArgument(ctx, objects.KindGoal, "No Such Goal"); err == nil {
			t.Fatal("expected error for unmatched title")
		}
	})

	t.Run("explicit_kind_storage_error_propagates", func(t *testing.T) {
		sentinel := errors.New("backend unavailable")
		proc := &Processor{
			storage: &mockSemanticListStorage{
				listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
					return nil, sentinel
				},
			},
		}
		if _, err := proc.ResolveSemanticArgument(ctx, objects.KindGoal, "Anything"); !errors.Is(err, sentinel) {
			t.Fatalf("expected sentinel error, got %v", err)
		}
	})

	t.Run("empty_kind_error_falls_back_to_common_kinds", func(t *testing.T) {
		proc := &Processor{
			storage: &mockSemanticListStorage{
				listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
					if filter.Kind == "" {
						return nil, errors.New("kind required")
					}
					if filter.Kind == objects.KindPriorityPlan {
						return &storage.QueryResult{
							Objects: []map[string]any{
								{objects.FieldKeyID: "PRI-FALLBACK-001", objects.FieldKeyTitle: "Phase 16 Rollout"},
							},
						}, nil
					}
					return &storage.QueryResult{Objects: []map[string]any{}}, nil
				},
			},
		}
		got, err := proc.ResolveSemanticArgument(ctx, "", "Phase 16")
		if err != nil || got != "PRI-FALLBACK-001" {
			t.Fatalf("expected PRI-FALLBACK-001 from commonKinds fallback, got %q (err=%v)", got, err)
		}
	})
}
