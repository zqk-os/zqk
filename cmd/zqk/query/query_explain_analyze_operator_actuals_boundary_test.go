package query_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/cmd/zqk/query"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary & fail-closed coverage for per-operator explain-analyze actuals
// (CRIT-1797602970021948000-1c57a954 / BLI-1797602970021948000-639af4f5).

func TestExplainAnalyzeOperatorActuals_RootStatsPresentWithSeedAttributionOnly(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetArgs([]string{"--explain-analyze", `MATCH (b:backlog_item) RETURN b.id;`})
	require.NoError(t, cmd.Execute())

	raw := extractJSONObject(buf.String())
	var report map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &report))

	// Root aggregates remain the stranger-facing contract; SeedOperator gets the
	// same measured numbers; non-seed operators omit (no fabrication).
	_, hasRows := report["rows_returned"]
	_, hasElapsed := report["elapsed_ms"]
	require.True(t, hasRows, "root rows_returned must remain present")
	require.True(t, hasElapsed, "root elapsed_ms must remain present")
	require.GreaterOrEqual(t, report["rows_returned"].(float64), 0.0)
	require.GreaterOrEqual(t, report["elapsed_ms"].(float64), 0.0)

	opsRaw, ok := report["operators"].([]any)
	require.True(t, ok, "structural operators must be projected")
	require.NotEmpty(t, opsRaw)

	seedAttributed := 0
	for i, entry := range opsRaw {
		op, ok := entry.(map[string]any)
		require.True(t, ok, "operators[%d] must be an object", i)
		require.NotEmpty(t, op["op_type"])
		require.NotEmpty(t, op["id"])
		_, hasOpRows := op["rows"]
		_, hasOpElapsed := op["elapsed_ms"]
		opType, _ := op["op_type"].(string)
		isSeed := opType == string(traversal.OpKindScan) || opType == string(traversal.OpIndexSeek)
		isNonSeedRoot := opType == string(traversal.OpEdgeExpand) || opType == string(traversal.OpFilter) || opType == string(traversal.OpProject)
		if isSeed || isNonSeedRoot {
			require.True(t, hasOpRows, "%s must carry measured rows", opType)
			require.True(t, hasOpElapsed, "%s must carry measured elapsed_ms", opType)
			if isNonSeedRoot && opType != string(traversal.OpProject) && opType != string(traversal.OpFilter) {
				require.Equal(t, report["rows_returned"], op["rows"])
			}
			if isSeed {
				seedAttributed++
			}
			continue
		}
		require.False(t, hasOpRows,
			"operators[%d] (%s) must omit rows when not attributable", i, opType)
		require.False(t, hasOpElapsed,
			"operators[%d] (%s) must omit elapsed_ms when not attributable", i, opType)
	}
	require.Equal(t, 1, seedAttributed, "exactly one SeedOperator must receive measured actuals")
}

func TestExplainAnalyzeOperatorActuals_NilOperatorsOmitemptyKeepsRootStats(t *testing.T) {
	// When attribution is wholly unavailable, Operators stays nil/omitempty while
	// root aggregates remain present (fail-closed, not silent root omission).
	report := query.ExplainAnalyzeReport{RowsReturned: 0, ElapsedMs: 0}
	require.Nil(t, report.Operators)

	data, err := json.Marshal(report)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	_, hasOps := raw["operators"]
	require.False(t, hasOps, "operators must omitempty when unavailable")
	_, hasRows := raw["rows_returned"]
	_, hasElapsed := raw["elapsed_ms"]
	require.True(t, hasRows, "root rows_returned stays present")
	require.True(t, hasElapsed, "root elapsed_ms stays present")
}

func TestExplainAnalyzeOperatorActuals_OmitemptyRefusesZeroFabrication(t *testing.T) {
	// Pointers stay nil: encoding/json omitempty must not emit zero actuals.
	op := query.OperatorActual{OpType: string(traversal.OpKindScan), ID: "0"}
	data, err := json.Marshal(op)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	require.Equal(t, string(traversal.OpKindScan), raw["op_type"])
	require.Equal(t, "0", raw["id"])
	_, hasRows := raw["rows"]
	_, hasElapsed := raw["elapsed_ms"]
	require.False(t, hasRows, "nil Rows must omit; do not fabricate 0")
	require.False(t, hasElapsed, "nil ElapsedMs must omit; do not fabricate 0.0")
}

func TestExplainAnalyzeOperatorActuals_IncompatibleFlagCombosStillFailClosed(t *testing.T) {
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
			name: "explain_plus_explain_analyze",
			args: []string{"--explain", "--explain-analyze", q},
			want: "explain-analyze",
		},
		{
			name: "explain_analyze_with_interactive",
			args: []string{"--explain-analyze", "--interactive", q},
			want: "incompatible",
		},
		{
			name: "explain_analyze_with_visualize",
			args: []string{"--explain-analyze", "--visualize", q},
			want: "incompatible",
		},
		{
			name: "explain_analyze_with_visual_format",
			args: []string{"--explain-analyze", "--format", "visual", q},
			want: "incompatible",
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
			require.Error(t, err, "incompatible analyze combo must fail closed")

			msg := err.Error()
			if errBuf.Len() > 0 {
				msg = msg + " " + errBuf.String()
			}
			require.True(t,
				strings.Contains(strings.ToLower(msg), strings.ToLower(tc.want)),
				"error %q must mention %q", msg, tc.want)

			combined := out.String() + errBuf.String()
			require.NotContains(t, combined, `"rows_returned"`,
				"fail-closed combinations must not emit analyze JSON")
			require.NotContains(t, combined, `"operators"`,
				"fail-closed combinations must not emit fabricated operators")
			require.NotContains(t, combined, `"elapsed_ms"`)
		})
	}
}

func TestExplainAnalyzeOperatorActuals_ParseFailureEmitsNoOperatorActuals(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := query.NewQueryCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--explain-analyze", "NOT VALID ZPARQL ;;;"})
	require.Error(t, cmd.Execute())

	combined := out.String() + errBuf.String()
	require.NotContains(t, combined, `"rows_returned"`)
	require.NotContains(t, combined, `"elapsed_ms"`)
	require.NotContains(t, combined, `"operators"`)
	require.NotContains(t, combined, `"op_type"`)
}
