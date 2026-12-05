package search

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupPolyglotImpactRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()

	files := map[string]string{
		"go/leaf.go": `package sample

func leafOp(v int) int {
	return v + 1
}
`,
		"go/mid.go": `package sample

func midOp(v int) int {
	return leafOp(v)
}

func altMidOp(v int) int {
	return leafOp(v * 2)
}
`,
		"go/entry.go": `package sample

func entryOp(v int) int {
	return midOp(v)
}

func topEntryOp(v int) int {
	return entryOp(v)
}
`,
		"go/cycle.go": `package sample

func ping(n int) int {
	if n <= 0 {
		return 0
	}
	return pong(n - 1)
}

func pong(n int) int {
	if n <= 0 {
		return 0
	}
	return ping(n - 1)
}
`,
		"py/pipeline.py": `def py_leaf(x):
    return x + 1

def py_mid(x):
    return py_leaf(x)

def py_entry(x):
    return py_mid(x)
`,
		"ts/core.ts": `export function tsLeaf(id: string): string {
	return id.trim();
}

export function tsMid(id: string): string {
	return tsLeaf(id);
}
`,
		"ts/app.ts": `import { tsMid } from "./core";

export function tsEntry(id: string): string {
	return tsMid(id);
}
`,
	}

	for rel, content := range files {
		full := filepath.Join(dir, rel)
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
		require.NoError(t, fileutil.WriteFile(full, []byte(content), 0o644))
	}
	return dir
}

func TestFindImpact_TwoHopPolyglotChains(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotImpactRepo(t)

	t.Run("Go 2-hop chain", func(t *testing.T) {
		res, err := FindImpact(ImpactOptions{
			Root:     dir,
			Symbol:   "leafOp",
			MaxDepth: 2,
		})
		require.NoError(t, err)
		require.NotNil(t, res)

		assert.Equal(t, "leafOp", res.RootSymbol)
		assert.Equal(t, 2, res.MaxDepth)
		assert.False(t, res.Truncated)
		assert.Equal(t, 2, res.DirectCount)
		assert.Equal(t, 1, res.TransitiveCount)
		require.Len(t, res.Nodes, 3)

		// Depth 1 nodes sorted by File, Line, Symbol
		assert.Equal(t, "midOp", res.Nodes[0].Symbol)
		assert.Equal(t, 1, res.Nodes[0].Depth)
		assert.Equal(t, "leafOp", res.Nodes[0].ViaSymbol)
		assert.Equal(t, "go", res.Nodes[0].Language)
		assert.Equal(t, filepath.Join("go", "mid.go"), res.Nodes[0].File)
		assert.Equal(t, 4, res.Nodes[0].Line)
		assert.Equal(t, "return leafOp(v)", res.Nodes[0].Snippet)

		assert.Equal(t, "altMidOp", res.Nodes[1].Symbol)
		assert.Equal(t, 1, res.Nodes[1].Depth)
		assert.Equal(t, "leafOp", res.Nodes[1].ViaSymbol)

		// Depth 2 node
		assert.Equal(t, "entryOp", res.Nodes[2].Symbol)
		assert.Equal(t, 2, res.Nodes[2].Depth)
		assert.Equal(t, "midOp", res.Nodes[2].ViaSymbol)
		assert.Equal(t, filepath.Join("go", "entry.go"), res.Nodes[2].File)
		assert.Equal(t, "go", res.Nodes[2].Language)

		// AffectedFiles deduplicated and sorted
		assert.Equal(t, []string{
			filepath.Join("go", "entry.go"),
			filepath.Join("go", "mid.go"),
		}, res.AffectedFiles)
	})

	t.Run("Python 2-hop chain", func(t *testing.T) {
		res, err := FindImpact(ImpactOptions{
			Root:   dir,
			Symbol: "py_leaf",
			Lang:   "python",
		})
		require.NoError(t, err)
		require.NotNil(t, res)

		assert.Equal(t, 2, res.MaxDepth)
		assert.Equal(t, 1, res.DirectCount)
		assert.Equal(t, 1, res.TransitiveCount)
		require.Len(t, res.Nodes, 2)

		assert.Equal(t, "py_mid", res.Nodes[0].Symbol)
		assert.Equal(t, 1, res.Nodes[0].Depth)
		assert.Equal(t, "py_leaf", res.Nodes[0].ViaSymbol)
		assert.Equal(t, "python", res.Nodes[0].Language)

		assert.Equal(t, "py_entry", res.Nodes[1].Symbol)
		assert.Equal(t, 2, res.Nodes[1].Depth)
		assert.Equal(t, "py_mid", res.Nodes[1].ViaSymbol)
		assert.Equal(t, "python", res.Nodes[1].Language)

		assert.Equal(t, []string{filepath.Join("py", "pipeline.py")}, res.AffectedFiles)
	})

	t.Run("TypeScript 2-hop cross-file chain", func(t *testing.T) {
		res, err := FindImpact(ImpactOptions{
			Root:   dir,
			Symbol: "tsLeaf",
			Lang:   "typescript",
		})
		require.NoError(t, err)
		require.NotNil(t, res)

		assert.Equal(t, 1, res.DirectCount)
		assert.Equal(t, 1, res.TransitiveCount)
		require.Len(t, res.Nodes, 2)

		assert.Equal(t, "tsMid", res.Nodes[0].Symbol)
		assert.Equal(t, 1, res.Nodes[0].Depth)
		assert.Equal(t, "tsLeaf", res.Nodes[0].ViaSymbol)
		assert.Equal(t, "typescript", res.Nodes[0].Language)
		assert.Equal(t, filepath.Join("ts", "core.ts"), res.Nodes[0].File)

		assert.Equal(t, "tsEntry", res.Nodes[1].Symbol)
		assert.Equal(t, 2, res.Nodes[1].Depth)
		assert.Equal(t, "tsMid", res.Nodes[1].ViaSymbol)
		assert.Equal(t, "typescript", res.Nodes[1].Language)
		assert.Equal(t, filepath.Join("ts", "app.ts"), res.Nodes[1].File)

		assert.Equal(t, []string{
			filepath.Join("ts", "app.ts"),
			filepath.Join("ts", "core.ts"),
		}, res.AffectedFiles)
	})
}

