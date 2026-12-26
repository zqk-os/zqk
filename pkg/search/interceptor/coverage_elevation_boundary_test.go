package interceptor

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCoverageElevation_FormatSearchComplianceCommandLine(t *testing.T) {
	t.Parallel()

	gotMode := FormatSearchComplianceCommandLine(ComplianceToolZqkGrep, " --ast ", "func", "Server", "ignored", "Handle", "pkg/api")
	assert.Equal(t, `zqk grep --ast --kind func --recv Server "Handle" pkg/api`, gotMode)

	gotRefs := FormatSearchComplianceCommandLine(ComplianceToolZqkGrepMCP, "", "", "", " NewEngine ", "", ".")
	assert.Equal(t, `zqk_grep --refs NewEngine`, gotRefs)

	gotASTKind := FormatSearchComplianceCommandLine(ComplianceToolZqkGrep, "", "struct", "", "", "Config", "")
	assert.Equal(t, `zqk grep --ast --kind struct "Config"`, gotASTKind)

	gotASTRecv := FormatSearchComplianceCommandLine(ComplianceToolZqkGrep, "", "", "*Engine", "", "", "cmd/")
	assert.Equal(t, `zqk grep --ast --recv *Engine cmd/`, gotASTRecv)

	gotPlain := FormatSearchComplianceCommandLine(ComplianceToolZqkGrep, "", "", "", "", "needle", "pkg/")
	assert.Equal(t, `zqk grep "needle" pkg/`, gotPlain)
}

func TestCoverageElevation_DetectAndEstimateBoundaries(t *testing.T) {
	t.Parallel()

	// Unclosed quotes fail pipeline splitting cleanly.
	assert.False(t, DetectZgrepCompliant(`zgrep "unclosed`))

	hitEmpty, nudgeEmpty := DetectRawFindNonCompliance("   ", t.TempDir())
	assert.False(t, hitEmpty)
	assert.Empty(t, nudgeEmpty)

	hitBadQuote, nudgeBadQuote := DetectRawFindNonCompliance(`find "unclosed`, t.TempDir())
	assert.False(t, hitBadQuote)
	assert.Empty(t, nudgeBadQuote)

	// Bare `find` with zero arguments targets current directory.
	hitBare, nudgeBare := DetectRawFindNonCompliance(`find`, t.TempDir())
	assert.True(t, hitBare)
	assert.Contains(t, nudgeBare, "GH-1220")

	// EstimateComplianceTokensSaved defaults budgeted tokens when estimatedTokens <= 0.
	assert.Equal(t, DefaultEstimatedRawSearchTokens-DefaultBudgetedSearchTokens, EstimateComplianceTokensSaved(5, 5, 0))
	assert.Equal(t, DefaultEstimatedRawSearchTokens-DefaultBudgetedSearchTokens, EstimateComplianceTokensSaved(5, 5, -10))
}

func TestCoverageElevation_ResolveInitializedProjectRoot_Boundaries(t *testing.T) {
	t.Parallel()

	// Empty candidate and empty/dot search path returns empty string.
	assert.Equal(t, "", ResolveInitializedProjectRoot("", ""))
	assert.Equal(t, "", ResolveInitializedProjectRoot("   ", "."))

	// Relative search path with empty candidate resolves relative to dot without panic.
	relResolved := ResolveInitializedProjectRoot("", "nonexistent-relative-subdir-p287")
	assert.NotEqual(t, "nonexistent-relative-subdir-p287", relResolved)

	// Git worktree `.git` file pointing back to an initialized main repository resolves main root.
	mainRepo := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(mainRepo, paths.ProcessDir), paths.DirPerm755))
	wtMetaDir := filepath.Join(mainRepo, ".git", "worktrees", "wt-p287")
	require.NoError(t, fileutil.MkdirAll(wtMetaDir, paths.DirPerm755))

	worktreeDir := t.TempDir()
	gitFile := filepath.Join(worktreeDir, paths.GitWorktreeMetadataEntry)
	require.NoError(t, fileutil.WriteFile(gitFile, []byte("gitdir: "+wtMetaDir+"\n"), paths.FilePerm644))
	subDir := filepath.Join(worktreeDir, "pkg", "nested")
	require.NoError(t, fileutil.MkdirAll(subDir, paths.DirPerm755))

	resolvedMain, err := filepath.EvalSymlinks(mainRepo)
	require.NoError(t, err)
	got := ResolveInitializedProjectRoot(worktreeDir, subDir)
	gotEval, evalErr := filepath.EvalSymlinks(got)
	require.NoError(t, evalErr)
	assert.Equal(t, resolvedMain, gotEval)
}

