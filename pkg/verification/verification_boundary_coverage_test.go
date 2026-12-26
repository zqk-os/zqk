package verification

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVerifyObjectCompletion_BacklogItemErrorPropagation(t *testing.T) {
	t.Parallel()

	store := &completionMockStore{
		readObj: map[string]any{
			objects.FieldKeyKind: objects.KindBacklogItem,
		},
	}

	_, err := VerifyObjectCompletion(context.Background(), nil, store, "backlog-item-sample")
	if err == nil {
		t.Fatal("expected error when backlog_item verification fails")
	}
	if !strings.Contains(err.Error(), "has no verification_hash") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGetGitRepoRoot_OutsideGitRepoFallsBackToCwd(t *testing.T) {
	origCwd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	tmpDir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(tmpDir))

	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("Chdir(tmpDir): %v", err)
	}
	t.Cleanup(func() {
		if chdirErr := fileutil.Chdir(origCwd); chdirErr != nil {
			t.Errorf("restore Chdir(%q): %v", origCwd, chdirErr)
		}
	})

	expectedCwd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd after Chdir: %v", err)
	}

	got := getGitRepoRoot()
	if got == "" {
		t.Fatal("expected non-empty fallback working directory outside git repo")
	}
	if filepath.Clean(got) != filepath.Clean(expectedCwd) {
		t.Fatalf("getGitRepoRoot() = %q, want %q", got, expectedCwd)
	}
}

func TestASTSemanticMatchStrategy_WalkAndReadErrorBoundaries(t *testing.T) {
	t.Parallel()

	strat := &ASTSemanticMatchStrategy{}
	ctx := context.Background()

	t.Run("nonexistent_target_path_skips_walk_error", func(t *testing.T) {
		t.Parallel()
		missingPath := filepath.Join(t.TempDir(), "does-not-exist")
		res, err := strat.Verify(ctx, nil, nil, map[string]any{
			"config": map[string]any{
				"target_paths":       []any{missingPath},
				"forbidden_patterns": []any{"FORBIDDEN_MARKER"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Passed {
			t.Fatalf("expected walk error to be skipped cleanly, got feedback: %s", res.Feedback)
		}
	})

	t.Run("broken_go_symlink_skips_read_error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := fileutil.WriteFile(filepath.Join(dir, "ok.go"), []byte("package sample\n"), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile ok.go: %v", err)
		}
		if err := fileutil.Symlink("missing-target.go", filepath.Join(dir, "broken.go")); err != nil {
			t.Fatalf("Symlink broken.go: %v", err)
		}

		res, err := strat.Verify(ctx, nil, nil, map[string]any{
			"config": map[string]any{
				"target_paths":       []any{dir},
				"forbidden_patterns": []any{"FORBIDDEN_MARKER"},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Passed {
			t.Fatalf("expected unreadable symlinked go file to be skipped, got feedback: %s", res.Feedback)
		}
	})
}

func TestParseNumericThreshold_AllSupportedAndUnsupportedTypes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		input  any
		want   float64
		wantOK bool
	}{
		{name: "float64", input: float64(3.5), want: 3.5, wantOK: true},
		{name: "float32", input: float32(2.5), want: 2.5, wantOK: true},
		{name: "int", input: int(7), want: 7, wantOK: true},
		{name: "int64", input: int64(9), want: 9, wantOK: true},
		{name: "int32", input: int32(4), want: 4, wantOK: true},
		{name: "uint64", input: uint64(11), want: 11, wantOK: true},
		{name: "uint", input: uint(6), want: 6, wantOK: true},
		{name: "nil", input: nil, want: 0, wantOK: true},
		{name: "string_rejected", input: "5", want: 0, wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := parseNumericThreshold(tc.input)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("parseNumericThreshold(%T(%v)) = (%v, %v), want (%v, %v)", tc.input, tc.input, got, ok, tc.want, tc.wantOK)
			}
		})
	}

	strat := &QueryMetricStrategy{}
	sp := &mockStorageProvider{
		queryResult: &storage.QueryResult{
			Objects: []map[string]any{{"count": 6}},
		},
	}
	res, err := strat.Verify(context.Background(), nil, sp, map[string]any{
		"config": map[string]any{
			"query":     "MATCH (n) RETURN count(n) AS count",
			"threshold": uint(6),
			"operator":  "==",
		},
	})
	if err != nil || !res.Passed {
		t.Fatalf("expected uint threshold query metric to pass, got res=%+v err=%v", res, err)
	}
}
