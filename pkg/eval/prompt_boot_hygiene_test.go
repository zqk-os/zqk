package eval_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPromptBootHygieneTemplate_RepoPasses(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	tmplPath := filepath.Join(repoRoot, ".zqk", "eval", "templates", "prompt-boot-hygiene.yaml")
	tmpl, err := eval.LoadTemplate(tmplPath)
	require.NoError(t, err)
	assert.Equal(t, "EVAL-PROMPT-BOOT-HYGIENE-V1", tmpl.TemplateID)

	engine := eval.NewEngine(repoRoot)
	res, err := engine.Execute(context.Background(), tmpl, "")
	require.NoError(t, err)
	assert.True(t, res.Passed, "expected EVAL-PROMPT-BOOT-HYGIENE-V1 to pass, violations: %+v", res.Violations)
	assert.Empty(t, res.Violations)
	assert.InDelta(t, 5.0, res.CompositeScore, 0.01)
}

func TestGoASTHygiene_PkgMCPPassesFiveOfFive(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	tmplPath := filepath.Join(repoRoot, ".zqk", "eval", "templates", "go-ast-hygiene.yaml")
	tmpl, err := eval.LoadTemplate(tmplPath)
	require.NoError(t, err)

	res, err := eval.NewEngine(repoRoot).Execute(context.Background(), tmpl, "pkg/mcp")
	require.NoError(t, err)
	assert.True(t, res.Passed, "expected pkg/mcp to pass EVAL-GO-AST-HYGIENE-V1, violations: %+v", res.Violations)
	assert.Empty(t, res.Violations)
	assert.InDelta(t, 5.0, res.CompositeScore, 0.01)
}

func TestPromptBootHygieneTemplate_NegativeBoundaries(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	tmplPath := filepath.Join(repoRoot, ".zqk", "eval", "templates", "prompt-boot-hygiene.yaml")
	tmpl, err := eval.LoadTemplate(tmplPath)
	require.NoError(t, err)

	bootSrc, err := fileutil.ReadFile(filepath.Join(repoRoot, "scripts", "default_prompt_templates", "prompt_boot_tpm_orchestrator.yaml"))
	require.NoError(t, err)
	fanoutSrc, err := fileutil.ReadFile(filepath.Join(repoRoot, "scripts", "default_prompt_templates", "prompt_fanout_subagent_worker.yaml"))
	require.NoError(t, err)
	hooksSrc, err := fileutil.ReadFile(filepath.Join(repoRoot, ".agents", "hooks.json"))
	require.NoError(t, err)

	setupSandbox := func(t *testing.T, boot, fanout, hooks []byte) string {
		t.Helper()
		dir := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(dir, "scripts", "default_prompt_templates"), paths.DirPerm755))
		require.NoError(t, fileutil.MkdirAll(filepath.Join(dir, ".agents"), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "scripts", "default_prompt_templates", "prompt_boot_tpm_orchestrator.yaml"), boot, paths.FilePerm644))
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "scripts", "default_prompt_templates", "prompt_fanout_subagent_worker.yaml"), fanout, paths.FilePerm644))
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, ".agents", "hooks.json"), hooks, paths.FilePerm644))
		return dir
	}

	t.Run("fails when pre-subagent bypass flag is present", func(t *testing.T) {
		t.Parallel()
		badHooks := append([]byte(nil), hooksSrc...)
		badHooks = append(badHooks, []byte("\n// --no-pre-subagent\n")...)
		dir := setupSandbox(t, bootSrc, fanoutSrc, badHooks)

		res, execErr := eval.NewEngine(dir).Execute(context.Background(), tmpl, "")
		require.NoError(t, execErr)
		assert.False(t, res.Passed)
		assert.NotEmpty(t, res.Violations)
	})

	t.Run("fails when boot prompt exceeds token-efficiency word budget", func(t *testing.T) {
		t.Parallel()
		bloated := string(bootSrc) + "\n  " + strings.Repeat("token ", 550)
		dir := setupSandbox(t, []byte(bloated), fanoutSrc, hooksSrc)

		res, execErr := eval.NewEngine(dir).Execute(context.Background(), tmpl, "")
		require.NoError(t, execErr)
		assert.False(t, res.Passed)
		assert.NotEmpty(t, res.Violations)
	})

	t.Run("fails when tier-routing guidance is stripped from boot prompt", func(t *testing.T) {
		t.Parallel()
		stripped := strings.ReplaceAll(string(bootSrc), "tier", "mode")
		dir := setupSandbox(t, []byte(stripped), fanoutSrc, hooksSrc)

		res, execErr := eval.NewEngine(dir).Execute(context.Background(), tmpl, "")
		require.NoError(t, execErr)
		assert.False(t, res.Passed)
		assert.NotEmpty(t, res.Violations)
	})
}