func TestCoverageElevation_RefreshRollupAndRecordErrors(t *testing.T) {
	t.Parallel()

	// Uninitialized project returns nil cleanly from RefreshAmbientMetricsRollup.
	assert.NoError(t, RefreshAmbientMetricsRollup(t.TempDir()))

	// Initialized repo with no prior metrics-rollup.json creates default payload.
	initFresh := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(initFresh, paths.ProcessDir), paths.DirPerm755))
	require.NoError(t, RefreshAmbientMetricsRollup(initFresh))
	assert.True(t, fileutil.Exists(AmbientMetricsRollupPath(initFresh)))

	// Initialized repo with minimal `{}` JSON populates missing default fields.
	initMinimal := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(initMinimal, paths.ProcessDir), paths.DirPerm755))
	minRollup := AmbientMetricsRollupPath(initMinimal)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(minRollup), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(minRollup, []byte(`{}`), paths.FilePerm644))
	require.NoError(t, RefreshAmbientMetricsRollup(initMinimal))
	minRaw, err := fileutil.ReadFile(minRollup)
	require.NoError(t, err)
	assert.Contains(t, string(minRaw), defaultRollupAdminAction)

	// Corrupt JSON in metrics-rollup.json is safely ignored without error.
	initCorrupt := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(initCorrupt, paths.ProcessDir), paths.DirPerm755))
	corruptRollup := AmbientMetricsRollupPath(initCorrupt)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(corruptRollup), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(corruptRollup, []byte(`{not-valid-json`), paths.FilePerm644))
	require.NoError(t, RefreshAmbientMetricsRollup(initCorrupt))

	// File blocking `.zqk/state/ambient` causes Lstat ENOTDIR error.
	initBlockedState := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(initBlockedState, paths.ProcessDir), paths.DirPerm755))
	stateDir := filepath.Join(initBlockedState, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(stateDir, ambientStateSubdir), []byte("file-blocks-dir"), paths.FilePerm644))
	assert.Error(t, RefreshAmbientMetricsRollup(initBlockedState))
}

func TestCoverageElevation_ComplianceLogIOAndSummaryErrors(t *testing.T) {
	t.Parallel()

	// Blank projectRoot returns empty summary and nil error.
	emptySummary, err := SummarizeComplianceSince("   ", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 0, emptySummary.TotalSearchInvocations)

	// File blocking `.zqk/logs` fails EnsureDir in RecordComplianceEvent, RecordComplianceAndRefreshRollup,
	// SummarizeComplianceSince (ENOTDIR), and SummarizeComplianceMultiSince.
	blockedLogs := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(blockedLogs, paths.ProcessDir), paths.DirPerm755))
	logsBlocker := filepath.Join(blockedLogs, paths.ProjectDataDir, paths.LogsDir)
	require.NoError(t, fileutil.WriteFile(logsBlocker, []byte("not-a-dir"), paths.FilePerm644))

	ev := ComplianceEvent{Kind: ComplianceKindZgrep, Tool: "zgrep", Compliant: true}
	assert.Error(t, RecordComplianceEvent(blockedLogs, ev))
	assert.Error(t, RecordComplianceAndRefreshRollup(blockedLogs, ev))
	_, err = SummarizeComplianceSince(blockedLogs, time.Time{})
	assert.Error(t, err)
	_, err = SummarizeComplianceMultiSince([]string{blockedLogs}, time.Time{})
	assert.Error(t, err)

	// Directory at compliance log path triggers appendLineToFile error, scanner error, and rollup summary error.
	dirLogRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirLogRoot, paths.ProcessDir), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(ComplianceLogPath(dirLogRoot), paths.DirPerm755))
	assert.Error(t, appendLineToFile(ComplianceLogPath(dirLogRoot), []byte("{}\n")))
	_, err = SummarizeComplianceSince(dirLogRoot, time.Time{})
	assert.Error(t, err)
	assert.Error(t, RefreshAmbientMetricsRollup(dirLogRoot))
}

