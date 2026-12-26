package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

func TestReleaseCoverageExtraAutoTransition(t *testing.T) {
	root := t.TempDir()
	store, err := storagepkg.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	ctx := context.Background()
	handler := NewAutoTransitionHandler(store)
	job := &ScheduledJob{ID: "SCH-auto-transition"}

	if err := handler.Execute(ctx, job); err != nil {
		t.Fatalf("auto transition without event data: %v", err)
	}
	if err := handler.Execute(context.WithValue(ctx, evtDataKey{}, "invalid"), job); err == nil || !strings.Contains(err.Error(), "invalid event data") {
		t.Fatalf("invalid event data error = %v", err)
	}
	if err := handler.Execute(context.WithValue(ctx, evtDataKey{}, map[string]any{objects.FieldKeyStatus: "in_progress"}), job); err != nil {
		t.Fatalf("incomplete event: %v", err)
	}

	event := map[string]any{
		objects.FieldKeyStatus: "passing",
		"backlog_item_refs":    []any{"BLI-auto-missing", "", 12},
		"requirement_refs":     []string{"REQ-auto-missing", ""},
	}
	err = handler.Execute(context.WithValue(ctx, evtDataKey{}, event), job)
	if err == nil || !strings.Contains(err.Error(), "BLI-auto-missing") || !strings.Contains(err.Error(), "REQ-auto-missing") {
		t.Fatalf("auto transition with missing parents error = %v", err)
	}
}

func TestReleaseCoverageExtraHourglassCleanupSkipsUnrelatedProcesses(t *testing.T) {
	handler := NewHourglassCleanupHandler()
	if err := handler.Execute(context.Background(), nil); err != nil {
		t.Fatalf("hourglass cleanup without project root: %v", err)
	}
	if err := handler.Execute(context.Background(), &ScheduledJob{ID: "SCH-hourglass-no-root"}); err != nil {
		t.Fatalf("hourglass cleanup job without project root: %v", err)
	}

	root := t.TempDir()
	projectHandler := NewHourglassCleanupHandlerForProject(root)
	job := &ScheduledJob{
		ID: "SCH-hourglass",
		EnvironmentVariables: map[string]string{
			"HOURGLASS_CUTOFF_MINUTES":    "100000",
			"HOURGLASS_TARGET_SUBSTRINGS": "release-coverage-no-such-process, ",
		},
	}
	if err := projectHandler.Execute(context.Background(), job); err != nil {
		t.Fatalf("hourglass cleanup: %v", err)
	}

	envHandler := NewHourglassCleanupHandler()
	envJob := &ScheduledJob{
		ID: "SCH-hourglass-env",
		EnvironmentVariables: map[string]string{
			"HOURGLASS_CUTOFF_MINUTES": "invalid",
		},
	}
	envJob.EnvironmentVariables["ZQK_PROJECT_ROOT"] = root
	if err := envHandler.Execute(context.Background(), envJob); err != nil {
		t.Fatalf("hourglass cleanup using job project root: %v", err)
	}
}
