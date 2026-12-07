package metrics

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type aiMetricsMockStorage struct {
	storage.NoopObjectStorage
	listFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error)
}

func (m *aiMetricsMockStorage) List(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx *pkgctx.StorageContext,
	filter storage.ListFilter,
) (*storage.QueryResult, error) {
	if m.listFn != nil {
		return m.listFn(ctx, secCtx, storageCtx, filter)
	}
	return &storage.QueryResult{}, nil
}

func TestSplitPair_Variants(t *testing.T) {
	t.Parallel()

	two := splitPair("pkg/a.go|pkg/b.go")
	if len(two) != 2 || two[0] != "pkg/a.go" || two[1] != "pkg/b.go" {
		t.Fatalf("unexpected splitPair two-part result: %v", two)
	}

	one := splitPair("pkg/only.go")
	if len(one) != 1 || one[0] != "pkg/only.go" {
		t.Fatalf("unexpected splitPair single-part result: %v", one)
	}
}

func TestCalculateBasePCS_AllStatusesAndErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("ACC-UNIT", []string{"admin"}, []string{"read:*"})

	t.Run("storage error", func(t *testing.T) {
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
				return nil, errors.New("list failed")
			},
		}
		if _, err := calculateBasePCS(ctx, store, secCtx, "proj"); err == nil {
			t.Fatal("expected error from calculateBasePCS")
		}
	})

	t.Run("empty returns neutral 50", func(t *testing.T) {
		store := &aiMetricsMockStorage{}
		score, err := calculateBasePCS(ctx, store, secCtx, "proj")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if score != 50.0 {
			t.Fatalf("expected 50.0, got %v", score)
		}
	})

	t.Run("mixed statuses weighted", func(t *testing.T) {
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
				return &storage.QueryResult{
					Objects: []map[string]any{
						{objects.FieldKeyStatus: backlogStatusComplete},
						{objects.FieldKeyStatus: objects.ObjectStatusInProgress},
						{objects.FieldKeyStatus: objects.ObjectStatusValidated},
						{objects.FieldKeyStatus: objects.ObjectStatusPlanned},
					},
				}, nil
			},
		}
		score, err := calculateBasePCS(ctx, store, secCtx, "proj")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if score <= 0 || score > 100 {
			t.Fatalf("expected score in (0,100], got %v", score)
		}
	})
}

func TestCalculateBaseEDD_VariantsAndErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("ACC-UNIT", []string{"admin"}, []string{"read:*"})

	t.Run("storage error", func(t *testing.T) {
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
				return nil, errors.New("edd list failed")
			},
		}
		if _, err := calculateBaseEDD(ctx, store, secCtx, "proj"); err == nil {
			t.Fatal("expected error from calculateBaseEDD")
		}
	})

	t.Run("empty list", func(t *testing.T) {
		val, err := calculateBaseEDD(ctx, &aiMetricsMockStorage{}, secCtx, "proj")
		if err != nil || val != 0.0 {
			t.Fatalf("expected (0, nil), got (%v, %v)", val, err)
		}
	})

	t.Run("non-empty completed list", func(t *testing.T) {
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
				return &storage.QueryResult{
					Objects: []map[string]any{{objects.FieldKeyID: "BLI-1", objects.FieldKeyStatus: backlogStatusComplete}},
				}, nil
			},
		}
		val, err := calculateBaseEDD(ctx, store, secCtx, "proj")
		if err != nil || val != 0.0 {
			t.Fatalf("expected (0, nil), got (%v, %v)", val, err)
		}
	})
}

