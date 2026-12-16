package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGrepTool_IncludeExcludeAndSchemaParity(t *testing.T) {
	s, root := newInitializedProfileTestServer(t, ToolProfileMinimal, nil)

	// Verify schema exposes include, exclude, and all 11 polyglot languages.
	toolName := GetToolName(coreToolGrep)
	toolDef, ok := s.tools[toolName]
	require.True(t, ok, "expected %s tool to be registered", toolName)
	for _, lang := range []string{"Go", "TypeScript/JS", "Python", "Rust", "Java", "C#", "C/C++", "PHP", "Kotlin", "Shell", "Ruby"} {
		assert.Contains(t, toolDef.Description, lang)
	}
	schema, ok := toolDef.InputSchema.(map[string]any)
	require.True(t, ok)
	props, ok := schema["properties"].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, props, "include")
	assert.Contains(t, props, "exclude")

	// Seed source and test files containing the same sentinel token.
	srcDir := filepath.Join(root, "pkg", "demo")
	require.NoError(t, fileutil.MkdirAll(srcDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(srcDir, "app.go"), []byte("package demo\nfunc RunGrepTarget() {}\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(srcDir, "app_test.go"), []byte("package demo\nfunc TestRunGrepTarget() {}\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(srcDir, "script.rb"), []byte("def run_grep_target\nend\n"), paths.FilePerm644))

	// Exclude test files.
	resAny, err := HandleGrep(context.Background(), s, map[string]any{
		"query":   "RunGrepTarget",
		"exclude": []any{"*_test.go"},
	})
	require.NoError(t, err)
	res, ok := resAny.(*search.SearchResult)
	require.True(t, ok)
	require.Equal(t, 1, res.TotalMatches)
	assert.Contains(t, res.Matches[0].File, "app.go")
	assert.NotContains(t, res.Matches[0].File, "app_test.go")

	// Include only test files.
	resAny, err = HandleGrep(context.Background(), s, map[string]any{
		"query":   "RunGrepTarget",
		"include": []any{"*_test.go"},
	})
	require.NoError(t, err)
	res, ok = resAny.(*search.SearchResult)
	require.True(t, ok)
	require.Equal(t, 1, res.TotalMatches)
	assert.Contains(t, res.Matches[0].File, "app_test.go")

	// Polyglot AST search for Ruby function with include filter.
	resAny, err = HandleGrep(context.Background(), s, map[string]any{
		"ast":     true,
		"kind":    "func",
		"include": []any{"*.rb"},
	})
	require.NoError(t, err)
	res, ok = resAny.(*search.SearchResult)
	require.True(t, ok)
	require.GreaterOrEqual(t, res.TotalMatches, 1)
	assert.Equal(t, "run_grep_target", res.Matches[0].SymbolName)

	// Uninitialized brownfield server root must not create .zqk telemetry artifacts.
	assert.False(t, fileutil.Exists(filepath.Join(root, paths.ProjectDataDir)))
}

func TestGrepTool_RecordsComplianceAndRollupWhenInitialized(t *testing.T) {
	s, root := newInitializedProfileTestServer(t, ToolProfileMinimal, nil)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProcessDir), paths.DirPerm755))

	srcDir := filepath.Join(root, "pkg", "demo")
	require.NoError(t, fileutil.MkdirAll(srcDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(srcDir, "app.go"), []byte("package demo\nfunc MCPRoiTarget() {}\n"), paths.FilePerm644))

	resAny, err := HandleGrep(context.Background(), s, map[string]any{
		"query":  "MCPRoiTarget",
		"format": "compact",
	})
	require.NoError(t, err)
	resMap, ok := resAny.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, 1, resMap["total_matches"])

	summary, err := interceptor.SummarizeCompliance(root)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.TotalSearchInvocations)
	assert.Equal(t, 1, summary.ZgrepCompliantCount)
	assert.Equal(t, 1, summary.CompliantByTool[interceptor.ComplianceToolZqkGrepMCP])
	assert.Greater(t, summary.EstimatedTokensSaved, 0)

	rollupBytes, err := fileutil.ReadFile(interceptor.AmbientMetricsRollupPath(root))
	require.NoError(t, err)
	var rollup map[string]any
	require.NoError(t, json.Unmarshal(rollupBytes, &rollup))
	assert.Equal(t, float64(1), rollup["search_invocations"])
	assert.Equal(t, float64(1), rollup["zgrep_compliant_count"])
	assert.Greater(t, rollup["estimated_tokens_saved"], float64(0))
}
