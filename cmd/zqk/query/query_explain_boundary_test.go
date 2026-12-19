package query_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary & fail-closed coverage for zqk query --explain plan projection
// (CRIT-1797596006472041000-612109a3 / BLI-1797596006472041000-8f3bef91).

func TestQueryExplain_ParseErrorFailsClosedWithoutPlanOutput(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--explain", "NOT A VALID ZPARQL ;;;"})

	err := cmd.Execute()
	require.Error(t, err, "parse failure must fail closed (non-zero)")
	require.Contains(t, err.Error(), "ZPARQL")

	combined := out.String() + errBuf.String()
	require.NotContains(t, combined, `"index_seek_used"`,
		"parse failure must not emit PhysicalPlan JSON")
	require.NotContains(t, combined, `"pushdown_done"`,
		"parse failure must not emit PhysicalPlan JSON")
	require.NotContains(t, combined, `"type": "IndexSeek"`,
		"parse failure must not emit bogus plan operators")
	require.NotContains(t, combined, `"type": "KindScan"`,
		"parse failure must not emit bogus plan operators")
}

func TestQueryExplain_UnknownKindFailsClosedWithoutPlanOutput(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--explain", `MATCH (x:nosuchkind) RETURN x.id;`})

	err := cmd.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown object kind: nosuchkind")

	combined := out.String() + errBuf.String()
	require.NotContains(t, combined, `"index_seek_used"`)
	require.NotContains(t, combined, `"pushdown_done"`)
}

func TestQueryExplain_PlanningFailureReturnsNilPlan(t *testing.T) {
	t.Parallel()

	_, plan, err := query.ExecuteIndexedQuery(context.Background(), traversal.NewGraphIndex(), &traversal.QueryAST{})
	require.Error(t, err, "empty AST must fail closed at planning")
	require.Nil(t, plan, "planning failure must not leak a partial PhysicalPlan")
	require.Contains(t, err.Error(), "query planning failed")
}

func TestQueryExplain_ZeroMatchesStillReturnsPlanMetadata(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{
		"--explain",
		`MATCH (b:backlog_item) WHERE b.status == "nonexistent_status_xyz" RETURN b.id;`,
	})

	err := cmd.Execute()
	require.NoError(t, err, "successful planning with zero matches must exit 0")

	body := out.String()
	require.NotContains(t, body, "No matches found.",
		"--explain treats plan metadata as the product, not row absence messaging")

	var plan traversal.PhysicalPlan
	require.NoError(t, json.Unmarshal([]byte(extractJSONObject(body)), &plan),
		"--explain output must include PhysicalPlan JSON even with zero matches")
	require.NotNil(t, plan.Root)
	require.Equal(t, traversal.OpProject, plan.Root.Type)
	require.NotEmpty(t, plan.Root.Children)
	require.Equal(t, traversal.OpFilter, plan.Root.Children[0].Type)
	require.Equal(t, traversal.OpKindScan, traversal.PlanScanRoot(&plan).Type)
	require.False(t, plan.IndexSeekUsed)
	// JSON key presence is the stranger-facing contract.
	require.Contains(t, body, `"index_seek_used"`)
	require.Contains(t, body, `"pushdown_done"`)
}

func TestQueryExplain_UnknownFlagCombinationsFailClosed(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	q := `MATCH (b:backlog_item) RETURN b.id;`
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "explain_with_interactive",
			args: []string{"--explain", "--interactive", q},
			want: "incompatible",
		},
		{
			name: "explain_with_visualize",
			args: []string{"--explain", "--visualize", q},
			want: "incompatible",
		},
		{
			name: "explain_with_unsupported_format",
			args: []string{"--explain", "--format", "bogus-plan-fmt", q},
			want: "unsupported",
		},
		{
			name: "unknown_flag",
			args: []string{"--explain", "--not-a-real-flag", q},
			want: "unknown flag",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := query.NewQueryCmd()
			var out, errBuf bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errBuf)
			cmd.SetArgs(tc.args)

			err := cmd.Execute()
			require.Error(t, err, "invalid --explain combination must fail closed")

			msg := err.Error()
			if errBuf.Len() > 0 {
				msg = msg + " " + errBuf.String()
			}
			require.True(t,
				strings.Contains(strings.ToLower(msg), strings.ToLower(tc.want)),
				"error %q must mention %q", msg, tc.want)

			combined := out.String() + errBuf.String()
			require.NotContains(t, combined, `"index_seek_used"`,
				"fail-closed combinations must not emit plan JSON")
		})
	}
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
