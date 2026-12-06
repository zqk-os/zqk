package verification

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCommandExitCodeStrategy_ExecutesOnceAndPreservesEnvOnFailure(t *testing.T) {
	dir := t.TempDir()
	counterFile := filepath.Join(dir, "runs.log")
	scriptPath := filepath.Join(dir, "fail_once.sh")
	script := "#!/bin/sh\necho \"run:${ZQK_TASK_ID}\" >> " + counterFile + "\necho \"diag-task=${ZQK_TASK_ID}\"\nexit 1\n"
	if err := fileutil.WriteFile(scriptPath, []byte(script), paths.FilePerm700); err != nil {
		t.Fatalf("write script: %v", err)
	}

	strat := &CommandExitCodeStrategy{}
	res, err := strat.Verify(context.Background(), nil, nil, map[string]any{
		objects.FieldKeyCommand: scriptPath,
		"task_id":               "TASK-SINGLE-EXEC",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed {
		t.Fatalf("expected failure, got passed: %s", res.Feedback)
	}
	if !strings.Contains(res.Feedback, "diag-task=TASK-SINGLE-EXEC") {
		t.Fatalf("expected diagnostic output to preserve ZQK_TASK_ID env, got: %s", res.Feedback)
	}
	raw, err := fileutil.ReadFile(counterFile)
	if err != nil {
		t.Fatalf("read counter file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected command to execute exactly once, ran %d times: %q", len(lines), string(raw))
	}
}

func TestASTSemanticMatchStrategy_CanceledContextStopsWalk(t *testing.T) {
	dir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(dir, "sample.go"), []byte("package sample\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	strat := &ASTSemanticMatchStrategy{}
	res, err := strat.Verify(ctx, nil, nil, map[string]any{
		"config": map[string]any{
			"target_paths":       []any{dir},
			"forbidden_patterns": []any{"forbidden"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed {
		t.Fatalf("expected canceled context to fail verification, got passed: %s", res.Feedback)
	}
}

func TestQueryMetricAndStateNegation_NilProviderAndIntThresholds(t *testing.T) {
	ctx := context.Background()

	qm := &QueryMetricStrategy{}
	res, err := qm.Verify(ctx, nil, nil, map[string]any{
		"config": map[string]any{
			"query":     "MATCH (n) RETURN count(n) AS count",
			"threshold": 1,
			"operator":  ">=",
		},
	})
	if err != nil || res.Passed || !strings.Contains(res.Feedback, "storage provider is nil") {
		t.Fatalf("expected nil provider failure for QueryMetricStrategy, got res=%+v err=%v", res, err)
	}

	sn := &StateNegationStrategy{}
	res, err = sn.Verify(ctx, nil, nil, map[string]any{
		"config": map[string]any{
			objects.FieldKeyTargetKind:   "backlog_item",
			objects.FieldKeyTargetStatus: "blocked",
		},
	})
	if err != nil || res.Passed || !strings.Contains(res.Feedback, "storage provider is nil") {
		t.Fatalf("expected nil provider failure for StateNegationStrategy, got res=%+v err=%v", res, err)
	}

	mockSP := &mockStorageProvider{
		queryResult: &storage.QueryResult{
			Objects: []map[string]any{{"count": 3}},
		},
	}
	res, err = qm.Verify(ctx, nil, mockSP, map[string]any{
		"config": map[string]any{
			"query":     "MATCH (n) RETURN count(n) AS count",
			"threshold": 5, // int threshold (previously silently treated as 0)
			"operator":  ">=",
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed {
		t.Fatalf("expected int threshold 5 to fail when count=3, got passed: %s", res.Feedback)
	}

	res, err = qm.Verify(ctx, nil, mockSP, map[string]any{
		"config": map[string]any{
			"query":     "MATCH (n) RETURN count(n) AS count",
			"threshold": "not-a-number",
			"operator":  ">=",
		},
	})
	if err != nil || res.Passed || !strings.Contains(res.Feedback, "Invalid or missing numeric") {
		t.Fatalf("expected invalid threshold failure, got res=%+v err=%v", res, err)
	}
}
