package eval

import (
	"bytes"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	pkgeval "github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCoverageElevation_RunAndMatrixLoadTemplateErrors(t *testing.T) {
	root := t.TempDir()
	missingTmpl := filepath.Join(root, "does-not-exist-template.yaml")

	// 1. eval run fails closed when LoadTemplate cannot read the template file.
	runCmd := NewEvalCmd()
	cliapp.SetContext(runCmd, cliapp.ContextForProjectRoot(root))
	var runBuf bytes.Buffer
	runCmd.SetOut(&runBuf)
	runCmd.SetErr(&runBuf)
	runCmd.SetArgs([]string{"run", "--template", missingTmpl})
	if err := runCmd.Execute(); err == nil {
		t.Fatalf("expected LoadTemplate error from eval run, got nil")
	}

	// 2. eval matrix validates an existing on-disk session, then fails closed in LoadTemplate.
	sessDir := filepath.Join(root, paths.ProjectDataDir, "process", objects.GetDirectoryFromKind(objects.KindConvergenceSession))
	if err := fileutil.MkdirAll(sessDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir convergence_sessions: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(sessDir, "CVS-TMPL-ERR.yaml"), []byte("id: CVS-TMPL-ERR\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write session file: %v", err)
	}

	matrixCmd := NewEvalCmd()
	cliapp.SetContext(matrixCmd, cliapp.ContextForProjectRoot(root))
	var matBuf bytes.Buffer
	matrixCmd.SetOut(&matBuf)
	matrixCmd.SetErr(&matBuf)
	matrixCmd.SetArgs([]string{"matrix", "--session-id", "CVS-TMPL-ERR", "--template", missingTmpl})
	err := matrixCmd.Execute()
	if err == nil {
		t.Fatalf("expected LoadTemplate error from eval matrix, got nil")
	}
	if strings.Contains(err.Error(), "object not found") {
		t.Fatalf("expected template load error after session validation, got: %v", err)
	}
}

func TestCoverageElevation_RenderJSONMarshalErrors(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer

	if err := renderEvalRunOutput(&buf, "json", &pkgeval.EvalTemplate{}, &pkgeval.EvalResult{
		CompositeScore: math.NaN(),
	}); err == nil {
		t.Error("expected JSON marshal error from renderEvalRunOutput with NaN score")
	}

	if err := renderEvalMatrixOutput(&buf, "json", "S1", "T1", &pkgeval.MatrixResult{
		AverageCompositeScore: math.NaN(),
	}); err == nil {
		t.Error("expected JSON marshal error from renderEvalMatrixOutput with NaN score")
	}

	if err := renderLLMScrutinyOutput(&buf, "json", pkgeval.ScrutinyReport{
		Rankings: []pkgeval.ModelRankingMetrics{{Model: "m1", SuccessRate: math.NaN()}},
	}); err == nil {
		t.Error("expected JSON marshal error from renderLLMScrutinyOutput with NaN rate")
	}

	if err := renderParityReport(&buf, "json", &pkgeval.ParityEvalReport{
		Results: []pkgeval.ObjectParityResult{{ObjectID: "ASK-1", OriginalPassRate: math.NaN()}},
	}); err == nil {
		t.Error("expected JSON marshal error from renderParityReport with NaN pass rate")
	}

	if err := renderBaselineProbeReport(&buf, "json", &pkgeval.BaselineProbeReport{
		SkillID:          "ASK-1",
		BaselinePassRate: math.NaN(),
	}); err == nil {
		t.Error("expected JSON marshal error from renderBaselineProbeReport with NaN rate")
	}

	if err := renderReductionReport(&buf, "json", &pkgeval.SkillReductionResult{
		SkillID:                 "ASK-1",
		OriginalHeldOutPassRate: math.NaN(),
	}); err == nil {
		t.Error("expected JSON marshal error from renderReductionReport with NaN rate")
	}
}

