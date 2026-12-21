package system

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStatusTableFormatting_RendersProjectHealthAndPlan(t *testing.T) {
	if got := formatStatusTableHeader(); !strings.Contains(got, "ZQK Project Status") {
		t.Errorf("header = %q", got)
	}
	project := formatStatusTableProject(map[string]any{"project": "demo", "root": "/tmp/demo"})
	if !strings.Contains(project, "Project: demo") || !strings.Contains(project, "Root: /tmp/demo") {
		t.Errorf("project section = %q", project)
	}
	if got := formatStatusTableProject(map[string]any{}); got != "" {
		t.Errorf("empty project section = %q", got)
	}

	statusCases := []struct {
		name string
		data map[string]any
		want string
	}{
		{"missing status", map[string]any{}, ""},
		{"incomplete with message", map[string]any{"status": projectStatusIncomplete, "message": "run init"}, "Status: ⚠️  run init"},
		{"incomplete default", map[string]any{"status": projectStatusIncomplete}, "Incomplete"},
		{"no health", map[string]any{"status": "initialized"}, "✅ Initialized"},
		{"critical blocking", map[string]any{"status": "initialized", "system_health": map[string]any{"status": "critical", "blocking_issues": 3}}, "3 blocking issue(s) detected"},
		{"error message", map[string]any{"status": "initialized", "system_health": map[string]any{"status": "error", "error": "check crashed"}}, "check crashed"},
		{"critical default", map[string]any{"status": "initialized", "system_health": map[string]any{"status": "critical"}}, "blocking issues detected"},
		{"degraded", map[string]any{"status": "initialized", "system_health": map[string]any{"status": "degraded"}}, "health check timed out"},
		{"scheduler stopped", map[string]any{"status": "initialized", "system_health": map[string]any{"status": "healthy", "scheduler": map[string]any{"running": false}}}, "Scheduler daemon stopped"},
		{"warnings", map[string]any{"status": "initialized", "system_health": map[string]any{"status": "warning", "warnings": 2}}, "2 warnings"},
		{"warnings without count", map[string]any{"status": "initialized", "system_health": map[string]any{"status": "warning"}}, "warnings detected"},
		{"healthy", map[string]any{"status": "initialized", "system_health": map[string]any{"status": "healthy", "scheduler": map[string]any{"running": true}}}, "Initialized (Healthy)"},
	}
	for _, tc := range statusCases {
		if got := formatStatusTableStatus(tc.data); !strings.Contains(got, tc.want) || (tc.want == "" && got != "") {
			t.Errorf("%s: status = %q, want %q", tc.name, got, tc.want)
		}
	}

	if got := formatStatusTableHealth(map[string]any{}); got != "" {
		t.Errorf("missing health = %q", got)
	}
	health := formatStatusTableHealth(map[string]any{"system_health": map[string]any{
		"scheduler":       map[string]any{"running": false},
		"status":          "critical",
		"blocking_issues": 2,
		"warnings":        4,
		"error":           "daemon unavailable",
	}})
	for _, want := range []string{"Scheduler: stopped", "Health Status: critical", "Blocking Issues: 2", "Warnings: 4", "Error: daemon unavailable"} {
		if !strings.Contains(health, want) {
			t.Errorf("health section missing %q:\n%s", want, health)
		}
	}
	if got := formatStatusTableHealth(map[string]any{"system_health": map[string]any{"scheduler": map[string]any{"running": true}}}); !strings.Contains(got, "Scheduler: running") {
		t.Errorf("running scheduler = %q", got)
	}

	if got := formatStatusTablePlan(map[string]any{}); got != "" {
		t.Errorf("missing plan = %q", got)
	}
	if got := formatStatusTablePlan(map[string]any{"current_priority_plan": map[string]any{"id": "PRI-1"}}); got != "" {
		t.Errorf("plan without title = %q", got)
	}
	plan := formatStatusTablePlan(map[string]any{"current_priority_plan": map[string]any{"id": "PRI-1", "title": "Plan", "backlog_items": 5}})
	if !strings.Contains(plan, "Current Priority Plan: PRI-1 - Plan (5 backlog items)") {
		t.Errorf("plan = %q", plan)
	}

	if got := formatStatusTableCapReview(map[string]any{}); got != "" {
		t.Errorf("missing CAP review = %q", got)
	}
	cap := formatStatusTableCapReview(map[string]any{"cap_review": map[string]any{
		"timestamp":              "2026-12-20T00:00:00Z",
		"system_check":           true,
		"system_check_effective": false,
		"freshness":              "stale",
		"stale":                  true,
		"scheduler_health":       true,
		"tests_passed":           false,
		"errors":                 []any{"check failed"},
	}})
	for _, want := range []string{"Timestamp: 2026-12-20T00:00:00Z", "System Check: true", "System Check (effective): false", "Freshness: stale", "Stale: true", "Scheduler Health: true", "Tests Passed: false", "- check failed"} {
		if !strings.Contains(cap, want) {
			t.Errorf("CAP review missing %q:\n%s", want, cap)
		}
	}

	if got := formatStatusTableStorage(map[string]any{}); got != "" {
		t.Errorf("missing storage = %q", got)
	}
	storageText := formatStatusTableStorage(map[string]any{"storage": map[string]any{
		"backend":       "file",
		"data_dir":      ".zqk/process",
		"object_counts": map[string]int{"backlog_item": 7},
	}})
	for _, want := range []string{"Backend: file", "Data Directory: .zqk/process", "backlog_item: 7 objects"} {
		if !strings.Contains(storageText, want) {
			t.Errorf("storage section missing %q:\n%s", want, storageText)
		}
	}

	if got := formatStatusTableActivity(map[string]any{"recent_activity": []string{}}); got != "" {
		t.Errorf("empty activity = %q", got)
	}
	if got := formatStatusTableActivity(map[string]any{"recent_activity": []string{"created BLI-1"}}); !strings.Contains(got, "- created BLI-1") {
		t.Errorf("activity = %q", got)
	}
}

