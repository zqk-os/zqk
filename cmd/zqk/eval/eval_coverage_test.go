package eval

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/eval"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestEvalStatusStr_PassAndFail(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "PASS", evalStatusStr(true))
	assert.Equal(t, "FAIL", evalStatusStr(false))
}

func TestRenderEvalRunOutput_ViolationsAndRemediations(t *testing.T) {
	t.Parallel()

	tmpl := &eval.EvalTemplate{
		TemplateID: "EVAL-TEST-001",
		Title:      "Test Template",
		Dimensions: map[string]eval.DimensionSpec{
			"ERRHYG": {Threshold: 4.0},
			"DOCSIG": {Threshold: 3.5},
		},
	}
	res := &eval.EvalResult{
		TemplateID:     "EVAL-TEST-001",
		Target:         "pkg/sample",
		CompositeScore: 2.5,
		Passed:         false,
		DimensionScores: map[string]float64{
			"ERRHYG": 2.0,
			"DOCSIG": 3.0,
		},
		Violations: []eval.Violation{
			{Severity: "high", Rule: "ERR-001", Message: "ignored error return"},
		},
		Remediations: []string{
			"Wrap error returns with errfmt",
		},
	}

	var buf bytes.Buffer
	require.NoError(t, renderEvalRunOutput(&buf, "table", tmpl, res))
	out := buf.String()
	assert.Contains(t, out, "Status          : FAIL")
	assert.Contains(t, out, "--- Violations ---")
	assert.Contains(t, out, "[high] ERR-001: ignored error return")
	assert.Contains(t, out, "--- Minted Remediations ---")
	assert.Contains(t, out, "Wrap error returns with errfmt")
}

func TestRenderEvalMatrixOutput_AllFormats(t *testing.T) {
	t.Parallel()

	res := &eval.MatrixResult{
		SessionID:             "SES-001",
		TotalScenarios:        2,
		PassedScenarios:       1,
		AverageCompositeScore: 4.25,
	}

	t.Run("json", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, renderEvalMatrixOutput(&buf, "json", "SES-001", "TMPL-001", res))
		var parsed eval.MatrixResult
		require.NoError(t, json.Unmarshal(buf.Bytes(), &parsed))
		assert.Equal(t, "SES-001", parsed.SessionID)
		assert.Equal(t, 2, parsed.TotalScenarios)
	})

	t.Run("yaml", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, renderEvalMatrixOutput(&buf, "yaml", "SES-001", "TMPL-001", res))
		var parsed eval.MatrixResult
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &parsed))
		assert.Equal(t, "SES-001", parsed.SessionID)
		assert.Equal(t, 1, parsed.PassedScenarios)
	})

	t.Run("markdown", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, renderEvalMatrixOutput(&buf, "markdown", "SES-001", "TMPL-001", res))
		assert.NotEmpty(t, buf.String())
	})

	t.Run("default", func(t *testing.T) {
		var buf bytes.Buffer
		require.NoError(t, renderEvalMatrixOutput(&buf, "table", "SES-001", "TMPL-001", res))
		assert.Contains(t, buf.String(), "Convergence matrix evaluated for session SES-001")
		assert.Contains(t, buf.String(), "4.25")
	})
}

func TestEvalCommands_ErrorPaths(t *testing.T) {
	t.Parallel()

	t.Run("validate_missing_file", func(t *testing.T) {
		cmd := NewEvalCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"validate"})
		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--file is required")
	})

	t.Run("validate_nonexistent_file", func(t *testing.T) {
		cmd := NewEvalCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"validate", "--file", "/nonexistent/eval-template.yaml"})
		err := cmd.Execute()
		require.Error(t, err)
	})

	t.Run("matrix_missing_session_id", func(t *testing.T) {
		cmd := NewEvalCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"matrix", "--template", "foo.yaml"})
		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--session-id is required")
	})

	t.Run("matrix_missing_template", func(t *testing.T) {
		cmd := NewEvalCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"matrix", "--session-id", "SES-1"})
		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--template is required")
	})

	t.Run("matrix_bad_template", func(t *testing.T) {
		cmd := NewEvalCmd()
		cliapp.SetContext(cmd, cliapp.ContextForProjectRoot(t.TempDir()))
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"matrix", "--session-id", "SES-1", "--template", "/nonexistent/template.yaml"})
		err := cmd.Execute()
		require.Error(t, err)
	})

	t.Run("run_missing_template", func(t *testing.T) {
		cmd := NewEvalCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"run"})
		err := cmd.Execute()
		require.Error(t, err)
	})
}

func TestEvalLLMScrutiny_YAMLFormatAndPaths(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	logDir := filepath.Join(tmpDir, "logs")
	require.NoError(t, fileutil.EnsureDir(logDir))
	jsonlPath := filepath.Join(logDir, "transcript.jsonl")
	require.NoError(t, fileutil.WriteStandardFile(jsonlPath, []byte(`{"model":"gpt-4o","status":"ok","tokens":42}`+"\n")))

	t.Run("yaml_on_directory", func(t *testing.T) {
		cmd := NewEvalCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"llm-scrutiny", "--logs", logDir, "--format", "yaml"})
		require.NoError(t, cmd.Execute())
		var report eval.ScrutinyReport
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &report), "invalid YAML: %s", buf.String())
		assert.Equal(t, 1, report.LogsParsed)
	})

	t.Run("yml_on_single_file", func(t *testing.T) {
		cmd := NewEvalCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"llm-scrutiny", "--logs", jsonlPath, "--format", "yml", "--model", "other-model"})
		require.NoError(t, cmd.Execute())
		var report eval.ScrutinyReport
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &report), "invalid YAML: %s", buf.String())
		assert.Equal(t, 1, report.LogsParsed)
	})

	t.Run("nonexistent_logs_path", func(t *testing.T) {
		cmd := NewEvalCmd()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs([]string{"llm-scrutiny", "--logs", filepath.Join(tmpDir, "missing")})
		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to access logs path")
	})
}