func TestDetectCommitBasedDependencies_CoChangeAndStaleFiles(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("ACC-UNIT", []string{"admin"}, []string{"read:*"})

	t.Run("storage error returns empty", func(t *testing.T) {
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
				return nil, errors.New("boom")
			},
		}
		deps, blockers := detectCommitBasedDependencies(ctx, store, secCtx, &CommitMetrics{TotalCommits: 5})
		if len(deps) != 0 || len(blockers) != 0 {
			t.Fatalf("expected empty slices on error, got deps=%v blockers=%v", deps, blockers)
		}
	})

	t.Run("co-change pairs and stale vs active files", func(t *testing.T) {
		oldDate := time.Now().AddDate(0, 0, -60).UTC().Format(time.RFC3339)
		recentDate := time.Now().AddDate(0, 0, -2).UTC().Format(time.RFC3339)

		refs := []map[string]any{
			// Co-change pair (z.go before a.go in commit 1, a.go before z.go in commit 2) -> exercises both sort branches.
			{objects.FieldKeyFilePath: "pkg/z.go", objects.FieldKeyCommitHash: "c1", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/a.go", objects.FieldKeyCommitHash: "c1", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/a.go", objects.FieldKeyCommitHash: "c2", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/z.go", objects.FieldKeyCommitHash: "c2", objects.FieldKeyCommitDate: oldDate},
			// Stale file with 5 old commits -> should trigger stale blocker.
			{objects.FieldKeyFilePath: "pkg/stale.go", objects.FieldKeyCommitHash: "s1", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/stale.go", objects.FieldKeyCommitHash: "s2", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/stale.go", objects.FieldKeyCommitHash: "s3", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/stale.go", objects.FieldKeyCommitHash: "s4", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/stale.go", objects.FieldKeyCommitHash: "s5", objects.FieldKeyCommitDate: oldDate},
			// Active file with 5 commits including a recent one -> should NOT trigger stale blocker.
			{objects.FieldKeyFilePath: "pkg/active.go", objects.FieldKeyCommitHash: "a1", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/active.go", objects.FieldKeyCommitHash: "a2", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/active.go", objects.FieldKeyCommitHash: "a3", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/active.go", objects.FieldKeyCommitHash: "a4", objects.FieldKeyCommitDate: oldDate},
			{objects.FieldKeyFilePath: "pkg/active.go", objects.FieldKeyCommitHash: "a5", objects.FieldKeyCommitDate: recentDate},
		}

		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
				return &storage.QueryResult{Objects: refs}, nil
			},
		}

		// TotalCommits < 10 lowers coChangeThreshold to 2.
		deps, blockers := detectCommitBasedDependencies(ctx, store, secCtx, &CommitMetrics{TotalCommits: 5})
		if len(deps) != 1 {
			t.Fatalf("expected 1 co-change dependency, got %d: %+v", len(deps), deps)
		}
		if !strings.Contains(deps[0].Description, "pkg/a.go") || !strings.Contains(deps[0].Description, "pkg/z.go") {
			t.Fatalf("unexpected co-change description: %q", deps[0].Description)
		}
		if len(blockers) != 1 || !strings.Contains(blockers[0].Description, "pkg/stale.go") {
			t.Fatalf("expected 1 stale blocker for pkg/stale.go, got %+v", blockers)
		}

		// With TotalCommits >= 10, threshold is 3 so 2 co-changes do not trigger a dependency.
		depsHigh, _ := detectCommitBasedDependencies(ctx, store, secCtx, &CommitMetrics{TotalCommits: 12})
		if len(depsHigh) != 0 {
			t.Fatalf("expected 0 co-change deps at threshold 3, got %+v", depsHigh)
		}
	})
}

func TestEnhanceDBWithCommits_AllHeuristics(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("ACC-UNIT", []string{"admin"}, []string{"read:*"})

	baseDB := &DependenciesBlockers{
		Dependencies: []DependencyItem{{ID: "dep-1", Type: "work_item", Description: "base dep", Severity: "low"}},
		Blockers:     []BlockerItem{{ID: "blk-1", Type: "work_item", Description: "base blk", Severity: "medium"}},
		ActionItems:  []ActionItem{{ID: "act-1", Description: "follow up"}},
	}

	cm := &CommitMetrics{
		TotalCommits:    4,
		CommitFrequency: 0.05, // >0 and <0.1 -> triggers irregular + low-frequency
		CommitPattern:   "irregular",
		WorkItemRatio:   0.25, // >0 and <0.5 -> triggers low work-item ratio
	}

	enhanced := enhanceDBWithCommits(baseDB, cm, ctx, &aiMetricsMockStorage{}, secCtx, "proj")
	if len(enhanced.Dependencies) != 2 {
		t.Fatalf("expected 2 dependencies (base + irregular pattern), got %+v", enhanced.Dependencies)
	}
	if len(enhanced.Blockers) != 3 {
		t.Fatalf("expected 3 blockers (base + low freq + low work-item ratio), got %+v", enhanced.Blockers)
	}
	if len(enhanced.ActionItems) != 1 {
		t.Fatalf("expected base action item preserved, got %+v", enhanced.ActionItems)
	}
	if enhanced.Summary == "" {
		t.Fatal("expected non-empty enhanced DB summary")
	}
}

