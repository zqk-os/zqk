package object

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestPromoteReadbackAndDirection_RejectUnchangedAndBackwardMoves(t *testing.T) {
	if err := validatePromoteReadbackStatus("BLI-1", "planned", "in_progress", " Planned "); err == nil || !strings.Contains(err.Error(), "did not persist") {
		t.Errorf("unchanged readback = %v", err)
	}
	if err := validatePromoteReadbackStatus("BLI-1", "planned", "in_progress", "in_progress"); err != nil {
		t.Errorf("changed readback = %v", err)
	}

	lifecycle := &objects.Lifecycle{
		Statuses: []objects.Status{
			{Value: "originated"},
			{Value: "planned"},
			{Value: "in_progress"},
			{Value: "complete", Terminal: true},
		},
		PercentComplete: objects.PercentCompleteConfig{DefaultByStatus: map[string]any{
			"originated":  0,
			"planned":     20,
			"in_progress": 50,
			"complete":    100,
		}},
	}
	if err := checkPromoteExplicitTargetDirection("BLI-1", objects.KindBacklogItem, lifecycle, "planned", 20, ""); err != nil {
		t.Errorf("empty target = %v", err)
	}
	if err := checkPromoteExplicitTargetDirection("BLI-1", objects.KindBacklogItem, lifecycle, "planned", 20, "PLANNED"); err != nil {
		t.Errorf("same target = %v", err)
	}
	if err := checkPromoteExplicitTargetDirection("BLI-1", objects.KindBacklogItem, lifecycle, "planned", 20, objects.ObjectStatusArchived); err != nil {
		t.Errorf("archived target = %v", err)
	}
	if err := checkPromoteExplicitTargetDirection("BLI-1", objects.KindBacklogItem, lifecycle, "planned", 20, "unknown_status"); err != nil {
		t.Errorf("unknown target = %v", err)
	}
	if err := checkPromoteExplicitTargetDirection("BLI-1", objects.KindBacklogItem, lifecycle, "in_progress", 50, "planned"); err == nil || !strings.Contains(err.Error(), "cannot promote backwards") {
		t.Errorf("backward target = %v", err)
	}
	if err := checkPromoteExplicitTargetDirection("BLI-1", objects.KindBacklogItem, lifecycle, "planned", 20, "in_progress"); err != nil {
		t.Errorf("forward target = %v", err)
	}
}

func TestPromoteProgressWriter_UsesStderrForStructuredOutput(t *testing.T) {
	for _, format := range []string{"json", "yaml"} {
		cmd := &cobra.Command{Use: "promote"}
		cmd.Flags().String("format", "text", "format")
		if err := cmd.Flags().Set("format", format); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		if cli.GetFormat(cmd) == cli.FormatJSON || cli.GetFormat(cmd) == cli.FormatYAML {
			if promoteProgressWriter(cmd) != cmd.ErrOrStderr() {
				t.Errorf("format %s should write progress to stderr", format)
			}
		}
	}
	cmd := &cobra.Command{Use: "promote"}
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	if promoteProgressWriter(cmd) != cmd.OutOrStdout() {
		t.Error("text output should write progress to stdout")
	}
}

func TestFormatStuckPromote_ExplainsFiltersAndRejections(t *testing.T) {
	noGraph := formatStuckPromote("BLI-1", promoteStuckDiag{CurrentStatus: "planned", CurrentPercent: 20}, nil, nil)
	for _, want := range []string{"BLI-1 cannot promote past 'planned'", "no graph neighbors", "No further lifecycle statuses"} {
		if !strings.Contains(noGraph, want) {
			t.Errorf("stuck message missing %q:\n%s", want, noGraph)
		}
	}

	emptyGraph := formatStuckPromote("BLI-2", promoteStuckDiag{Kind: "backlog_item", CurrentStatus: "planned", UsedTransitionGraph: true}, nil, nil)
	if !strings.Contains(emptyGraph, "(kind backlog_item)") || !strings.Contains(emptyGraph, "no one-hop promote edges") {
		t.Errorf("empty graph message:\n%s", emptyGraph)
	}

	missingDefaults := formatStuckPromote("BLI-3", promoteStuckDiag{
		CurrentStatus:          "planned",
		UsedTransitionGraph:    true,
		GraphNeighbors:         []string{"in_progress"},
		SkippedByPercent:       []string{"in_progress (0)"},
		MissingPercentDefaults: true,
		SkippedNonProgress:     []string{"deferred"},
		ProbeOrder:             []string{"deferred"},
	}, nil, nil)
	for _, want := range []string{"Lifecycle one-hop edges from 'planned': in_progress", "Skipped (not strictly forward", "default_by_status is empty/missing", "Skipped (archive/system/non-progress statuses): deferred", "Probed candidates: deferred", "All probe candidates were non-progress"} {
		if !strings.Contains(missingDefaults, want) {
			t.Errorf("missing defaults message missing %q:\n%s", want, missingDefaults)
		}
	}

	raisePercent := formatStuckPromote("BLI-4", promoteStuckDiag{CurrentStatus: "planned", CurrentPercent: 20, SkippedByPercent: []string{"review"}}, nil, nil)
	if !strings.Contains(raisePercent, "raise percent_complete.default_by_status") {
		t.Errorf("percent fix message:\n%s", raisePercent)
	}

	terminal := formatStuckPromote("BLI-5", promoteStuckDiag{
		CurrentStatus:  "complete",
		CurrentPercent: 100,
		GraphNeighbors: []string{objects.ObjectStatusArchived},
	}, []string{"archived", "review"}, map[string]string{"archived": "archive rejected", "review": "review rejected"})
	for _, want := range []string{"never auto-archives", "object demote BLI-5", "Rejected candidates (nearest first):", "- review: review rejected", "- archived: archive rejected", "re-run: zqk object promote BLI-5"} {
		if !strings.Contains(terminal, want) {
			t.Errorf("terminal message missing %q:\n%s", want, terminal)
		}
	}
	if strings.Index(terminal, "- review") > strings.Index(terminal, "- archived") {
		t.Errorf("rejections should list nearest first:\n%s", terminal)
	}

	skippedArchive := formatStuckPromote("BLI-6", promoteStuckDiag{CurrentStatus: "complete", CurrentPercent: 100, SkippedNonProgress: []string{objects.ObjectStatusArchived}}, nil, nil)
	if !strings.Contains(skippedArchive, "never auto-archives") {
		t.Errorf("skipped archive message:\n%s", skippedArchive)
	}
}