func TestStatusHelpers_ReportProjectStateForInitializedAndMissingProjects(t *testing.T) {
	missing := t.TempDir()
	status, message := determineProjectStatus(missing)
	if status != projectStatusIncomplete || message == "" {
		t.Errorf("missing project status = %q, %q", status, message)
	}
	if name := getProjectName(filepath.Join(missing, "named-project")); name == "" {
		t.Error("project name should not be empty")
	}

	initialized := t.TempDir()
	configPath := filepath.Join(initialized, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(configPath, []byte("project_name: status-project\n")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(initialized, paths.ProcessDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if status, _ := determineProjectStatus(initialized); status == projectStatusIncomplete {
		t.Errorf("initialized project status = %q", status)
	}

	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(context.Background())
	ctx := cli.ContextForProjectRoot(initialized)
	cli.SetContext(cmd, ctx)
	if root, err := getProjectRoot(ctx); err != nil || root == "" {
		t.Errorf("project root = %q, %v", root, err)
	}
	data, err := buildStatusData(cmd, ctx, true)
	if err != nil {
		t.Fatalf("buildStatusData: %v", err)
	}
	if _, ok := data[objects.FieldKeyStatus]; !ok {
		t.Errorf("status data lacks status: %#v", data)
	}
	info := buildStorageInfo(cmd, ctx)
	if info["backend"] == nil && len(info) == 0 {
		t.Error("storage info is empty")
	}
	if plan := getCurrentPriorityPlan(cmd, initialized); plan != nil {
		if _, ok := plan[objects.FieldKeyID]; !ok && len(plan) > 0 {
			t.Logf("priority plan without id: %#v", plan)
		}
	}
	_ = getRecentActivity(initialized)
	if binary := resolveStatusCheckBinary(initialized); binary == "" {
		t.Error("status check binary should resolve to a command")
	}
	fast := getSystemHealthDataMCPFast(initialized)
	if len(fast) == 0 {
		t.Error("fast health data is empty")
	}
	health := getSystemHealthData(initialized)
	if len(health) == 0 {
		t.Error("health data is empty")
	}
}
