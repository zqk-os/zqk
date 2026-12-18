package query

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

func TestQueryCmd_ExplainPhysicalPlan(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{
		`MATCH (b:backlog_item) RETURN b.id;`,
		"--explain",
	})

	err := cmd.ExecuteContext(context.Background())
	require.NoError(t, err)

	out := buf.String()
	require.Contains(t, out, `"index_seek_used"`)
	require.Contains(t, out, `"pushdown_done"`)
	require.Contains(t, out, `"root"`)
	require.Contains(t, out, "KindScan")
	require.Contains(t, out, "PhysicalPlan:")

	var plan traversal.PhysicalPlan
	require.NoError(t, json.Unmarshal([]byte(extractJSONObject(out)), &plan))
	require.NotNil(t, plan.Root)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(&plan).Type)
	require.Equal(t, "backlog_item", traversal.PlanScanRoot(&plan).TargetKind)
	require.False(t, plan.IndexSeekUsed)
}

func TestQueryCmd_ExplainIndexSeekAndPushdown(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{
		`MATCH (b:backlog_item {id: "BLI-EXPLAIN-001"}) WHERE b.status == "planned" RETURN b.id;`,
		"--explain",
	})

	err := cmd.ExecuteContext(context.Background())
	require.NoError(t, err)

	out := buf.String()
	var plan traversal.PhysicalPlan
	require.NoError(t, json.Unmarshal([]byte(extractJSONObject(out)), &plan))
	require.True(t, plan.IndexSeekUsed, "id-bound seed must select IndexSeek")
	require.True(t, plan.PushdownDone, "WHERE filters must be recorded as pushdown")
	require.NotNil(t, plan.Root)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.NotEmpty(t, plan.Root.Children)
	require.Equal(t, traversal.OpFilter, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpIndexSeek, traversal.PlanScanRoot(&plan).Type)
	require.NotEmpty(t, traversal.PlanScanRoot(&plan).Filters)
}

func TestQueryCmd_ExplainFlagRegisteredInHelp(t *testing.T) {
	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--help"})
	require.NoError(t, cmd.Execute())
	help := buf.String()
	require.Contains(t, help, "--explain")
	require.Contains(t, help, "physical plan")
}

func TestValidateExplainFlagCombo(t *testing.T) {
	require.NoError(t, validateExplainFlagCombo(false, false, true, true, "stream"))
	require.NoError(t, validateExplainFlagCombo(true, false, false, false, ""))
	require.NoError(t, validateExplainFlagCombo(true, false, false, false, "json"))
	require.NoError(t, validateExplainFlagCombo(true, false, false, false, "yaml"))
	require.NoError(t, validateExplainFlagCombo(true, false, false, false, "plan"))
	require.NoError(t, validateExplainFlagCombo(true, false, false, false, "stream"))
	require.NoError(t, validateExplainFlagCombo(false, true, false, false, "json"))
	require.NoError(t, validateExplainFlagCombo(false, true, false, false, "stream"))
	require.NoError(t, validateExplainFlagCombo(false, true, false, false, "envelope"))

	err := validateExplainFlagCombo(true, true, false, false, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--explain-analyze")

	err = validateExplainFlagCombo(true, false, true, false, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--interactive")

	err = validateExplainFlagCombo(true, false, false, true, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--visualize")

	err = validateExplainFlagCombo(false, true, false, false, "visual")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--format stream")
	require.NoError(t, validateExplainFlagCombo(true, false, false, "stream"))

	err = validateExplainFlagCombo(true, false, false, false, "visual")
	require.Error(t, err)
	require.Contains(t, err.Error(), "--format visual")
}

func TestQueryCmd_ExplainRejectsInteractive(t *testing.T) {
	cmd := NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{"--explain", "--interactive"})
	err := cmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "--interactive")
}

// extractJSONObject returns the first top-level JSON object substring in s.
func extractJSONObject(s string) string {
	start := strings.Index(s, "{")
	if start < 0 {
		return s
	}
	depth := 0
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return s[start:]
}