func TestCalculateProjectMetrics_UnitPaths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("ACC-UNIT", []string{"admin"}, []string{"read:*"})

	t.Run("error in base PCS", func(t *testing.T) {
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
				return nil, errors.New("pcs fail")
			},
		}
		if _, err := CalculateProjectMetrics(ctx, store, secCtx, "proj", false); err == nil {
			t.Fatal("expected base PCS error")
		}
	})

	t.Run("error in base EDD", func(t *testing.T) {
		calls := 0
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
				calls++
				if calls == 2 {
					return nil, errors.New("edd fail")
				}
				return &storage.QueryResult{}, nil
			},
		}
		if _, err := CalculateProjectMetrics(ctx, store, secCtx, "proj", false); err == nil {
			t.Fatal("expected base EDD error")
		}
	})

	t.Run("error in base DB", func(t *testing.T) {
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
				if filter.Kind == objects.KindRiskBlocker {
					return nil, errors.New("db fail")
				}
				return &storage.QueryResult{}, nil
			},
		}
		if _, err := CalculateProjectMetrics(ctx, store, secCtx, "proj", false); err == nil {
			t.Fatal("expected base DB error")
		}
	})

	t.Run("commit metrics error falls back to base metrics", func(t *testing.T) {
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
				if filter.Kind == objects.KindCodeReference {
					return nil, errors.New("commit data unavailable")
				}
				return &storage.QueryResult{}, nil
			},
		}
		pm, err := CalculateProjectMetrics(ctx, store, secCtx, "proj", true)
		if err != nil {
			t.Fatalf("expected fallback without error, got %v", err)
		}
		if pm.PCS != 50.0 {
			t.Fatalf("expected base neutral PCS 50.0, got %v", pm.PCS)
		}
	})

	t.Run("auto-detects commit data and enhances all metrics", func(t *testing.T) {
		nowStr := time.Now().UTC().Format(time.RFC3339)
		store := &aiMetricsMockStorage{
			listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
				switch filter.Kind {
				case objects.KindBacklogItem:
					return &storage.QueryResult{
						Objects: []map[string]any{
							{objects.FieldKeyID: "BLI-1", objects.FieldKeyStatus: backlogStatusComplete},
							{objects.FieldKeyID: "BLI-2", objects.FieldKeyStatus: objects.ObjectStatusInProgress},
						},
					}, nil
				case objects.KindRiskBlocker:
					return &storage.QueryResult{
						Objects: []map[string]any{
							{objects.FieldKeyID: "RB-1", objects.FieldKeyTitle: "CI flake", objects.FieldKeyType: "blocker", objects.FieldKeySeverity: "high"},
							{objects.FieldKeyID: "RB-2", objects.FieldKeyTitle: "Upstream API", objects.FieldKeyType: "dependency", objects.FieldKeySeverity: "medium"},
						},
					}, nil
				case objects.KindCodeReference:
					return &storage.QueryResult{
						Objects: []map[string]any{
							{objects.FieldKeyFilePath: "pkg/x.go", objects.FieldKeyCommitHash: "h1", objects.FieldKeyCommitDate: nowStr, objects.FieldKeyBacklogItemRefs: []any{"BLI-1"}},
							{objects.FieldKeyFilePath: "pkg/y.go", objects.FieldKeyCommitHash: "h1", objects.FieldKeyCommitDate: nowStr},
						},
					}, nil
				default:
					return &storage.QueryResult{}, nil
				}
			},
		}

		// includeCommitData=false triggers hasCommitDataAvailable auto-detection -> true -> full enhancement.
		pm, err := CalculateProjectMetrics(ctx, store, secCtx, "proj", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pm.PCS <= 0 || pm.DB == nil || len(pm.DB.Blockers) == 0 || len(pm.DB.Dependencies) == 0 {
			t.Fatalf("expected populated enhanced ProjectMetrics, got %+v", pm)
		}
	})
}
