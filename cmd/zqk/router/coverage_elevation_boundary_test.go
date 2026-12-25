package router

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	routerpkg "github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func execRouterBoundaryCmd(ctx context.Context, args ...string) (string, error) {
	cmd := NewRouterCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return buf.String(), err
}

func canceledRouterContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestRouterEval_CanceledContextAndMissingFlags(t *testing.T) {
	t.Parallel()

	_, err := execRouterBoundaryCmd(canceledRouterContext(), "eval", "grep foo pkg/")
	require.Error(t, err)

	// Invoke RunE on a bare command missing expected flags to cover FlagBag error handling.
	evalCmd := newEvalCmd()
	bareCmd := &cobra.Command{Use: "eval"}
	bareCmd.SetContext(context.Background())
	err = evalCmd.RunE(bareCmd, []string{"grep", "foo"})
	require.Error(t, err)
}

func TestRouterEval_ExplainCwdForbiddenAndUnsupportedFormat(t *testing.T) {
	t.Parallel()

	tmpProject := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(tmpProject, paths.ProjectDataDir)))

	out, err := execRouterBoundaryCmd(
		context.Background(),
		"eval", "--explain", "--cwd", tmpProject, "-f", "text", "--",
		"sed -i '' 's/a/b/' .zqk/process/requirements/REQ-001.yaml",
	)
	require.NoError(t, err)
	assert.Contains(t, out, "Equivalent: true")
	assert.Contains(t, out, "Forbidden:  true")
	assert.Contains(t, out, "Suggested:")

	_, err = execRouterBoundaryCmd(context.Background(), "eval", "--explain", "-f", "xml", "verify document checksum")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}

func TestRouterRenderRouteDecision_AllOptionalTextFields(t *testing.T) {
	t.Parallel()

	decision := &routerpkg.RouteDecision{
		Action:           routerpkg.ActionIntercept,
		TargetTool:       "zqk object update",
		Intercepted:      true,
		Bypassed:         false,
		Fallback:         false,
		Reason:           "cas_cli_only",
		RewrittenCommand: "zqk object update REQ-001",
		MatchedRuleID:    "RULE-CAS-001",
		ForbiddenRaw:     true,
		Note:             "Never hand-edit process YAML.",
		Stage:            "l7_catalogue",
		TokenBudget:      2000,
	}

	var buf bytes.Buffer
	require.NoError(t, renderRouteDecision(&buf, decision, "text"))
	out := buf.String()
	assert.Contains(t, out, "Rule:       RULE-CAS-001")
	assert.Contains(t, out, "Forbidden:  true")
	assert.Contains(t, out, "Note:       Never hand-edit process YAML.")
	assert.Contains(t, out, "Rewritten:  zqk object update REQ-001")
}

func TestRouterStats_CanceledContextAndUnsupportedFormat(t *testing.T) {
	t.Parallel()

	_, err := execRouterBoundaryCmd(canceledRouterContext(), "stats", "-f", "json")
	require.Error(t, err)

	_, err = execRouterBoundaryCmd(context.Background(), "stats", "-f", "csv")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}

func TestRouterWriteRenderedOutput_FileOutputPath(t *testing.T) {
	outDir := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(outDir, paths.ProjectDataDir)))
	t.Setenv("ZQK_PROJECT_ROOT", outDir)
	t.Setenv("ZQK_TEST_ROOT", outDir)

	outPath := filepath.Join(outDir, "route-decision.json")

	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().String(cliapp.FlagOutput, "", "output file path")
	root.AddCommand(NewRouterCmd())

	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs([]string{"router", "eval", "--output", outPath, "-f", "json", "grep -rn func pkg/"})

	require.NoError(t, root.ExecuteContext(context.Background()))
	raw, err := fileutil.ReadFile(outPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"target_tool"`)
}
