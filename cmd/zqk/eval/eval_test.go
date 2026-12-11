package eval_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/app"
	evalcmd "github.com/zqk-os/zqk/cmd/zqk/eval"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func TestEvalCmd_ThroughRoot(t *testing.T) {
	rootCmd := app.NewRootCommand()
	var outBuf bytes.Buffer
	rootCmd.SetOut(&outBuf)
	rootCmd.SetErr(&outBuf)
	rootCmd.SetArgs([]string{"eval", "validate", "--help"})
	err := rootCmd.Execute()
	require.NoError(t, err, "out: %s", outBuf.String())
}

func TestEvalCmd_Structure(t *testing.T) {
	cmd := evalcmd.NewEvalCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "eval", cmd.Name())

	subCommands := cmd.Commands()
	subNames := make(map[string]bool)
	for _, sub := range subCommands {
		subNames[sub.Name()] = true
	}

	assert.True(t, subNames["run"], "missing eval run")
	assert.True(t, subNames["validate"], "missing eval validate")
	assert.True(t, subNames["matrix"], "missing eval matrix")
	assert.True(t, subNames["llm-scrutiny"], "missing eval llm-scrutiny")
}

func TestEvalCmd_ValidateCommand(t *testing.T) {
	projectRoot := cli.ResolveProjectRoot(".")
	require.NotEmpty(t, projectRoot)

	templatePath := filepath.Join(projectRoot, ".zqk", "eval", "templates", "go-ast-hygiene.yaml")

	cmd := evalcmd.NewEvalCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{"validate", "--file", templatePath})

	err := cmd.Execute()
	require.NoError(t, err, "eval validate should succeed, out: %s", outBuf.String())
	assert.Contains(t, outBuf.String(), "is valid")
}

func TestEvalCmd_RunCommand(t *testing.T) {
	projectRoot := cli.ResolveProjectRoot(".")
	require.NotEmpty(t, projectRoot)

	templatePath := filepath.Join(projectRoot, ".zqk", "eval", "templates", "go-ast-hygiene.yaml")

	cmd := evalcmd.NewEvalCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{"run", "--template", templatePath, "--target", "pkg/eval", "--auto-mint=false"})

	err := cmd.Execute()
	require.NoError(t, err, "eval run should succeed, out: %s", outBuf.String())
	assert.Contains(t, outBuf.String(), "Scenario Evaluation")
	assert.Contains(t, outBuf.String(), "Composite Score")
}

func TestEvalCmd_RunCommand_JSON(t *testing.T) {
	projectRoot := cli.ResolveProjectRoot(".")
	require.NotEmpty(t, projectRoot)

	templatePath := filepath.Join(projectRoot, ".zqk", "eval", "templates", "go-ast-hygiene.yaml")

	cmd := evalcmd.NewEvalCmd()
	var outBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&outBuf)
	cmd.SetArgs([]string{"run", "--template", templatePath, "--target", "pkg/eval", "--auto-mint=false", "--json"})

	err := cmd.Execute()
	require.NoError(t, err, "eval run --json should succeed, out: %s", outBuf.String())
	assert.True(t, strings.HasPrefix(strings.TrimSpace(outBuf.String()), "{"))
}

