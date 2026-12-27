package scheduler

import (
	"testing"
	"time"

	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
)

func TestFormatTriggerDefinitionLine(t *testing.T) {
	t.Parallel()
	job := &schedulerpkg.ScheduledJob{ID: "SCH-REV", CommandArgs: []string{"-c", "echo v2"}}
	if got, want := formatTriggerDefinitionLine(job), "Definition revision: "+job.DefinitionRevision()+"\n"; got != want {
		t.Errorf("without updated_at: got %q, want %q", got, want)
	}

	job.UpdatedAt = time.Date(2026, 12, 26, 10, 0, 0, 0, time.FixedZone("x", 3600))
	want := "Definition revision: " + job.DefinitionRevision() + " (updated_at 2026-12-26T09:00:00Z)\n"
	if got := formatTriggerDefinitionLine(job); got != want {
		t.Errorf("with updated_at: got %q, want %q", got, want)
	}
}

func TestTriggerDefinitionLine_OutsideProjectIsEmpty(t *testing.T) {
	t.Parallel()
	if got := triggerDefinitionLine(t.TempDir(), "SCH-REV"); got != emptyValue {
		t.Errorf("expected no definition line outside a project, got %q", got)
	}
	if got := triggerDefinitionLine(emptyValue, "SCH-REV"); got != emptyValue {
		t.Errorf("expected no definition line without a project root, got %q", got)
	}
}
