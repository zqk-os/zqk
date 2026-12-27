package grep

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingGrepWriter struct {
	err error
}

func (w failingGrepWriter) Write(p []byte) (int, error) {
	return 0, w.err
}

func TestGrepCallGraphHelpers_EmptyAndErrorBoundaries(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"go", "python"}, splitRawLanguages([]string{"go, , , python"}))
	_, err := parseCallGraphOptions(&cobra.Command{})
	require.Error(t, err)
	assert.Equal(t, []string{"pkg/sub"}, resolveScopedPaths("/repo", "pkg/sub"))

	var out bytes.Buffer
	engine := search.NewEngine(t.TempDir())
	require.NoError(t, runGrepCallGraph(context.Background(), &out, engine, t.TempDir(), search.SearchOptions{}, callGraphOptions{Mode: callGraphModeNone}, "lines"))

	// Empty symbol / invalid language error paths across callers, callees, and impact.
	require.Error(t, runGrepCallers(context.Background(), &out, engine, t.TempDir(), search.SearchOptions{}, "", "lines", ""))
	require.Error(t, runGrepCallees(context.Background(), &out, t.TempDir(), search.SearchOptions{Query: ""}, callGraphOptions{}, "lines"))
	_, err = findCalleesForLanguages(t.TempDir(), nil, "Foo", []string{"go", "not_a_real_lang"}, 10)
	require.Error(t, err)
	require.Error(t, runGrepImpact(context.Background(), &out, engine, t.TempDir(), search.SearchOptions{Query: ""}, callGraphOptions{Depth: 1}, "lines"))

	// edgesFromImpact nil/empty and blank symbol skipping.
	assert.Nil(t, edgesFromImpact(nil))
	edges := edgesFromImpact(&search.ImpactResult{
		Nodes: []search.ImpactNode{
			{Symbol: "", ViaSymbol: "Root"},
			{Symbol: "Caller", ViaSymbol: ""},
			{Symbol: "Caller", ViaSymbol: "Root", File: "a.go", Line: 3, Language: "go"},
		},
	})
	require.Len(t, edges, 1)

	// Invalid graph format, empty table, empty grouped compact, and max_matches truncation footer.
	require.Error(t, writeCallGraph(&out, "Root", edges, search.GraphFormat("bogus")))
	require.NoError(t, writeTable(&out, []string{"H"}, nil))
	require.NoError(t, writeGroupedCompact(&out, 100, nil, 0, "items", false))

	out.Reset()
	require.NoError(t, writeGroupedCompact(&out, 0, []groupedCompactLine{{file: "a.go", line: "  line\n"}}, 1, "callees", true))
	assert.Contains(t, out.String(), "max_matches")
}

func TestGrepCallGraphRenderers_NilAndMultiLangTruncation(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	for _, format := range []string{formatCompact, formatTable, "lines"} {
		require.NoError(t, renderCallerResult(&out, format, 100, nil))
		require.NoError(t, renderCalleeResult(&out, format, 100, nil))
		require.NoError(t, renderImpactResult(&out, format, 100, nil))
	}
	assert.Empty(t, out.String())

	// Multi-language callee merge truncation when maxResults=1 across Go + Python files.
	dir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "main.go"), []byte("package p\nfunc Entry() { helperA(); helperB() }\nfunc helperA() {}\nfunc helperB() {}\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "app.py"), []byte("def Entry():\n    py_helper()\n"), paths.FilePerm644))

	res, err := findCalleesForLanguages(dir, nil, "Entry", []string{"go", "python"}, 1)
	require.NoError(t, err)
	assert.True(t, res.Truncated)
	assert.Len(t, res.Callees, 1)
}

func TestGrepRenderersAndFormatBoundaries(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, countShownGrepItems(search.SearchOptions{}, nil))

	var out bytes.Buffer
	require.NoError(t, renderFilesWithMatchesResult(&out, "table", nil))
	require.NoError(t, renderCountResult(&out, "table", nil))
	require.NoError(t, renderTableMatches(&out, nil))
	assert.Empty(t, out.String())

	// renderBenchReport YAML format.
	require.NoError(t, renderBenchReport(&out, "yaml", search.BenchReport{Query: "Engine"}))
	assert.Contains(t, out.String(), "Engine")

	// renderTextMatches truncation write error.
	err := renderTextMatches(failingGrepWriter{err: errors.New("write fail")}, &search.SearchResult{Truncated: true})
	require.Error(t, err)

	// renderTextMatchLine definition with empty SymbolKind defaults to "symbol".
	out.Reset()
	renderTextMatchLine(&out, search.Match{
		File: "a.go", Line: 5, Column: 1, RefRole: search.RefRoleDefinition, SymbolName: "Alpha", LineContent: "type Alpha struct{}",
	})
	assert.Contains(t, out.String(), "[definition symbol]")

	// renderTableMatches: RefRole definition with empty SymbolKind + receiver.
	out.Reset()
	require.NoError(t, renderTableMatches(&out, &search.SearchResult{
		Matches: []search.Match{
			{File: "a.go", Line: 10, RefRole: search.RefRoleDefinition, Receiver: "*Engine", LineContent: "func (e *Engine) Run()"},
		},
	}))
	assert.Contains(t, out.String(), "symbol (*Engine)")

	// renderTableMatches: non-refs branch (plain text, function symbol, method with receiver).
	out.Reset()
	require.NoError(t, renderTableMatches(&out, &search.SearchResult{
		Matches: []search.Match{
			{File: "a.go", Line: 1, Column: 1, LineContent: "plain match"},
			{File: "a.go", Line: 2, Column: 1, SymbolKind: "func", SymbolName: "Boot", LineContent: "func Boot()"},
			{File: "a.go", Line: 3, Column: 1, SymbolKind: "method", Receiver: "*Engine", SymbolName: "Start", LineContent: "func (e *Engine) Start()"},
		},
	}))
	assert.Contains(t, out.String(), "[func] Boot")
	assert.Contains(t, out.String(), "[method] (*Engine) Start")
}

