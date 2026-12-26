package workflow

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type checkTreeStorageCtx = pkgctx.StorageContext

type mockWorkflowStorage struct {
	readFn func(id string) (map[string]any, error)
	listFn func(filter storage.ListFilter) (*storage.QueryResult, error)
}

func (m *mockWorkflowStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if m.readFn != nil {
		return m.readFn(id)
	}
	return nil, errors.New("unexpected Read")
}

func (m *mockWorkflowStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *checkTreeStorageCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	if m.listFn != nil {
		return m.listFn(filter)
	}
	return &storage.QueryResult{}, nil
}

func runGitInDir(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGitInDir(t, dir, "init", "-b", "main")
	runGitInDir(t, dir, "config", "user.email", "test@example.com")
	runGitInDir(t, dir, "config", "user.name", "Test User")
	if err := fileutil.WriteFile(filepath.Join(dir, "README.md"), []byte("init\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile README: %v", err)
	}
	runGitInDir(t, dir, "add", "README.md")
	runGitInDir(t, dir, "commit", "-m", "initial")
	return dir
}

func TestWorkflowCheck_GitAndBranchAndBase(t *testing.T) {
	t.Parallel()

	nonGit := t.TempDir()
	if msg, ok := CheckGitClean(nonGit); ok || !strings.Contains(msg, "Git status check failed") {
		t.Fatalf("expected git status failure, got (%q, %v)", msg, ok)
	}
	if _, msg, ok := CheckBranchNaming(nonGit); ok || !strings.Contains(msg, "Failed to get current branch") {
		t.Fatalf("expected branch naming failure, got (%q, %v)", msg, ok)
	}
	if _, ok := CheckBranchBase(nonGit); !ok {
		t.Fatal("expected CheckBranchBase to pass gracefully when merge-base fails")
	}

	repo := initTestGitRepo(t)
	if msg, ok := CheckGitClean(repo); !ok || msg != "" {
		t.Fatalf("expected clean repo, got (%q, %v)", msg, ok)
	}
	if id, msg, ok := CheckBranchNaming(repo); ok || id != "main" || msg == "" {
		t.Fatalf("expected main branch rejection, got (%q, %q, %v)", id, msg, ok)
	}
	if _, ok := CheckBranchBase(repo); !ok {
		t.Fatal("expected CheckBranchBase on main to pass")
	}

	runGitInDir(t, repo, "checkout", "-b", "integration/BLI-101")
	if id, msg, ok := CheckBranchNaming(repo); !ok || id != "BLI-101" || msg != "" {
		t.Fatalf("expected BLI-101 branch success, got (%q, %q, %v)", id, msg, ok)
	}

	// Advance main so integration/BLI-101 is behind main.
	runGitInDir(t, repo, "checkout", "main")
	if err := fileutil.WriteFile(filepath.Join(repo, "main.txt"), []byte("advance\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile main.txt: %v", err)
	}
	runGitInDir(t, repo, "add", "main.txt")
	runGitInDir(t, repo, "commit", "-m", "advance main")
	runGitInDir(t, repo, "checkout", "integration/BLI-101")

	if msg, ok := CheckBranchBase(repo); ok || !strings.Contains(msg, "not based on latest main") {
		t.Fatalf("expected CheckBranchBase failure when behind main, got (%q, %v)", msg, ok)
	}

	if err := fileutil.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("dirty\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile dirty.txt: %v", err)
	}
	if msg, ok := CheckGitClean(repo); ok || !strings.Contains(msg, "not clean") {
		t.Fatalf("expected dirty repo failure, got (%q, %v)", msg, ok)
	}
}

func TestWorkflowCheck_PlanAdherenceEvaluateAndFormat(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	if msg, ok := CheckPriorityPlanAdherence(ctx, nil, &mockWorkflowStorage{
		listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
			return nil, errors.New("db down")
		},
	}, "BLI-101"); ok || !strings.Contains(msg, "No active priority plan") {
		t.Fatalf("expected error on list failure, got (%q, %v)", msg, ok)
	}

	planStore := &mockWorkflowStorage{
		listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{
				Objects: []map[string]any{
					{
						objects.FieldKeyID:              "PRI-1",
						objects.FieldKeyBacklogItemRefs: []string{"BLI-101", "BLI-102"},
					},
				},
			}, nil
		},
	}

	if msg, ok := CheckPriorityPlanAdherence(ctx, nil, planStore, "BLI-999"); ok || !strings.Contains(msg, "not in the active priority plan") {
		t.Fatalf("expected missing item error, got (%q, %v)", msg, ok)
	}
	if msg, ok := CheckPriorityPlanAdherence(ctx, nil, planStore, "BLI-102"); ok || !strings.Contains(msg, "not the first") {
		t.Fatalf("expected non-first item error, got (%q, %v)", msg, ok)
	}
	if msg, ok := CheckPriorityPlanAdherence(ctx, nil, planStore, "BLI-101"); !ok || msg != "" {
		t.Fatalf("expected first item pass, got (%q, %v)", msg, ok)
	}

	repo := initTestGitRepo(t)
	runGitInDir(t, repo, "checkout", "-b", "feat/BLI-101")
	violations, score := EvaluateWorkflowAdherence(ctx, nil, planStore, repo)
	if score != 100 || len(violations) != 0 {
		t.Fatalf("expected score=100 violations=0, got score=%d violations=%v", score, violations)
	}
	cleanReport := FormatCheckReport(score, violations)
	if !strings.Contains(cleanReport, "100%") || !strings.Contains(cleanReport, "Perfect adherence!") {
		t.Fatalf("unexpected clean report: %s", cleanReport)
	}

	// Dirty repo on main causes multiple violations.
	runGitInDir(t, repo, "checkout", "main")
	if err := fileutil.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile untracked: %v", err)
	}
	violations2, score2 := EvaluateWorkflowAdherence(ctx, nil, planStore, repo)
	if score2 != 60 || len(violations2) != 2 {
		t.Fatalf("expected score=60 violations=2, got score=%d violations=%v", score2, violations2)
	}
	failReport := FormatCheckReport(score2, violations2)
	if !strings.Contains(failReport, "Violations:") || !strings.Contains(failReport, "1. ") {
		t.Fatalf("unexpected fail report: %s", failReport)
	}
}

