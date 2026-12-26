package query

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type p287FailingWriter struct{ err error }

func (w p287FailingWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

type p287FailingReader struct{ err error }

func (r p287FailingReader) Read(_ []byte) (int, error) {
	return 0, r.err
}

func p287SetupTestKernel(t *testing.T) (string, *cli.Processor) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Cleanup(func() {
		cli.UnregisterStorageForProjectRoot(tmpDir)
		assert.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)))
	})
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewQueryCmd()
	cmd.SetContext(context.Background())
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	return tmpDir, proc
}

func TestCoverageElevation_ParseOptionsAndQueryInputErrors(t *testing.T) {
	t.Parallel()

	// Bare command with no flags registered exercises missing-flag fallbacks.
	opts, err := parseQueryRunOptions(&cobra.Command{})
	require.NoError(t, err)
	assert.Equal(t, queryRunOptions{}, opts)

	// Mismatched flag type causes FlagBag.Err() in parseQueryRunOptions and runQuery.
	badCmd := &cobra.Command{}
	badCmd.Flags().Int("format", 42, "wrong type for format")
	_, err = parseQueryRunOptions(badCmd)
	require.Error(t, err)
	require.Error(t, runQuery(badCmd, nil))

	// NUL byte in file path fails closed.
	cmd := NewQueryCmd()
	_, err = readQueryFromFileOrStdin(cmd, "bad\x00query.zparql")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "contains NUL byte")

	// Directory path succeeds Open but fails Read inside readQueryFromFileOrStdin.
	dirPath := t.TempDir()
	_, err = readQueryFromFileOrStdin(cmd, dirPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read query from file")
}