func TestFormatStuckLifecycleTransition_ListsRejectedCandidates(t *testing.T) {
	if got := formatStuckLifecycleTransition("BLI-1", "originated", "lowest", "demote", nil, nil, true); !strings.Contains(got, "no further non-terminal lifecycle statuses") {
		t.Errorf("no candidates = %q", got)
	}
	rejected := map[string]string{"planned": "first", "in_progress": "second"}
	forward := formatStuckLifecycleTransition("BLI-1", "complete", "lowest", "demote", []string{"planned", "in_progress"}, rejected, true)
	if strings.Index(forward, "planned: first") > strings.Index(forward, "in_progress: second") {
		t.Errorf("nearest-first order wrong:\n%s", forward)
	}
	reverse := formatStuckLifecycleTransition("BLI-1", "complete", "lowest", "demote", []string{"planned", "in_progress"}, rejected, false)
	if strings.Index(reverse, "in_progress: second") > strings.Index(reverse, "planned: first") {
		t.Errorf("reverse order wrong:\n%s", reverse)
	}
}

func TestFormatCandidateValidationFailure_DescribesErrors(t *testing.T) {
	if got := formatCandidateValidationFailure(errors.New("validator unavailable"), nil); got != "validator unavailable" {
		t.Errorf("error message = %q", got)
	}
	if got := formatCandidateValidationFailure(nil, nil); got != "validation returned nil result" {
		t.Errorf("nil result = %q", got)
	}
	if got := formatCandidateValidationFailure(nil, &validation.ValidationResult{}); got != "validation failed with no error details" {
		t.Errorf("empty errors = %q", got)
	}
	result := &validation.ValidationResult{Errors: []validation.ValidationError{
		{Field: "title", Rule: "required", Message: "missing"},
		{Field: "status", Message: "invalid"},
		{Rule: "schema", Message: "bad"},
		{Message: "plain"},
	}}
	want := "title [required]: missing; status: invalid; [schema]: bad; plain"
	if got := formatCandidateValidationFailure(nil, result); got != want {
		t.Errorf("validation errors = %q, want %q", got, want)
	}
}

func TestPromoteForwardProbeOrder_KeepsExecutionHopsAheadOfCompletion(t *testing.T) {
	if got := promoteForwardProbeOrder("planned", []string{"complete"}); !reflect.DeepEqual(got, []string{"complete"}) {
		t.Errorf("single candidate = %v", got)
	}
	if got := promoteForwardProbeOrder("in_progress", []string{"complete", "review"}); !reflect.DeepEqual(got, []string{"complete", "review"}) {
		t.Errorf("in_progress order = %v", got)
	}
	if got := promoteForwardProbeOrder("testing", []string{"complete", "review"}); !reflect.DeepEqual(got, []string{"complete", "review"}) {
		t.Errorf("testing order = %v", got)
	}
	if got := promoteForwardProbeOrder("planned", []string{"in_progress", "review", "complete"}); !reflect.DeepEqual(got, []string{"in_progress", "review"}) {
		t.Errorf("execution hop order = %v", got)
	}
	if got := promoteForwardProbeOrder("proposed", []string{"active", "complete"}); !reflect.DeepEqual(got, []string{"active"}) {
		t.Errorf("proposed order = %v", got)
	}
	if got := promoteForwardProbeOrder("grooming", []string{"active", "complete"}); !reflect.DeepEqual(got, []string{"active", "complete"}) {
		t.Errorf("seal hop order = %v", got)
	}
	if got := promoteForwardProbeOrder("planned", []string{"complete", "done"}); !reflect.DeepEqual(got, []string{"done", "complete"}) {
		t.Errorf("terminal-only order = %v", got)
	}
	if !probeHasExecutionHop([]string{"review", " In_Progress "}) || probeHasExecutionHop([]string{"review"}) {
		t.Error("execution hop detection is wrong")
	}
	if !probeHasActiveHop([]string{"ACTIVE"}) || probeHasActiveHop([]string{"review"}) {
		t.Error("active hop detection is wrong")
	}
}
