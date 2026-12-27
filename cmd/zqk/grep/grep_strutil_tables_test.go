package grep

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"text/tabwriter"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"gopkg.in/yaml.v3"
)

const pinReindexLine = "✓ Trigram index successfully rebuilt and cached.\n"

func tabwriterReference(t *testing.T, lines ...string) string {
	t.Helper()
	var b bytes.Buffer
	tw := tabwriter.NewWriter(&b, 0, 2, 2, ' ', 0)
	for _, line := range lines {
		fmt.Fprintln(tw, line)
	}
	require.NoError(t, tw.Flush())
	return b.String()
}

func renderPin(t *testing.T, render func(io.Writer) error) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, render(&b))
	return b.String()
}

func TestGrepTables_FilesAndCountsPinned(t *testing.T) {
	result := &search.SearchResult{
		Files:      []string{"a.go", "dir/longer_name.go"},
		FileCounts: []search.FileMatchCount{{File: "a.go", Count: 3}, {File: "dir/longer_name.go", Count: 12}},
	}
	require.Equal(t, "FILE\na.go\ndir/longer_name.go\n", renderPin(t, func(w io.Writer) error {
		return renderFilesWithMatchesResult(w, "table", result)
	}))
	require.Equal(t, ""+
		"FILE                COUNT\n"+
		"a.go                3\n"+
		"dir/longer_name.go  12\n", renderPin(t, func(w io.Writer) error {
		return renderCountResult(w, "table", result)
	}))
}

func TestGrepTables_MatchTablesPinned(t *testing.T) {
	plain := &search.SearchResult{Matches: []search.Match{
		{File: "a.go", Line: 7, Column: 2, SymbolKind: "func", SymbolName: "Run", Receiver: "*Engine", LineContent: "  func (e *Engine) Run() {"},
		{File: "pkg/b.go", Line: 12, Column: 1, SymbolKind: "struct", SymbolName: "Opts", LineContent: "type Opts struct"},
		{File: "c.mk", Line: 3, Column: 1, LineContent: "build:\tgo build"},
	}}
	require.Equal(t, ""+
		"FILE      LINE  COL  SYMBOL                LINE_CONTENT\n"+
		"a.go      7     2    [func] (*Engine) Run  func (e *Engine) Run() {\n"+
		"pkg/b.go  12    1    [struct] Opts         type Opts struct\n"+
		"c.mk      3     1    -                     build:  go build\n", renderPin(t, func(w io.Writer) error {
		return renderTableMatches(w, plain)
	}))

	refs := &search.SearchResult{Matches: []search.Match{
		{RefRole: search.RefRoleDefinition, File: "a.go", Line: 7, SymbolKind: "method", Receiver: "Engine", LineContent: "func (e Engine) Run()"},
		{RefRole: search.RefRoleDefinition, File: "b.go", Line: 9, LineContent: "var Run = 1"},
		{RefRole: "reference", File: "c.go", Line: 11, EnclosingSymbol: "main", LineContent: "Run()"},
		{RefRole: "reference", File: "d.go", Line: 2, LineContent: "_ = Run"},
	}}
	require.Equal(t, ""+
		"ROLE        FILE  LINE  CONTEXT          LINE_CONTENT\n"+
		"definition  a.go  7     method (Engine)  func (e Engine) Run()\n"+
		"definition  b.go  9     symbol           var Run = 1\n"+
		"reference   c.go  11    in main          Run()\n"+
		"reference   d.go  2     -                _ = Run\n", renderPin(t, func(w io.Writer) error {
		return renderTableMatches(w, refs)
	}))
}