func TestEvalCmd_RunCommand_FormatMarkdownAndJSON(t *testing.T) {
	projectRoot := cli.ResolveProjectRoot(".")
	require.NotEmpty(t, projectRoot)

	templatePath := filepath.Join(projectRoot, ".zqk", "eval", "templates", "go-ast-hygiene.yaml")

	for _, format := range []string{"markdown", "md"} {
		t.Run("format_"+format, func(t *testing.T) {
			cmd := evalcmd.NewEvalCmd()
			cmd.PersistentFlags().StringP("format", "f", "", "Output format")
			var outBuf bytes.Buffer
			cmd.SetOut(&outBuf)
			cmd.SetErr(&outBuf)
			cmd.SetArgs([]string{"run", "--template", templatePath, "--target", "pkg/eval", "--auto-mint=false", "-f", format})

			err := cmd.Execute()
			require.NoError(t, err, "eval run -f %s should succeed, out: %s", format, outBuf.String())
			out := outBuf.String()
			assert.Contains(t, out, "ZQK Evaluation Scorecard:")
			assert.Contains(t, out, "| Dimension | Score |")
		})
	}

	for _, format := range []string{"yaml", "yml"} {
		t.Run("format_"+format, func(t *testing.T) {
			cmd := evalcmd.NewEvalCmd()
			cmd.PersistentFlags().StringP("format", "f", "", "Output format")
			var outBuf bytes.Buffer
			cmd.SetOut(&outBuf)
			cmd.SetErr(&outBuf)
			cmd.SetArgs([]string{"run", "--template", templatePath, "--target", "pkg/eval", "--auto-mint=false", "-f", format})

			err := cmd.Execute()
			require.NoError(t, err, "eval run -f %s should succeed, out: %s", format, outBuf.String())
			var parsed map[string]any
			require.NoError(t, yaml.Unmarshal(outBuf.Bytes(), &parsed))
			assert.Equal(t, true, parsed["passed"])
			assert.Equal(t, "pkg/eval", parsed["target"])
		})
	}

	t.Run("format_json", func(t *testing.T) {
		cmd := evalcmd.NewEvalCmd()
		cmd.PersistentFlags().StringP("format", "f", "", "Output format")
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&outBuf)
		cmd.SetArgs([]string{"run", "--template", templatePath, "--target", "pkg/eval", "--auto-mint=false", "-f", "json"})

		err := cmd.Execute()
		require.NoError(t, err, "eval run -f json should succeed, out: %s", outBuf.String())
		assert.True(t, strings.HasPrefix(strings.TrimSpace(outBuf.String()), "{"))
	})
}

type mockEvalMatrixStorage struct {
	storage.ObjectStorageProvider
	sessions map[string]map[string]any
}

func (m *mockEvalMatrixStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := m.sessions[id]; ok {
		return obj, nil
	}
	return nil, assert.AnError
}

