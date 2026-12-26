package verification

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// testQueryContext aliases storage.StorageContext to satisfy ObjectStorageProvider.Query
// without coupling helper signatures directly to concrete package-qualified storage types.
type testQueryContext = storage.StorageContext

type mockStorageProvider struct {
	storage.ObjectStorageProvider
	queryResult *storage.QueryResult
	queryErr    error
	countResult int
	countErr    error
}

func (m *mockStorageProvider) Query(ctx context.Context, secCtx *storage.SecurityContext, storageCtx *testQueryContext, q storage.Query) (*storage.QueryResult, error) {
	if m.queryErr != nil {
		return nil, m.queryErr
	}
	return m.queryResult, nil
}

func (m *mockStorageProvider) Count(ctx context.Context, secCtx *storage.SecurityContext, filter storage.ListFilter) (int, error) {
	if m.countErr != nil {
		return 0, m.countErr
	}
	return m.countResult, nil
}

func TestRunVerification_Routing(t *testing.T) {
	ctx := context.Background()

	t.Run("missing strategy", func(t *testing.T) {
		res, err := RunVerification(ctx, nil, nil, map[string]any{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Passed {
			t.Fatal("expected failure on missing strategy")
		}
	})

	t.Run("unknown strategy", func(t *testing.T) {
		res, err := RunVerification(ctx, nil, nil, map[string]any{
			"verification_strategy": "unknown_test_xyz",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Passed {
			t.Fatal("expected failure on unknown strategy")
		}
	})
}

func TestCommandExitCodeStrategy(t *testing.T) {
	ctx := context.Background()
	strat := &CommandExitCodeStrategy{}

	t.Run("missing command", func(t *testing.T) {
		res, err := strat.Verify(ctx, nil, nil, map[string]any{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Passed {
			t.Fatal("expected failure for missing command")
		}
	})

	t.Run("successful command with env and artifacts", func(t *testing.T) {
		step := map[string]any{
			objects.FieldKeyCommand: "echo hello",
			"task_id":               "TASK-001",
			objects.FieldKeyArtifacts: []any{
				"file1.txt",
				"file2.txt",
			},
		}
		res, err := strat.Verify(ctx, nil, nil, step)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Passed {
			t.Fatalf("expected passed command, feedback: %s", res.Feedback)
		}
	})

	t.Run("failing command", func(t *testing.T) {
		step := map[string]any{
			objects.FieldKeyCommand: "ls /nonexistent_path_definitely_not_here_12345",
		}
		res, err := strat.Verify(ctx, nil, nil, step)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Passed {
			t.Fatal("expected failed command")
		}
	})
}

func mustWriteVerificationFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.WriteFile(path, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func assertVerifyOutcome(t *testing.T, ctx context.Context, strat VerificationStrategy, sp storage.ObjectStorageProvider, step map[string]any, wantPass bool) {
	t.Helper()
	res, err := strat.Verify(ctx, nil, sp, step)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed != wantPass {
		t.Fatalf("expected pass=%v, got %v (feedback: %s)", wantPass, res.Passed, res.Feedback)
	}
}

func TestASTSemanticMatchStrategy(t *testing.T) {
	ctx := context.Background()
	strat := &ASTSemanticMatchStrategy{}

	tempDir := t.TempDir()
	goodFile := filepath.Join(tempDir, "good.go")
	badFile := filepath.Join(tempDir, "bad.go")
	txtFile := filepath.Join(tempDir, "test.txt")

	mustWriteVerificationFile(t, goodFile, "package test\nfunc Good() {}\n")
	mustWriteVerificationFile(t, badFile, "package test\nfunc Bad() { panic(\"forbidden\") }\n")
	mustWriteVerificationFile(t, txtFile, "forbidden pattern here")

	t.Run("forbidden pattern detected in go file", func(t *testing.T) {
		step := map[string]any{
			"config": map[string]any{
				"target_paths":       []any{tempDir},
				"forbidden_patterns": []any{"panic(\"forbidden\")"},
			},
		}
		assertVerifyOutcome(t, ctx, strat, nil, step, false)
	})

	t.Run("forbidden pattern not in go file passes", func(t *testing.T) {
		step := map[string]any{
			"config": map[string]any{
				"target_paths":       []any{tempDir},
				"forbidden_patterns": []any{"pattern_that_does_not_exist"},
			},
		}
		assertVerifyOutcome(t, ctx, strat, nil, step, true)
	})
}

func TestQueryMetricStrategy(t *testing.T) {
	ctx := context.Background()
	strat := &QueryMetricStrategy{}

	t.Run("missing config", func(t *testing.T) {
		assertVerifyOutcome(t, ctx, strat, nil, map[string]any{}, false)
	})

	t.Run("missing query", func(t *testing.T) {
		assertVerifyOutcome(t, ctx, strat, nil, map[string]any{"config": map[string]any{}}, false)
	})

	t.Run("query error", func(t *testing.T) {
		sp := &mockStorageProvider{queryErr: errors.New("db error")}
		step := map[string]any{"config": map[string]any{"query": "MATCH (n) RETURN count(n)"}}
		assertVerifyOutcome(t, ctx, strat, sp, step, false)
	})

	t.Run("operators and count fields", func(t *testing.T) {
		cases := []struct {
			name       string
			countVal   any
			operator   string
			threshold  float64
			expectPass bool
		}{
			{"gte pass float", 5.0, ">=", 5.0, true},
			{"gte fail int", 4, ">=", 5.0, false},
			{"lte pass int64", int64(3), "<=", 5.0, true},
			{"lte fail float", 6.0, "<=", 5.0, false},
			{"eq pass int", 5, "==", 5.0, true},
			{"eq fail int", 4, "==", 5.0, false},
			{"invalid op", 5, "!=", 5.0, false},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				sp := &mockStorageProvider{
					queryResult: &storage.QueryResult{
						Objects: []map[string]any{{"count": tc.countVal}},
					},
				}
				step := map[string]any{
					"config": map[string]any{
						"query":     "MATCH (n) RETURN count(n)",
						"operator":  tc.operator,
						"threshold": tc.threshold,
					},
				}
				assertVerifyOutcome(t, ctx, strat, sp, step, tc.expectPass)
			})
		}
	})

	t.Run("count derived from len(objects)", func(t *testing.T) {
		sp := &mockStorageProvider{
			queryResult: &storage.QueryResult{
				Objects: []map[string]any{{"id": "obj1"}, {"id": "obj2"}},
			},
		}
		step := map[string]any{
			"config": map[string]any{
				"query":     "MATCH (n) RETURN n",
				"operator":  ">=",
				"threshold": 2.0,
			},
		}
		assertVerifyOutcome(t, ctx, strat, sp, step, true)
	})
}

func TestStateNegationStrategy(t *testing.T) {
	ctx := context.Background()
	strat := &StateNegationStrategy{}
	goalFailedStep := map[string]any{
		"config": map[string]any{
			objects.FieldKeyTargetKind:   "goal",
			objects.FieldKeyTargetStatus: "failed",
		},
	}

	cases := []struct {
		name     string
		sp       storage.ObjectStorageProvider
		step     map[string]any
		wantPass bool
	}{
		{"missing config", nil, map[string]any{}, false},
		{"missing target_status", nil, map[string]any{"config": map[string]any{objects.FieldKeyTargetKind: "goal"}}, false},
		{"storage count error", &mockStorageProvider{countErr: errors.New("count failed")}, goalFailedStep, false},
		{"negation condition failed when count > 0", &mockStorageProvider{countResult: 2}, goalFailedStep, false},
		{"negation condition passed when count == 0", &mockStorageProvider{countResult: 0}, goalFailedStep, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertVerifyOutcome(t, ctx, strat, tc.sp, tc.step, tc.wantPass)
		})
	}
}
