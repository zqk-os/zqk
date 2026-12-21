package agent

import (
	"bytes"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/workflow/batchdag"
)

func TestReleaseCoverageRenderCAPWaitText(t *testing.T) {
	var out bytes.Buffer
	err := renderCAPWaitText(&out, capWaitPayload{
		Event:          "stage_advanced",
		Stage:          "review",
		CompletedStage: "implementation",
		PlanID:         "PRI-1",
		NextStep:       "verify",
		Source:         "heartbeat",
		Seq:            7,
		Timestamp:      "2026-12-20T12:00:00Z",
	})
	if err != nil {
		t.Fatalf("renderCAPWaitText: %v", err)
	}
	for _, want := range []string{
		"CAP Wait Event: stage_advanced",
		"stage:      review",
		"completed:  implementation",
		"plan_id:    PRI-1",
		"next_step:  verify",
		"source:     heartbeat",
		"seq:        7",
		"timestamp:  2026-12-20T12:00:00Z",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := renderCAPWaitText(&out, capWaitPayload{Event: "timeout"}); err != nil {
		t.Fatalf("minimal render: %v", err)
	}
	if strings.TrimSpace(out.String()) != "CAP Wait Event: timeout" {
		t.Fatalf("minimal output = %q", out.String())
	}

	if got := capWaitStringField(nil, "stage"); got != "" {
		t.Errorf("nil map field = %q", got)
	}
}

func TestReleaseCoverageParallelBatchPlanText(t *testing.T) {
	root := t.TempDir()
	items := []map[string]any{
		{objects.FieldKeyID: "BLI-1", objects.FieldKeyTitle: "First task", objects.FieldKeyKind: objects.KindBacklogItem},
		{objects.FieldKeyID: "BLI-2", objects.FieldKeyTitle: "Second task", objects.FieldKeyKind: objects.KindBacklogItem},
	}
	plan := buildParallelBatchPlan(root, "PRI-1", items, map[string]string{"BLI-1": "ATK-1"})
	if plan == nil {
		t.Fatal("buildParallelBatchPlan returned nil")
	}
	if plan.PlanID != "PRI-1" {
		t.Fatalf("plan id = %q", plan.PlanID)
	}
	if plan.TotalTasks != 2 {
		t.Fatalf("total tasks = %d, want 2", plan.TotalTasks)
	}

	plan.Waves = append(plan.Waves, batchdag.BatchWave{
		Wave: 9,
		Tasks: []batchdag.BatchTask{{
			ID:              "BLI-3",
			Title:           "Dependent task",
			Branch:          "task/bli-3",
			WorktreePath:    "/tmp/wt-bli-3",
			ConflictDomains: []string{"pkg/scheduler"},
			DependsOn:       []string{"BLI-1"},
		}},
	})
	text := formatParallelBatchPlanText("Release plan", plan)
	for _, want := range []string{
		"Parallel Batch DAG for Priority Plan: Release plan (PRI-1)",
		"Plan Branch :",
		"BLI-3: Dependent task",
		"branch   : task/bli-3",
		"worktree : /tmp/wt-bli-3",
		"domains  : pkg/scheduler",
		"depends  : BLI-1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("batch plan text missing %q:\n%s", want, text)
		}
	}
}