func TestEvalCmd_MatrixCommand_FormatMarkdownAndJSON(t *testing.T) {
	projectRoot := cli.ResolveProjectRoot(".")
	require.NotEmpty(t, projectRoot)

	templatePath := filepath.Join(projectRoot, ".zqk", "eval", "templates", "go-ast-hygiene.yaml")
	tempDir := t.TempDir()
	sampleDir := filepath.Join(tempDir, "pkg", "sample")
	require.NoError(t, fileutil.MkdirAll(sampleDir, 0755))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(sampleDir, "sample.go"),
		[]byte("package sample\n\n// Add returns a + b.\nfunc Add(a, b int) int { return a + b }\n"),
		0644,
	))

	// Seed valid convergence sessions in storage for tempDir.
	st := &mockEvalMatrixStorage{
		sessions: map[string]map[string]any{
			"sess-md-1": {
				objects.FieldKeyID:    "sess-md-1",
				objects.FieldKeyKind:  objects.KindConvergenceSession,
				objects.FieldKeyTitle: "Test Session sess-md-1",
			},
			"sess-json-1": {
				objects.FieldKeyID:    "sess-json-1",
				objects.FieldKeyKind:  objects.KindConvergenceSession,
				objects.FieldKeyTitle: "Test Session sess-json-1",
			},
		},
	}
	cli.RegisterStorageForProjectRoot(tempDir, st)
	t.Cleanup(func() { cli.UnregisterStorageForProjectRoot(tempDir) })

	for _, format := range []string{"markdown", "md"} {
		t.Run("format_"+format, func(t *testing.T) {
			cmd := evalcmd.NewEvalCmd()
			cmd.PersistentFlags().StringP("format", "f", "", "Output format")
			cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
			var outBuf bytes.Buffer
			cmd.SetOut(&outBuf)
			cmd.SetErr(&outBuf)
			cmd.SetArgs([]string{"matrix", "--session-id", "sess-md-1", "--template", templatePath, "-f", format})

			err := cmd.Execute()
			require.NoError(t, err, "eval matrix -f %s should succeed, out: %s", format, outBuf.String())
			out := outBuf.String()
			assert.Contains(t, out, "ZQK Evaluation Matrix Convergence Report")
			assert.Contains(t, out, "| Model | Runs | Passed | Pass Rate | Mean Score | Variance |")
			assert.Contains(t, out, "sess-md-1")
		})
	}

	t.Run("format_json", func(t *testing.T) {
		cmd := evalcmd.NewEvalCmd()
		cmd.PersistentFlags().StringP("format", "f", "", "Output format")
		cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&outBuf)
		cmd.SetArgs([]string{"matrix", "--session-id", "sess-json-1", "--template", templatePath, "-f", "json"})

		err := cmd.Execute()
		require.NoError(t, err, "eval matrix -f json should succeed, out: %s", outBuf.String())
		assert.True(t, strings.HasPrefix(strings.TrimSpace(outBuf.String()), "{"))
		assert.Contains(t, outBuf.String(), "sess-json-1")
	})

	t.Run("missing_session_returns_error", func(t *testing.T) {
		cmd := evalcmd.NewEvalCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&outBuf)
		cmd.SetArgs([]string{"matrix", "--session-id", "CVS-NOPE", "--template", templatePath})

		err := cmd.Execute()
		require.Error(t, err, "missing session ID must fail closed instead of fabricating a passing matrix")
		assert.Contains(t, err.Error(), "object not found")
	})

	t.Run("missing_session_without_cached_storage_is_readonly", func(t *testing.T) {
		cleanDir := t.TempDir()
		cmd := evalcmd.NewEvalCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(cleanDir))
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&outBuf)
		cmd.SetArgs([]string{"matrix", "--session-id", "CVS-NOPE", "--template", templatePath})

		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "object not found")
		_, walErr := fileutil.Stat(filepath.Join(cleanDir, ".zqk", "wal", "object.wal"))
		assert.Error(t, walErr, "read-only session lookup must not create .zqk/wal/object.wal")
	})
}

func TestEvalCmd_LLMScrutiny(t *testing.T) {
	tempDir := t.TempDir()
	logFile := filepath.Join(tempDir, "transcript.jsonl")
	logData := `
{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"Verify status"}
{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-11-07T12:00:00Z","input_tokens":1000,"output_tokens":50,"tool_calls":[{"name":"run_command","args":{"CommandLine":"zqk status"}}]}
{"step_index":2,"source":"MODEL","type":"GENERIC","content":"Command exited with code 0."}
`
	require.NoError(t, fileutil.WriteFile(logFile, []byte(logData), 0644))

	t.Run("Table format", func(t *testing.T) {
		cmd := evalcmd.NewEvalCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&outBuf)
		cmd.SetArgs([]string{"llm-scrutiny", "--logs", logFile, "--format", "table"})

		err := cmd.Execute()
		require.NoError(t, err)
		assert.Contains(t, outBuf.String(), "LLM INTERACTION SCRUTINY")
		assert.Contains(t, outBuf.String(), "RANK")
	})

	t.Run("JSON format", func(t *testing.T) {
		cmd := evalcmd.NewEvalCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&outBuf)
		cmd.SetArgs([]string{"llm-scrutiny", "--logs", logFile, "--format", "json"})

		err := cmd.Execute()
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(strings.TrimSpace(outBuf.String()), "{"))
		assert.Contains(t, outBuf.String(), "models_scrutinized")
	})

	t.Run("Markdown format", func(t *testing.T) {
		cmd := evalcmd.NewEvalCmd()
		cli.SetContext(cmd, cli.ContextForProjectRoot(tempDir))
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&outBuf)
		cmd.SetArgs([]string{"llm-scrutiny", "--logs", logFile, "--format", "markdown"})

		err := cmd.Execute()
		require.NoError(t, err)
		assert.Contains(t, outBuf.String(), "# LLM Interaction Scrutiny & Model Correctness Ranking")
	})
}
