package agentprompt

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestFormatTaskStepsPromptSection_ExplicitSteps(t *testing.T) {
	t.Parallel()

	steps := []map[string]any{
		{
			objects.FieldKeyTitle:       "Inspect files",
			objects.FieldKeyDescription: "Read target source file",
			objects.FieldKeyStatus:      "pending",
		},
		{
			objects.FieldKeyTitle:       "Apply mutation",
			objects.FieldKeyDescription: "Modify parser logic",
			objects.FieldKeyCommand:     "go test ./pkg/...",
		},
	}

	got := FormatTaskStepsPromptSection(steps, WorkClassCoding)
	if !strings.Contains(got, "Sequenced Task Steps") {
		t.Fatalf("expected header in output, got: %s", got)
	}
	if !strings.Contains(got, "1. **Inspect files** [pending]") {
		t.Fatalf("expected step 1 formatted, got: %s", got)
	}
	if !strings.Contains(got, "Verification Command: `go test ./pkg/...`") {
		t.Fatalf("expected verification command in step 2, got: %s", got)
	}
}

func TestFormatTaskStepsPromptSection_SynthesizedForCode(t *testing.T) {
	t.Parallel()

	got := FormatTaskStepsPromptSection(nil, WorkClassCoding)
	if !strings.Contains(got, "Mandatory Execution Steps (Mutation Evidence Required)") {
		t.Fatalf("expected synthesized steps for code task, got: %s", got)
	}
	if !strings.Contains(got, "Code Implementation & Mutation") {
		t.Fatalf("expected mutation phase in synthesized steps, got: %s", got)
	}
}

func TestFormatTaskStepsPromptSection_EmptyForNonCode(t *testing.T) {
	t.Parallel()

	got := FormatTaskStepsPromptSection(nil, WorkClassDocsEval)
	if got != "" {
		t.Fatalf("expected empty steps for docs/eval, got: %s", got)
	}
}

func TestFormatTaskStepsPromptSection_ReadOnlyNeverEmitsMutationSteps(t *testing.T) {
	t.Parallel()

	explicitCodingSteps := []map[string]any{
		{
			objects.FieldKeyTitle:       "Apply mutation",
			objects.FieldKeyDescription: "Edit foo.go",
		},
	}

	for _, tc := range []struct {
		name  string
		steps any
	}{
		{"nil steps", nil},
		{"explicit coding steps ignored in read-only mode", explicitCodingSteps},
	} {
		got := FormatTaskStepsPromptSectionForHost(tc.steps, WorkClassReadOnly, HostClaudeCode, "")
		if !strings.Contains(got, "Read-Only Verification Mode") {
			t.Fatalf("%s: expected Read-Only Verification Mode, got: %s", tc.name, got)
		}
		for _, forbidden := range []string{
			"Mutation Evidence Required",
			"Apply necessary edits",
			"referencing the modified paths",
			"Code Implementation & Mutation",
			"Apply mutation",
		} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("%s: read-only steps must not contain %q, got: %s", tc.name, forbidden, got)
			}
		}
	}
}
