package bldr_v2

import (
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// TestSchedulerJobBuilder_JobTypeEnumMatchesYAMLSpec_Issue2714 ensures the compiled
// SchedulerJobBuilder job_type enum never drifts behind .zqk/specs/objects/kernel/scheduler_job.yaml.
func TestSchedulerJobBuilder_JobTypeEnumMatchesYAMLSpec_Issue2714(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate current test file")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
	specPath := filepath.Join(repoRoot, ".zqk", "specs", "objects", "kernel", "scheduler_job.yaml")

	raw, err := fileutil.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read scheduler_job.yaml: %v", err)
	}

	var parsed struct {
		Fields map[string]struct {
			Validation struct {
				Enum []string `yaml:"enum"`
			} `yaml:"validation"`
		} `yaml:"fields"`
	}
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal scheduler_job.yaml: %v", err)
	}
	wantEnum := parsed.Fields["job_type"].Validation.Enum
	if len(wantEnum) == 0 {
		t.Fatal("scheduler_job.yaml job_type enum is empty")
	}

	spec := NewSchedulerJobBuilder().Build()
	rawField, ok := spec.Fields["job_type"]
	if !ok || rawField == nil {
		t.Fatal("SchedulerJobBuilder missing job_type field")
	}
	fieldMap, ok := rawField.(map[string]any)
	if !ok {
		t.Fatalf("expected job_type field to be map[string]any, got %T", rawField)
	}
	valMap, ok := fieldMap["validation"].(map[string]any)
	if !ok {
		t.Fatalf("expected job_type validation to be map[string]any, got %T", fieldMap["validation"])
	}
	rawEnum, ok := valMap["enum"].([]any)
	if !ok {
		t.Fatalf("expected job_type validation.enum to be []any, got %T", valMap["enum"])
	}
	gotEnum := make([]string, 0, len(rawEnum))
	for _, v := range rawEnum {
		gotEnum = append(gotEnum, fmt.Sprint(v))
	}

	if !reflect.DeepEqual(gotEnum, wantEnum) {
		t.Fatalf("SchedulerJobBuilder job_type enum drifted from scheduler_job.yaml:\ngot (%d):  %v\nwant (%d): %v", len(gotEnum), gotEnum, len(wantEnum), wantEnum)
	}

	// Verify all nine previously missing job types validate cleanly and invalid values
	// surface the full allowed enum list without 5-item truncation.
	for _, jt := range []string{
		"log_rotation",
		"peer_ack_timeout_audit",
		"mesh_lease_supervision",
		"agent_sync",
		"watchdog_evaluation",
		"passive_test_sweeper",
		"capacity_scaling",
		"strategic_pulse",
		"test_io",
	} {
		if verr := validation.ValidateEnumField("job_type", jt, rawEnum); verr != nil {
			t.Errorf("expected job_type %q to pass enum validation, got %v", jt, verr.Message)
		}
	}

	verr := validation.ValidateEnumField("job_type", "nonexistent_job_type", rawEnum)
	if verr == nil {
		t.Fatal("expected invalid job_type to fail validation")
	}
	for _, jt := range []string{"log_rotation", "passive_test_sweeper", "test_io"} {
		if !containsSubstring(verr.Message, jt) {
			t.Errorf("expected enum validation error to include full allowed list (missing %q): %s", jt, verr.Message)
		}
	}
}

func containsSubstring(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexSubstring(s, sub) >= 0)
}

func indexSubstring(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