func TestResolvePriorityPlan(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	readStore := &mockWorkflowStorage{
		readFn: func(id string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: id}, nil
		},
	}
	if id, err := ResolvePriorityPlan(ctx, readStore, "PRI-EXPLICIT"); err != nil || id != "PRI-EXPLICIT" {
		t.Fatalf("expected PRI-EXPLICIT, got (%q, %v)", id, err)
	}

	fallbackStore := &mockWorkflowStorage{
		readFn: func(id string) (map[string]any, error) { return nil, errors.New("miss") },
		listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "PRI-FOUND"}}}, nil
		},
	}
	if id, err := ResolvePriorityPlan(ctx, fallbackStore, "PRI-EXPLICIT"); err != nil || id != "PRI-FOUND" {
		t.Fatalf("expected PRI-FOUND via list fallback, got (%q, %v)", id, err)
	}

	emptyStore := &mockWorkflowStorage{
		readFn: func(id string) (map[string]any, error) { return nil, nil },
		listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{}, nil
		},
	}
	if _, err := ResolvePriorityPlan(ctx, emptyStore, "PRI-MISSING"); err == nil {
		t.Fatal("expected error when explicit plan missing")
	}
	if _, err := ResolvePriorityPlan(ctx, emptyStore, ""); err == nil {
		t.Fatal("expected error when no implicit plan exists")
	}

	pausedStore := &mockWorkflowStorage{
		listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Filters[objects.FieldKeyStatus] == objects.ObjectStatusPaused {
				return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "PRI-PAUSED"}}}, nil
			}
			return &storage.QueryResult{}, nil
		},
	}
	if id, err := ResolvePriorityPlan(ctx, pausedStore, ""); err != nil || id != "PRI-PAUSED" {
		t.Fatalf("expected PRI-PAUSED, got (%q, %v)", id, err)
	}
}

func TestDependencyTreeResolver_Errors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	errCases := []struct {
		name  string
		store TreeStorage
	}{
		{"read error", &mockWorkflowStorage{readFn: func(string) (map[string]any, error) { return nil, errors.New("read err") }}},
		{"nil plan", &mockWorkflowStorage{readFn: func(string) (map[string]any, error) { return nil, nil }}},
	}
	for _, tc := range errCases {
		if _, err := NewDependencyTreeResolver(tc.store).Resolve(ctx, "PRI-1"); err == nil {
			t.Fatalf("expected error for %s", tc.name)
		}
	}

	failKinds := []string{objects.KindBacklogItem, objects.KindGoal, objects.KindRequirement, objects.KindCriteria}
	for _, failKind := range failKinds {
		store := &mockWorkflowStorage{
			readFn: func(id string) (map[string]any, error) { return map[string]any{objects.FieldKeyID: id}, nil },
			listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
				if filter.Kind == failKind {
					return nil, errors.New("list error")
				}
				return &storage.QueryResult{}, nil
			},
		}
		if _, err := NewDependencyTreeResolver(store).Resolve(ctx, "PRI-1"); err == nil {
			t.Fatalf("expected list error when listing %s", failKind)
		}
	}
}