func TestGrepROIStatsReindexAndExecutionErrors(t *testing.T) {
	// Missing flags on bare cobra commands cover FlagBag and Get* error checks.
	require.Error(t, runGrepExecution(&cobra.Command{}, nil))
	require.Error(t, runGrepROI(&cobra.Command{}, nil))
	require.Error(t, runGrepStats(&cobra.Command{}, nil))

	// Partial commands missing min-compliance, repos, and since flags in runGrepROI.
	cmdMissingMin := &cobra.Command{}
	cmdMissingMin.Flags().String("format", "", "")
	cmdMissingMin.Flags().String("path", "", "")
	require.Error(t, runGrepROI(cmdMissingMin, nil))

	cmdMissingRepos := &cobra.Command{}
	cmdMissingRepos.Flags().String("format", "", "")
	cmdMissingRepos.Flags().String("path", "", "")
	cmdMissingRepos.Flags().Float64("min-compliance", 0, "")
	require.Error(t, runGrepROI(cmdMissingRepos, nil))

	cmdMissingSince := &cobra.Command{}
	cmdMissingSince.Flags().String("format", "", "")
	cmdMissingSince.Flags().String("path", "", "")
	cmdMissingSince.Flags().Float64("min-compliance", 0, "")
	cmdMissingSince.Flags().StringSlice("repos", nil, "")
	require.Error(t, runGrepROI(cmdMissingSince, nil))

	// parseGrepOptions propagates parseCallGraphOptions error when called directly.
	badCG := NewGrepCmd()
	require.NoError(t, badCG.Flags().Set("callers", "true"))
	require.NoError(t, badCG.Flags().Set("callees", "true"))
	_, _, _, err := parseGrepOptions(badCG, []string{"Sym"})
	require.Error(t, err)

	// Reindex YAML format and stats error path (nonexistent target path).
	repoDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoDir, "sample.go"), []byte("package p\nfunc Hello() {}\n"), paths.FilePerm644))
	var yamlBuf bytes.Buffer
	done, err := runGrepReindex(&yamlBuf, search.NewEngine(repoDir), search.SearchOptions{Path: repoDir}, "yaml")
	require.NoError(t, err)
	assert.True(t, done)
	assert.NotEmpty(t, yamlBuf.String())

	statsCmd := NewGrepCmd()
	statsCmd.SetArgs([]string{"--stats", filepath.Join(repoDir, "does-not-exist")})
	require.Error(t, statsCmd.Execute())
}

func TestGrepROIAndComplianceErrorPathsAndUnrootedFallback(t *testing.T) {
	// Directory at compliance log path triggers SummarizeComplianceSince, SummarizeComplianceMultiSince,
	// and RecordComplianceAndRefreshRollup errors deterministically across macOS and Linux.
	corruptRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(interceptor.ComplianceLogPath(corruptRoot), paths.DirPerm755))

	roiSingle := NewGrepCmd()
	roiSingle.SetArgs([]string{"--roi", corruptRoot})
	require.Error(t, roiSingle.Execute())

	roiMulti := NewGrepCmd()
	roiMulti.SetArgs([]string{"--roi", "--repos", corruptRoot})
	require.Error(t, roiMulti.Execute())

	// Best-effort compliance recording logs debug error without panicking.
	assert.NotPanics(t, func() {
		recordGrepCompliance(context.Background(), corruptRoot, search.SearchOptions{Query: "Hello", Path: corruptRoot}, callGraphModeNone, 1, 1, 10)
	})

	// Failing stdout writer causes renderComplianceROI error in runGrepROI.
	cleanRoot := t.TempDir()
	roiWriteErr := NewGrepCmd()
	roiWriteErr.SetOut(failingGrepWriter{err: errors.New("stdout closed")})
	roiWriteErr.SetArgs([]string{"--roi", "-f", "json", cleanRoot})
	require.Error(t, roiWriteErr.Execute())

	// Bench mode error path (invalid regex fails RunSelfBench).
	benchErrCmd := NewGrepCmd()
	benchErrCmd.SetArgs([]string{"--bench", "-e", "[unclosed", cleanRoot})
	require.Error(t, benchErrCmd.Execute())

	// resolveROIProjectRoot inside an initialized project and outside any project + runGrepExecution outside project.
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")
	projRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, paths.ProjectDataDir), paths.DirPerm755))
	t.Chdir(projRoot)
	assert.NotEmpty(t, resolveROIProjectRoot("", nil))

	unrooted := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(unrooted, "a.go"), []byte("package a\nfunc Needle() {}\n"), paths.FilePerm644))
	t.Chdir(unrooted)
	assert.Equal(t, ".", resolveROIProjectRoot("", nil))

	execCmd := NewGrepCmd()
	var out bytes.Buffer
	execCmd.SetOut(&out)
	execCmd.SetArgs([]string{"Needle"})
	require.NoError(t, execCmd.Execute())
	assert.Contains(t, out.String(), "Needle")
}