func TestCoverageElevation_RunQueryExecutionAndFormatBoundaries(t *testing.T) {
	tmpDir, proc := p287SetupTestKernel(t)
	require.NotEmpty(t, tmpDir)
	require.NotNil(t, proc)

	// Mismatched UNION headers fail deterministically inside ExecuteIndexedQuery via runQuery.
	cmd := NewQueryCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"MATCH (g:goal) RETURN g.id AS a UNION MATCH (m:milestone) RETURN m.id AS b;"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query execution failed")

	// writeQueryExplainOutput propagates PlanIndexedQuery error on nil AST.
	err = writeQueryExplainOutput(context.Background(), &out, nil, nil, "MATCH", "json", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query planning failed")

	// writeFormattedQueryOutput rejects unknown format.
	err = writeFormattedQueryOutput(context.Background(), &out, "MATCH", &traversal.QueryResult{}, nil, "xml", "xml", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported format")
}

func TestCoverageElevation_KindExtractionValidationAndIndexLoad(t *testing.T) {
	tmpDir, proc := p287SetupTestKernel(t)
	goalDir := filepath.Join(tmpDir, ".zqk", "process", "goals")
	require.NoError(t, fileutil.MkdirAll(goalDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(goalDir, "GOAL-P287-001.yaml"),
		[]byte("id: GOAL-P287-001\nkind: goal\ntitle: P287 Goal\n"),
		paths.FilePerm644,
	))

	// Nil AST and union arms for collectQueryKinds / collectExplicitQueryKinds / extractExplicitKinds.
	kindsSet := map[string]struct{}{}
	assert.True(t, collectQueryKinds(nil, kindsSet))
	collectExplicitQueryKinds(nil, kindsSet)
	assert.Nil(t, extractExplicitKinds(nil))
	assert.Nil(t, extractExplicitKinds(&traversal.QueryAST{}))

	unionAST := &traversal.QueryAST{
		Patterns: []traversal.PathPattern{{Nodes: []traversal.NodePattern{{Variable: "g", Kind: "goal"}}}},
		Union: []*traversal.QueryAST{
			{Patterns: []traversal.PathPattern{{Nodes: []traversal.NodePattern{{Variable: "u", Kind: ""}}}}},
			{Patterns: []traversal.PathPattern{{Nodes: []traversal.NodePattern{{Variable: "m", Kind: "milestone"}}}}},
		},
	}
	assert.Nil(t, extractTargetKinds(unionAST))
	assert.Equal(t, []string{"goal", "milestone"}, extractExplicitKinds(unionAST))

	// queryKindKnown nil registry and empty kind.
	assert.False(t, queryKindKnown(nil, "goal"))
	assert.False(t, queryKindKnown(objects.GetGlobalFieldRegistry(), ""))

	// loadQueryIndex nil processor returns empty index.
	assert.NotNil(t, loadQueryIndex(context.Background(), nil, unionAST, nil))

	// loadIDLookupIndex infers kind from ID prefix, rejects uninferable ID, and handles storage list error.
	inferredIdx, ok := loadIDLookupIndex(context.Background(), proc, traversal.IDLookup{ID: "GOAL-P287-001"})
	require.True(t, ok)
	_, found := inferredIdx.GetNode("GOAL-P287-001")
	assert.True(t, found)

	uninferableIdx, ok := loadIDLookupIndex(context.Background(), proc, traversal.IDLookup{ID: "UNRECOGNIZED-P287"})
	assert.False(t, ok)
	assert.Nil(t, uninferableIdx)

	errIdx, ok := loadIDLookupIndex(context.Background(), proc, traversal.IDLookup{Kind: "nonexistent_kind_p287", ID: "X-1"})
	assert.True(t, ok)
	assert.Empty(t, errIdx.GetAllNodeIDs())

	// PopulateIndexFromStorage skips kinds whose storage list returns error.
	popIdx := traversal.NewGraphIndex()
	require.NoError(t, PopulateIndexFromStorage(context.Background(), proc, popIdx, "nonexistent_kind_p287"))
	assert.Empty(t, popIdx.GetAllNodeIDs())
}

func TestCoverageElevation_ExplainAndPlannerBoundaries(t *testing.T) {
	t.Parallel()

	// Helper nil/guard branches in query_explain.go.
	assert.Nil(t, unwrapUnaryRoot(nil, traversal.OpLimit))
	assert.Nil(t, attributionRoot(nil))
	assert.Nil(t, attributionRoot(&traversal.PhysicalPlan{}))
	assert.False(t, instrumentableNonSeed(nil, nil))

	// collectOperatorActuals skips nil children safely.
	planWithNilChild := &traversal.PhysicalPlan{
		Root: &traversal.PhysicalOperator{
			Type:     traversal.OpProject,
			Children: []*traversal.PhysicalOperator{nil},
		},
	}
	actuals := collectOperatorActuals(planWithNilChild, 0, 0)
	require.Len(t, actuals, 1)

	// Nil plan errors and unsupported format errors.
	var buf bytes.Buffer
	require.Error(t, writeExplainAnalyze(&buf, nil, 0, 0, "json"))
	require.Error(t, writeExplainPlan(&buf, nil, "json"))
	require.Error(t, writeExplainPlan(&buf, planWithNilChild, "xml"))
	require.Error(t, validateExplainFlagCombo(false, true, false, false, "xml"))

	// ExecuteIndexedQuery handles nil ctx and nil idx cleanly.
	ast, err := traversal.ParseZPARQL("MATCH (g:goal) RETURN g.id;")
	require.NoError(t, err)
	res, plan, err := ExecuteIndexedQuery(nil, nil, ast) //nolint:staticcheck // intentionally testing nil-context fallback
	require.NoError(t, err)
	assert.NotNil(t, res)
	assert.NotNil(t, plan)
}

func TestCoverageElevation_REPLBoundaryBranches(t *testing.T) {
	tmpDir, proc := p287SetupTestKernel(t)
	require.NotEmpty(t, tmpDir)

	// Clean EOF without .exit, .format envelope, .explain/.explain-analyze format args and errors,
	// empty semicolon query, and unknown kind validation error in REPL.
	script := strings.Join([]string{
		".format envelope",
		";",
		"MATCH (x:nonexistent_kind_p287) RETURN x.id;",
		"MATCH (g:goal) RETURN g.id;",
		".explain yaml",
		".explain bogus_fmt",
		".explain-analyze yaml",
		".explain-analyze bogus_fmt",
	}, "\n") + "\n"

	cmd := NewQueryCmd()
	cmd.SetContext(context.Background())
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(script))
	require.NoError(t, RunInteractiveREPL(cmd, proc, false))

	assert.Contains(t, outBuf.String(), "Output format set to: stream")
	assert.Contains(t, errBuf.String(), "unknown object kind: nonexistent_kind_p287")
	assert.Contains(t, errBuf.String(), "Explain Error:")
	assert.Contains(t, errBuf.String(), "Explain Analyze Error:")

	// renderQueryResult error paths for JSON and stream/envelope plus stream success path.
	res := &traversal.QueryResult{Headers: []string{"id"}, Rows: []map[string]any{{"id": "G-1"}}}
	failW := p287FailingWriter{err: errors.New("write boom")}
	renderQueryResult(failW, res, nil, "json", "", time.Millisecond)
	renderQueryResult(failW, res, nil, "envelope", "MATCH (n) RETURN n.id;", time.Millisecond)

	var streamOut bytes.Buffer
	renderQueryResult(&streamOut, res, nil, "stream", "MATCH (n) RETURN n.id;", time.Millisecond)
	assert.Contains(t, streamOut.String(), `"frame_type":"header"`)
}

func TestCoverageElevation_StreamBoundariesAndErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// Nil writer fails closed.
	require.Error(t, StreamQueryResult(ctx, nil, "MATCH (n) RETURN n.id;", nil, 0, 0))

	// Nil result and non-positive chunkSize / bufferCapacity fall back to defaults.
	var buf bytes.Buffer
	require.NoError(t, StreamQueryResult(ctx, &buf, "MATCH (n) RETURN n.id;", nil, 0, 0))
	assert.Contains(t, buf.String(), `"frame_type":"header"`)
	assert.Contains(t, buf.String(), `"frame_type":"trailer"`)

	// planOnlyHeaderName branches: Alias, Property, Variable-only, Expression-only.
	assert.Equal(t, "aliased", planOnlyHeaderName(traversal.ProjectionItem{Alias: "aliased", Variable: "g", Property: "id"}))
	assert.Equal(t, "g.id", planOnlyHeaderName(traversal.ProjectionItem{Variable: "g", Property: "id"}))
	assert.Equal(t, "g", planOnlyHeaderName(traversal.ProjectionItem{Variable: "g"}))
	assert.Equal(t, "count(*)", planOnlyHeaderName(traversal.ProjectionItem{Expression: "count(*)"}))

	// headerOperatorsFromReport returns nil for empty input.
	assert.Nil(t, headerOperatorsFromReport(nil))

	// VerifyPortableStream boundaries: nil reader, blank lines + malformed JSON, invalid frame type, reader error.
	require.ErrorIs(t, VerifyPortableStream(nil), traversal.ErrStreamTruncated)
	require.ErrorIs(t, VerifyPortableStream(strings.NewReader("\n\n{malformed-json}\n")), traversal.ErrStreamTruncated)
	require.Error(t, VerifyPortableStream(strings.NewReader(`{"frame_type":"invalid_frame_kind"}`+"\n")))
	require.ErrorIs(t, VerifyPortableStream(p287FailingReader{err: errors.New("read boom")}), traversal.ErrStreamTruncated)
}