func TestGrepTables_CallGraphTablesMatchTabwriter(t *testing.T) {
	callers := &search.CallerResult{Callers: []search.CallerMatch{
		{File: "a.go", CallerName: "main", CallerKind: "func", CallerLine: 3, CallLine: 5, CallText: "Run()", Language: "go"},
		{File: "Makefile.go", CallerName: "build", CallerKind: "method", CallerLine: 10, CallLine: 12, CallText: "x\tRun()", Language: "go"},
	}}
	require.Equal(t, tabwriterReference(t,
		"CALLER\tKIND\tFILE\tCALLER_LINE\tCALL_LINE\tLANG\tCALL_TEXT",
		"main\tfunc\ta.go\t3\t5\tgo\tRun()",
		"build\tmethod\tMakefile.go\t10\t12\tgo\tx\tRun()",
	), renderPin(t, func(w io.Writer) error { return renderCallerResult(w, formatTable, 0, callers) }))

	callees := &search.CalleeResult{Callees: []search.CalleeEntry{
		{CalleeName: "Load", File: "a.go", Line: 4, Column: 9, CallerLine: 2, Language: "go", Snippet: "cfg := Load()"},
	}}
	require.Equal(t, ""+
		"CALLEE  FILE  LINE  COL  CALLER_LINE  LANG  SNIPPET\n"+
		"Load    a.go  4     9    2            go    cfg := Load()\n",
		renderPin(t, func(w io.Writer) error { return renderCalleeResult(w, formatTable, 0, callees) }))

	impact := &search.ImpactResult{Nodes: []search.ImpactNode{
		{Depth: 1, Symbol: "main", ViaSymbol: "Run", File: "cmd/main.go", Line: 8, Language: "go", Snippet: "Run()"},
	}}
	require.Equal(t, ""+
		"DEPTH  SYMBOL  VIA  FILE         LINE  LANG  SNIPPET\n"+
		"1      main    Run  cmd/main.go  8     go    Run()\n",
		renderPin(t, func(w io.Writer) error { return renderImpactResult(w, formatTable, 0, impact) }))
}

func encoderReference(t *testing.T, format string, v any) string {
	t.Helper()
	var b bytes.Buffer
	if format == "yaml" {
		require.NoError(t, yaml.NewEncoder(&b).Encode(v))
		return b.String()
	}
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(v))
	return b.String()
}

func TestGrepStructured_MatchesEncoderBytes(t *testing.T) {
	result := &search.SearchResult{
		Matches:    []search.Match{{File: "a.go", Line: 1, LineContent: "x <b> & y"}},
		Files:      []string{"a.go"},
		FileCounts: []search.FileMatchCount{{File: "a.go", Count: 1}},
	}
	summary := interceptor.ComplianceSummary{TotalSearchInvocations: 4, ZgrepCompliantCount: 3}
	report := search.BenchReport{}
	for _, format := range []string{"json", "yaml"} {
		require.Equal(t, encoderReference(t, format, search.ToFilesWithMatchesResult(result)),
			renderPin(t, func(w io.Writer) error { return renderFilesWithMatchesResult(w, format, result) }))
		require.Equal(t, encoderReference(t, format, search.ToCountResult(result)),
			renderPin(t, func(w io.Writer) error { return renderCountResult(w, format, result) }))
		require.Equal(t, encoderReference(t, format, result),
			renderPin(t, func(w io.Writer) error { return renderGrepResult(w, format, result) }))
		require.Equal(t, encoderReference(t, format, report),
			renderPin(t, func(w io.Writer) error { return renderBenchReport(w, format, report) }))
		require.Equal(t, encoderReference(t, format, summary),
			renderPin(t, func(w io.Writer) error { return renderComplianceROI(w, format, "/repo", "log", summary) }))
	}
}

func TestGrepReindex_TextLinePinned(t *testing.T) {
	dir := setupTestCodebase(t)
	for _, query := range []string{"", "Engine"} {
		var b bytes.Buffer
		done, err := runGrepReindex(&b, search.NewEngine(dir), search.SearchOptions{Path: dir, Query: query}, "table")
		require.NoError(t, err)
		require.Equal(t, query == "", done)
		require.Equal(t, pinReindexLine, b.String())
	}
	var b bytes.Buffer
	done, err := runGrepReindex(&b, search.NewEngine(dir), search.SearchOptions{Path: dir}, "json")
	require.NoError(t, err)
	require.True(t, done)
	require.True(t, strings.HasPrefix(b.String(), "{\n  \""), b.String())
	require.True(t, json.Valid(b.Bytes()))
}
