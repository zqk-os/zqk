package scenario

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newQuietExecutor() *Executor {
	logger := logging.NewLogger(io.Discard, logging.DebugLevel, logging.NewTextFormatter(context.Background()))
	return NewExecutor(logger)
}

func TestExecutor_Run_ContextCanceledRecordsPipelineExecutionStep(t *testing.T) {
	executor := newQuietExecutor()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res := executor.Run(ctx, Scenario{
		Name: "Canceled Scenario",
		Steps: []Step{
			{Name: "Never runs", Type: StepTypeRegex, Pattern: "x", Target: "x"},
		},
	})

	if res.Success {
		t.Fatal("expected canceled scenario to fail")
	}
	if len(res.StepResults) == 0 || res.StepResults[len(res.StepResults)-1].StepName != "pipeline_execution" {
		t.Fatalf("expected pipeline_execution failure step, got %+v", res.StepResults)
	}
}

func TestExecutor_StepTypeAndExpectErrorBoundaries(t *testing.T) {
	executor := newQuietExecutor()

	// Unknown step type
	res := executor.Run(context.Background(), Scenario{
		Name: "Unknown Step Type",
		Steps: []Step{
			{Name: "Unknown", Type: StepType("bogus")},
		},
	})
	if res.Success || len(res.StepResults) != 1 || !strings.Contains(res.StepResults[0].Error, "unknown step type") {
		t.Fatalf("expected unknown step type failure, got %+v", res)
	}

	// ExpectError=true but step succeeds
	res = executor.Run(context.Background(), Scenario{
		Name: "Unexpected Success",
		Steps: []Step{
			{Name: "Should fail", Type: StepTypeRegex, Pattern: "^ok$", Target: "ok", ExpectError: true},
		},
	})
	if res.Success || len(res.StepResults) != 1 || !strings.Contains(res.StepResults[0].Error, "expected error but step succeeded") {
		t.Fatalf("expected unexpected-success error, got %+v", res)
	}
}

func TestExecutor_CommandEnvAndRegexAndExistsBoundaries(t *testing.T) {
	executor := newQuietExecutor()

	// Command with Env map + explicit regex Target
	res := executor.Run(context.Background(), Scenario{
		Name: "Env And Explicit Target",
		Steps: []Step{
			{
				Name:    "Echo Env",
				Type:    StepTypeCommand,
				Command: "sh",
				Args:    []string{"-c", "printf '%s' \"$ZQK_SCEN_TEST_ENV\""},
				Env:     map[string]string{"ZQK_SCEN_TEST_ENV": "env-ok"},
			},
			{
				Name:    "Match Previous",
				Type:    StepTypeRegex,
				Pattern: "^env-ok$",
			},
			{
				Name:    "Match Explicit Target",
				Type:    StepTypeRegex,
				Pattern: "explicit",
				Target:  "explicit value",
			},
		},
	})
	if !res.Success {
		t.Fatalf("expected scenario with env and explicit target to succeed, got %+v", res)
	}

	// Regex error cases: empty pattern, invalid pattern, mismatch
	for _, tc := range []struct {
		name    string
		step    Step
		wantErr string
	}{
		{"empty pattern", Step{Name: "empty", Type: StepTypeRegex, Target: "abc"}, "regex pattern cannot be empty"},
		{"invalid pattern", Step{Name: "invalid", Type: StepTypeRegex, Pattern: "[unclosed", Target: "abc"}, "invalid regex pattern"},
		{"mismatch", Step{Name: "mismatch", Type: StepTypeRegex, Pattern: "^xyz$", Target: "abc"}, "output did not match pattern"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := executor.Run(context.Background(), Scenario{Name: tc.name, Steps: []Step{tc.step}})
			if r.Success || len(r.StepResults) != 1 || !strings.Contains(r.StepResults[0].Error, tc.wantErr) {
				t.Fatalf("expected error containing %q, got %+v", tc.wantErr, r)
			}
		})
	}

	// Exists error cases: empty target, missing file, stat error (ENOTDIR via file-as-parent)
	tmpFile := filepath.Join(t.TempDir(), "regular.txt")
	if err := fileutil.WriteFile(tmpFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	for _, tc := range []struct {
		name    string
		target  string
		wantErr string
	}{
		{"empty target", "", "exists target cannot be empty"},
		{"missing file", filepath.Join(t.TempDir(), "does-not-exist"), "target does not exist"},
		{"stat error not a dir", filepath.Join(tmpFile, "child"), "failed to check target existence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := executor.Run(context.Background(), Scenario{
				Name:  tc.name,
				Steps: []Step{{Name: tc.name, Type: StepTypeExists, Target: tc.target}},
			})
			if r.Success || len(r.StepResults) != 1 || !strings.Contains(r.StepResults[0].Error, tc.wantErr) {
				t.Fatalf("expected error containing %q, got %+v", tc.wantErr, r)
			}
		})
	}
}