func sampleTreeStorage() *mockWorkflowStorage {
	return &mockWorkflowStorage{
		readFn: func(id string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: id, objects.FieldKeyTitle: "Plan One", objects.FieldKeyStatus: "active"}, nil
		},
		listFn: func(filter storage.ListFilter) (*storage.QueryResult, error) {
			switch filter.Kind {
			case objects.KindBacklogItem:
				return &storage.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyID: "BLI-REQ", objects.FieldKeyTitle: "Via Req", objects.FieldKeyStatus: "pending", objects.FieldKeyPriorityPlanRef: "PRI-1", objects.FieldKeyRequirementRefs: []string{"REQ-1"}, objects.FieldKeyCriteriaRefs: []any{"CRIT-1", "CRIT-MISSING"}},
					{objects.FieldKeyID: "BLI-GOAL", objects.FieldKeyTitle: "Direct Goal", objects.FieldKeyStatus: "done", objects.FieldKeyPriorityPlanRefs: []any{"PRI-1"}, objects.FieldKeyGoalRefs: []string{"GOAL-1", "GOAL-MISSING"}},
					{objects.FieldKeyID: "BLI-ORPHAN", objects.FieldKeyTitle: "Orphan", objects.FieldKeyStatus: "pending", objects.FieldKeyPriorityPlanRef: "PRI-1"},
					{objects.FieldKeyID: "BLI-OTHER", objects.FieldKeyTitle: "Other Plan", objects.FieldKeyStatus: "pending", objects.FieldKeyPriorityPlanRef: "PRI-2"},
				}}, nil
			case objects.KindGoal:
				return &storage.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyID: "GOAL-1", objects.FieldKeyTitle: "Goal One", objects.FieldKeyStatus: "active", objects.FieldKeyPriorityPlanRef: "PRI-1"},
					{objects.FieldKeyID: "GOAL-2", objects.FieldKeyTitle: "Goal Two", objects.FieldKeyStatus: "active", objects.FieldKeyRelatedObjectRefs: []string{"PRI-1"}},
				}}, nil
			case objects.KindRequirement:
				return &storage.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyID: "REQ-1", objects.FieldKeyTitle: "Req One", objects.FieldKeyStatus: "active", objects.FieldKeyGoalRefs: []string{"GOAL-1"}, objects.FieldKeyCriteriaRefs: []string{"CRIT-2"}},
				}}, nil
			case objects.KindCriteria:
				return &storage.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyID: "CRIT-1", objects.FieldKeyTitle: "Crit One", objects.FieldKeyStatus: "verified"},
					{objects.FieldKeyID: "CRIT-2", objects.FieldKeyTitle: "Crit Two", objects.FieldKeyStatus: "pending"},
				}}, nil
			}
			return &storage.QueryResult{}, nil
		},
	}
}

func TestDependencyTreeResolver_AssembleAndPrintTree(t *testing.T) {
	t.Parallel()

	root, err := NewDependencyTreeResolver(sampleTreeStorage()).Resolve(t.Context(), "PRI-1")
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if root.ID != "PRI-1" || len(root.Children) != 3 {
		t.Fatalf("expected 3 top-level children (GOAL-1, GOAL-2, BLI-ORPHAN), got %d", len(root.Children))
	}
	if got := CountTotalDescendants(root); got != 8 {
		t.Fatalf("expected 8 total descendants, got %d", got)
	}

	var full strings.Builder
	PrintTree(&full, root, "", true, 0, 5)
	fullOut := full.String()
	for _, want := range []string{"PRI-1 [active]", "GOAL-1", "REQ-1", "BLI-REQ", "CRIT-1", "CRIT-2", "BLI-GOAL", "GOAL-2", "BLI-ORPHAN"} {
		if !strings.Contains(fullOut, want) {
			t.Fatalf("full tree output missing %q:\n%s", want, fullOut)
		}
	}

	var rolled strings.Builder
	PrintTree(&rolled, root, "", true, 0, 1)
	rolledOut := rolled.String()
	if !strings.Contains(rolledOut, "├── ... (+3 rolled up dependencies)") {
		t.Fatalf("expected rolled up non-last branch in output:\n%s", rolledOut)
	}
	// Also cover rolled-up last child branch.
	lastRollNode := &TreeNode{
		ID: "ROOT", Status: "active", Title: "Root",
		Children: []*TreeNode{{
			ID: "CHILD", Status: "active", Title: "Child",
			Children: []*TreeNode{{ID: "LEAF", Status: "done", Title: "Leaf"}},
		}},
	}
	var lastRolled strings.Builder
	PrintTree(&lastRolled, lastRollNode, "", true, 0, 0)
	if !strings.Contains(lastRolled.String(), "└── ... (+1 rolled up dependencies)") {
		t.Fatalf("expected rolled up last branch:\n%s", lastRolled.String())
	}
}

func TestToStringSlice(t *testing.T) {
	t.Parallel()

	if ToStringSlice(nil) != nil || ToStringSlice("") != nil || ToStringSlice(123) != nil {
		t.Fatal("expected nil for nil, empty string, and unsupported type")
	}
	if got := ToStringSlice("single"); len(got) != 1 || got[0] != "single" {
		t.Fatalf("unexpected single string slice: %v", got)
	}
	if got := ToStringSlice([]string{"a", "b"}); len(got) != 2 {
		t.Fatalf("unexpected []string slice: %v", got)
	}
	if got := ToStringSlice([]any{"a", "", 99, "b"}); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("unexpected []any slice: %v", got)
	}
}