func TestCoverageElevation_ScrutinyModelFilterTopAndSaveMetricsError(t *testing.T) {
	root := t.TempDir()
	// Place a regular file at .zqk so eval.SaveMetrics fails deterministically across OSes/root.
	if err := fileutil.WriteFile(filepath.Join(root, paths.ProjectDataDir), []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write .zqk blocker file: %v", err)
	}

	transcriptPath := filepath.Join(t.TempDir(), "multi_model.jsonl")
	transcript := strings.Join([]string{
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-11-07T12:00:00Z","input_tokens":100,"output_tokens":20,"tool_calls":[{"name":"invoke_subagent","args":{"Model":"model-alpha"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-11-07T12:01:00Z","input_tokens":120,"output_tokens":25,"tool_calls":[{"name":"invoke_subagent","args":{"Model":"model-beta"}}]}`,
	}, "\n") + "\n"
	if err := fileutil.WriteFile(transcriptPath, []byte(transcript), paths.FilePerm644); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	// Verify modelFilter skips non-matching model interactions.
	filtered := parseScrutinyLogs([]string{transcriptPath}, "model-beta")
	if len(filtered) != 1 || filtered[0].Model != "model-beta" {
		t.Fatalf("expected 1 model-beta interaction, got %+v", filtered)
	}

	// Verify --top 1 truncates multi-model rankings and SaveMetrics error is tolerated cleanly.
	cmd := NewEvalCmd()
	cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(root))
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"llm-scrutiny", "--logs", transcriptPath, "--top", "1", "--format", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("llm-scrutiny failed: %v", err)
	}

	var report pkgeval.ScrutinyReport
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil {
		t.Fatalf("invalid json scrutiny output: %v\nraw:\n%s", err, buf.String())
	}
	if len(report.Rankings) != 1 {
		t.Fatalf("expected --top 1 to truncate rankings to 1, got %d", len(report.Rankings))
	}
}

func newParityCmdMissingFlag(omit string) *cobra.Command {
	cmd := &cobra.Command{Use: "parity"}
	if omit != "targets" {
		cmd.Flags().String("targets", "", "")
	}
	if omit != "original-dir" {
		cmd.Flags().String("original-dir", "", "")
	}
	if omit != "scenario-set" {
		cmd.Flags().String("scenario-set", "", "")
	}
	if omit != "runs-dir" {
		cmd.Flags().String("runs-dir", "", "")
	}
	if omit != "prepared-context-file" {
		cmd.Flags().String("prepared-context-file", "", "")
	}
	if omit != "min-samples" {
		cmd.Flags().Int("min-samples", 0, "")
	}
	if omit != "save-gate" {
		cmd.Flags().Bool("save-gate", false, "")
	}
	if omit != "format" {
		cmd.Flags().String("format", "", "")
	}
	if omit != "validate-only" {
		cmd.Flags().Bool("validate-only", false, "")
	}
	if omit != "print-example" {
		cmd.Flags().Bool("print-example", false, "")
	}
	return cmd
}

func TestCoverageElevation_ParityFlagParseErrors(t *testing.T) {
	t.Parallel()
	flags := []string{
		"targets",
		"original-dir",
		"scenario-set",
		"runs-dir",
		"prepared-context-file",
		"min-samples",
		"save-gate",
		"format",
	}
	for _, flagName := range flags {
		t.Run("missing_"+flagName, func(t *testing.T) {
			cmd := newParityCmdMissingFlag(flagName)
			err := runEvalParity(cmd, nil)
			if err == nil || !strings.Contains(err.Error(), "failed to parse --"+flagName) {
				t.Fatalf("expected parse error for --%s, got %v", flagName, err)
			}
		})
	}
}

func newReduceCmdMissingFlag(omit string) *cobra.Command {
	cmd := &cobra.Command{Use: "reduce"}
	if omit != "skill" {
		cmd.Flags().String("skill", "", "")
	}
	if omit != "scenario-set" {
		cmd.Flags().String("scenario-set", "", "")
	}
	if omit != "baseline-probe" {
		cmd.Flags().Bool("baseline-probe", false, "")
	}
	if omit != "candidate-file" {
		cmd.Flags().String("candidate-file", "", "")
	}
	if omit != "runs-dir" {
		cmd.Flags().String("runs-dir", "", "")
	}
	if omit != "repeats" {
		cmd.Flags().Int("repeats", 1, "")
	}
	if omit != "imported" {
		cmd.Flags().Bool("imported", false, "")
	}
	if omit != "force" {
		cmd.Flags().Bool("force", false, "")
	}
	if omit != "save-snapshot" {
		cmd.Flags().Bool("save-snapshot", false, "")
	}
	if omit != "format" {
		cmd.Flags().String("format", "", "")
	}
	if omit != "validate-only" {
		cmd.Flags().Bool("validate-only", false, "")
	}
	if omit != "print-example" {
		cmd.Flags().Bool("print-example", false, "")
	}
	return cmd
}

func TestCoverageElevation_ReduceFlagParseErrors(t *testing.T) {
	t.Parallel()
	flags := []string{
		"skill",
		"scenario-set",
		"baseline-probe",
		"candidate-file",
		"runs-dir",
		"repeats",
		"imported",
		"force",
		"save-snapshot",
		"format",
		"validate-only",
		"print-example",
		"require-run-record",
	}
	for _, flagName := range flags {
		t.Run("missing_"+flagName, func(t *testing.T) {
			cmd := newReduceCmdMissingFlag(flagName)
			err := runEvalReduce(cmd, nil)
			if err == nil || !strings.Contains(err.Error(), "failed to parse --"+flagName) {
				t.Fatalf("expected parse error for --%s, got %v", flagName, err)
			}
		})
	}
}

func TestCoverageElevation_ParityAndReduceEvalErrors(t *testing.T) {
	root, skillsDir, scenarioPath, runsDir := setupParityReduceFixture(t)
	t.Chdir(root)

	// 1. RunParityEvaluation error when --targets parses to zero target tokens.
	cmdEmptyTargets := NewEvalCmd()
	var buf bytes.Buffer
	cmdEmptyTargets.SetOut(&buf)
	cmdEmptyTargets.SetErr(&buf)
	cmdEmptyTargets.SetArgs([]string{
		"parity",
		"--targets", ",",
		"--scenario-set", scenarioPath,
	})
	if err := cmdEmptyTargets.Execute(); err == nil {
		t.Fatal("expected RunParityEvaluation error for comma-only --targets")
	}

	// 2. RunBaselineProbe error when scenario references an unknown rubric.
	badScenarioPath := filepath.Join(root, "bad-rubric-scenarios.yaml")
	badScenarioYAML := `id: SET-BAD-RUBRIC
scenarios:
  - id: SCN-BAD
    title: Missing Rubric Scenario
    task: Check missing rubric
    fixtures_dir: fixtures
    held_out: true
    rubric_id: RUBRIC-DOES-NOT-EXIST
`
	if err := fileutil.WriteFile(badScenarioPath, []byte(badScenarioYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write bad scenario set: %v", err)
	}
	cmdBadProbe := NewEvalCmd()
	cmdBadProbe.SetOut(&buf)
	cmdBadProbe.SetErr(&buf)
	cmdBadProbe.SetArgs([]string{
		"reduce",
		"--skill", filepath.Join(skillsDir, "SKILL-DEMO.md"),
		"--scenario-set", badScenarioPath,
		"--runs-dir", runsDir,
		"--baseline-probe",
	})
	if err := cmdBadProbe.Execute(); err == nil || !strings.Contains(err.Error(), "RUBRIC-DOES-NOT-EXIST") {
		t.Fatalf("expected RunBaselineProbe unknown rubric error, got %v", err)
	}

	// 3. SaveParityGateRecord error when .zqk/eval/parity is a regular file (cross-OS ENOTDIR).
	evalDir := filepath.Join(root, paths.ProjectDataDir, "eval")
	if err := fileutil.MkdirAll(evalDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk/eval: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(evalDir, "parity"), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write parity blocker file: %v", err)
	}
	cmdSaveErr := NewEvalCmd()
	cmdSaveErr.SetOut(&buf)
	cmdSaveErr.SetErr(&buf)
	cmdSaveErr.SetArgs([]string{
		"parity",
		"--targets", "SKILL-DEMO",
		"--original-dir", skillsDir,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--save-gate=true",
	})
	if err := cmdSaveErr.Execute(); err == nil {
		t.Fatal("expected SaveParityGateRecord error when .zqk/eval/parity is a file")
	}
}