func TestFindImpact_CycleSafetyMutualRecursion(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotImpactRepo(t)

	res, err := FindImpact(ImpactOptions{
		Root:     dir,
		Symbol:   "ping",
		MaxDepth: 5,
	})
	require.NoError(t, err)
	require.NotNil(t, res)

	assert.Equal(t, "ping", res.RootSymbol)
	assert.Equal(t, 5, res.MaxDepth)
	assert.False(t, res.Truncated)
	assert.Equal(t, 1, res.DirectCount)
	assert.Equal(t, 0, res.TransitiveCount)
	require.Len(t, res.Nodes, 1)

	assert.Equal(t, "pong", res.Nodes[0].Symbol)
	assert.Equal(t, 1, res.Nodes[0].Depth)
	assert.Equal(t, "ping", res.Nodes[0].ViaSymbol)
}

func TestFindImpact_BoundariesTruncationAndNegativeCases(t *testing.T) {
	t.Parallel()
	dir := setupPolyglotImpactRepo(t)

	t.Run("MaxDepth 1 vs MaxDepth 2 vs clamped MaxDepth", func(t *testing.T) {
		res1, err := FindImpact(ImpactOptions{
			Root:     dir,
			Symbol:   "leafOp",
			MaxDepth: 1,
		})
		require.NoError(t, err)
		assert.Equal(t, 1, res1.MaxDepth)
		assert.Equal(t, 2, res1.DirectCount)
		assert.Equal(t, 0, res1.TransitiveCount)
		assert.Len(t, res1.Nodes, 2)

		res2, err := FindImpact(ImpactOptions{
			Root:     dir,
			Symbol:   "leafOp",
			MaxDepth: 2,
		})
		require.NoError(t, err)
		assert.Equal(t, 2, res2.MaxDepth)
		assert.Equal(t, 2, res2.DirectCount)
		assert.Equal(t, 1, res2.TransitiveCount)
		assert.Len(t, res2.Nodes, 3)

		// MaxDepth > 5 clamps to 5 and reaches 3rd hop topEntryOp
		resClamped, err := FindImpact(ImpactOptions{
			Root:     dir,
			Symbol:   "leafOp",
			MaxDepth: 99,
		})
		require.NoError(t, err)
		assert.Equal(t, 5, resClamped.MaxDepth)
		assert.Equal(t, 2, resClamped.DirectCount)
		assert.Equal(t, 2, resClamped.TransitiveCount)
		require.Len(t, resClamped.Nodes, 4)
		assert.Equal(t, "topEntryOp", resClamped.Nodes[3].Symbol)
		assert.Equal(t, 3, resClamped.Nodes[3].Depth)
		assert.Equal(t, "entryOp", resClamped.Nodes[3].ViaSymbol)
	})

	t.Run("MaxNodes truncation", func(t *testing.T) {
		res, err := FindImpact(ImpactOptions{
			Root:     dir,
			Symbol:   "leafOp",
			MaxDepth: 3,
			MaxNodes: 2,
		})
		require.NoError(t, err)
		assert.True(t, res.Truncated)
		assert.Len(t, res.Nodes, 2)
		assert.Equal(t, 2, res.DirectCount)
		assert.Equal(t, 0, res.TransitiveCount)
	})

	t.Run("empty symbol fails closed", func(t *testing.T) {
		_, err := FindImpact(ImpactOptions{
			Root:   dir,
			Symbol: "   ",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "symbol name required")
	})

	t.Run("unsupported lang fails closed", func(t *testing.T) {
		_, err := FindImpact(ImpactOptions{
			Root:   dir,
			Symbol: "leafOp",
			Lang:   "cobol",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported language filter")
	})

	t.Run("nonexistent symbol returns empty result cleanly", func(t *testing.T) {
		res, err := FindImpact(ImpactOptions{
			Root:   dir,
			Symbol: "DoesNotExistImpact999",
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		assert.Equal(t, "DoesNotExistImpact999", res.RootSymbol)
		assert.Equal(t, 2, res.MaxDepth)
		assert.Empty(t, res.Nodes)
		assert.Empty(t, res.AffectedFiles)
		assert.Equal(t, 0, res.DirectCount)
		assert.Equal(t, 0, res.TransitiveCount)
		assert.False(t, res.Truncated)
	})

	t.Run("Paths filter restricts scope", func(t *testing.T) {
		res, err := FindImpact(ImpactOptions{
			Root:   dir,
			Symbol: "leafOp",
			Paths:  []string{"py"},
		})
		require.NoError(t, err)
		assert.Empty(t, res.Nodes)
		assert.Equal(t, 0, res.DirectCount)
	})
}