func TestCoverageElevation_SummaryBlankCorruptLinesAndSteeringDefaults(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	logPath := ComplianceLogPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(logPath), paths.DirPerm755))

	nowTS := time.Now().UTC().Format(time.RFC3339)
	content := "\n   \n{bad-json-line}\n" +
		`{"timestamp":"` + nowTS + `","kind":"raw_search_intercepted","tool":"grep","compliant":false,"command_line":"grep foo pkg/","estimated_tokens_saved":0}` + "\n"
	require.NoError(t, fileutil.WriteFile(logPath, []byte(content), paths.FilePerm644))

	summary, err := SummarizeComplianceSince(root, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 1, summary.TotalSearchInvocations)
	assert.Equal(t, 1, summary.RawSearchNonCompliantCount)

	// Non-positive window & minRatioPct fall back to DefaultComplianceSteeringWindow & DefaultComplianceSteeringMinPct.
	sig := EvaluateComplianceSteering(root, 0, 0)
	require.NotNil(t, sig)
	assert.Equal(t, "24h", sig.Window)
	assert.True(t, sig.NonCompliant)
	assert.Contains(t, sig.SteeringCue, "0.0%")
}

func TestCoverageElevation_ParserAndStageBoundaryEdges(t *testing.T) {
	t.Parallel()

	// Long flags --extended-regexp, --ast, --format; short flag -E; format override in rewrite; shell metachar pattern.
	res, err := Intercept(context.Background(), InterceptRequest{
		CommandLine: `grep -E --extended-regexp --ast --format json 'foo$bar'\''baz' pkg/`,
	})
	require.NoError(t, err)
	require.True(t, res.Intercepted)
	assert.Equal(t, ClassificationAST, res.Classification)
	assert.Contains(t, res.RewrittenCommand, "-f json")
	assert.Contains(t, res.RewrittenCommand, `'foo$bar'\''baz'`)

	// ProjectRoot empty with Cwd set falls back cleanly to Cwd.
	cwdRoot := t.TempDir()
	resCwd, err := Intercept(context.Background(), InterceptRequest{
		CommandLine: `rg "Handler" pkg/`,
		Cwd:         cwdRoot,
	})
	require.NoError(t, err)
	assert.True(t, resCwd.Intercepted)

	// isExternalPath with ~/ and nil env resolves OS home dir.
	assert.True(t, isExternalPath("~/outside-dir", cwdRoot, cwdRoot, nil))

	// isNonCodeTarget on an existing extensionless file returns false.
	noExtFile := filepath.Join(cwdRoot, "Makefile")
	require.NoError(t, fileutil.WriteFile(noExtFile, []byte("all:\n\t@true\n"), paths.FilePerm644))
	assert.False(t, isNonCodeTarget("Makefile", cwdRoot))

	// isASTIntent with empty pattern returns false.
	assert.False(t, isASTIntent(&ParsedSearchCommand{}))

	// Unexpected final state type returned from a custom pipeline yields an error.
	badPipeline := pipeline.NewBuilder("bad_state_test", nil).
		AddStage("bad_type", func(_ *pipeline.Context, _ any) (any, error) {
			return "unexpected-string-state", nil
		}).
		Build()
	badInterceptor := &PipelineInterceptor{pipeline: badPipeline}
	_, err = badInterceptor.Intercept(context.Background(), InterceptRequest{CommandLine: "grep foo pkg/"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected final state type")
}
