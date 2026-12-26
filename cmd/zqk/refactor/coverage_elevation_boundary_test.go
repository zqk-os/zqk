package refactorcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/refactor"
)

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

type badYAMLMarshaler struct {
	err error
}

func (b badYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, b.err
}

func TestReadCommon_FlagErrorsAndBlankFormatDefault(t *testing.T) {
	// Missing required flags triggers FlagBag error in readCommon.
	bareCmd := &cobra.Command{Use: "bare"}
	if _, err := readCommon(bareCmd); err == nil {
		t.Fatal("expected flag error when common flags are absent")
	}

	// Present common flags + missing extra flag triggers FlagBag error in readCommonAndStringFlags.
	dir := writeRepo(t)
	cmd := newMoveCmd()
	if err := cmd.Flags().Set(flagDir, dir); err != nil {
		t.Fatalf("set dir flag: %v", err)
	}
	if _, _, err := readCommonAndStringFlags(cmd, "nonexistent-extra-flag"); err == nil {
		t.Fatal("expected flag error for missing extra string flag")
	}

	// Explicit blank --format falls back to json.
	out, err := execCmd(t, newRoot(), "refactor", "rename", "ComputeValue", "Doubled", "--dir", dir, "--format", "   ")
	if err != nil {
		t.Fatalf("rename with blank format failed: %v", err)
	}
	var plan refactor.Plan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("expected JSON fallback output, got err=%v out=%s", err, out)
	}
	if !plan.DryRun {
		t.Fatalf("expected dry-run plan, got %+v", plan)
	}
}

func TestRefactorSubcommands_CommonOptionValidationErrors(t *testing.T) {
	dir := writeRepo(t)
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "rename_blank_dir",
			args: []string{"refactor", "rename", "ComputeValue", "Doubled", "--dir", "   "},
		},
		{
			name: "move_unsupported_format",
			args: []string{"refactor", "move", "Helper", "calc/calc.go", "calc/extra.go", "--dir", dir, "--format", "xml"},
		},
		{
			name: "edit_unsupported_format",
			args: []string{"refactor", "edit", "calc/extra.go", "--action", "append", "--template", "func X() {}", "--dir", dir, "--format", "xml"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := execCmd(t, newRoot(), tc.args...); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestFailWithDiagnostic_RenderFailureAndTableMode(t *testing.T) {
	origErr := &refactor.RefactorError{
		Kind:    refactor.KindConflictError,
		Code:    refactor.CodeRenameNoMatch,
		Message: "symbol not found",
	}

	// Failing output writer while rendering structured JSON envelope wraps both errors.
	cmd := &cobra.Command{Use: "rename"}
	cmd.SetOut(failingWriter{err: errors.New("broken stdout")})
	err := failWithDiagnostic(cmd, commonOpts{format: formatJSON}, origErr)
	if !errors.Is(err, origErr) {
		t.Fatalf("expected wrapped original error, got %v", err)
	}
	if !strings.Contains(err.Error(), "render diagnostic") || !strings.Contains(err.Error(), "broken stdout") {
		t.Fatalf("expected render diagnostic details, got %v", err)
	}
	if !cmd.SilenceUsage {
		t.Fatal("expected SilenceUsage to be set on render failure")
	}

	// Table mode skips structured diagnostic emission and returns original error.
	var tblBuf bytes.Buffer
	tblCmd := &cobra.Command{Use: "rename"}
	tblCmd.SetOut(&tblBuf)
	err = failWithDiagnostic(tblCmd, commonOpts{format: formatTable}, origErr)
	if !errors.Is(err, origErr) {
		t.Fatalf("expected original error in table mode, got %v", err)
	}
	if tblBuf.Len() != 0 {
		t.Fatalf("expected no structured stdout in table mode, got %q", tblBuf.String())
	}
}

func TestRenderStructured_YAMLMarshalErrorAndWriterFailure(t *testing.T) {
	var buf bytes.Buffer
	err := renderStructured(&buf, formatYAML, badYAMLMarshaler{err: errors.New("marshal boom")})
	if err == nil || !strings.Contains(err.Error(), "marshal boom") {
		t.Fatalf("expected yaml marshal error, got %v", err)
	}

	err = renderStructured(failingWriter{err: errors.New("write boom")}, formatYAML, map[string]string{"k": "v"})
	if err == nil || !strings.Contains(err.Error(), "write boom") {
		t.Fatalf("expected yaml write error, got %v", err)
	}

	err = renderStructured(failingWriter{err: errors.New("json boom")}, formatJSON, map[string]string{"k": "v"})
	if err == nil || !strings.Contains(err.Error(), "json boom") {
		t.Fatalf("expected json write error, got %v", err)
	}
}

func TestRenderPlanTable_AppliedDiffDiagnosticsAndFlushError(t *testing.T) {
	plan := &refactor.Plan{
		Language:  "go",
		Operation: "rename",
		Root:      "/repo",
		Applied:   true,
		Changes: []refactor.Change{
			{
				File:        "calc/calc.go",
				Kind:        refactor.OperationRename,
				Description: "rename ComputeValue -> Doubled",
				DiffPreview: "-func ComputeValue\n+func Doubled",
			},
		},
		Diagnostics: []refactor.Diagnostic{
			{
				Severity: "warning",
				Code:     "W001",
				Message:  "shadowed identifier skipped",
			},
		},
	}

	var buf bytes.Buffer
	if err := renderPlanTable(&buf, plan); err != nil {
		t.Fatalf("renderPlanTable failed: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"(applied, root /repo)", "--- calc/calc.go", "+func Doubled", "warning [W001] shadowed identifier skipped"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in table output:\n%s", want, out)
		}
	}

	// Failing underlying writer causes tabwriter Flush to return an error.
	err := renderPlanTable(failingWriter{err: errors.New("flush failed")}, plan)
	if err == nil || !strings.Contains(err.Error(), "flush failed") {
		t.Fatalf("expected flush error, got %v", err)
	}
}
